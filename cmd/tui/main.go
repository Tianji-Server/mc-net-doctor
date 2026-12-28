package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"mc-net-doctor/doctor"
)

type tabID int

const (
	tabOverview tabID = iota
	tabQoS
	tabDNS
	tabMonitor
	tabFRP
	tabHistory
)

type modalKind int

const (
	modalNone modalKind = iota
	modalTarget
	modalFRP
)

type suiteStage int

const (
	suiteIdle suiteStage = iota
	suiteDiagnose
	suiteQoS
	suiteDNS
	suiteMonitor
)

type targetAfterAction int

const (
	afterDiagnose targetAfterAction = iota
	afterSuite
	afterQoS
	afterDNS
	afterMonitor
)

type targetConfig struct {
	Host          string
	Port          int
	FRPPort       int
	DNSServer     string
	PingCount     int
	MCRounds      int
	RunTraceroute bool
}

// --- Async Tea Messages ---

type netInfoMsg struct{ res doctor.NetInfoResponse }
type diagnoseMsg struct {
	gen int
	res doctor.DiagnoseResponse
}
type qosMsg struct {
	gen int
	res doctor.QoSTestResponse
}
type dnsBenchMsg struct {
	gen int
	res doctor.DNSBenchResponse
}
type probeMsg struct {
	seq int
	res doctor.ProbeResponse
}
type monitorTickMsg struct{ seq int }
type monitorStopMsg struct{ seq int }
type clearToastMsg struct{ id int }

var monitorIntervals = []time.Duration{
	1000 * time.Millisecond,
	1500 * time.Millisecond,
	3000 * time.Millisecond,
	5000 * time.Millisecond,
}

var monitorDurations = []time.Duration{
	0, // 持续（手动停止）
	30 * time.Second,
	60 * time.Second,
	180 * time.Second,
}

type model struct {
	width  int
	height int
	ready  bool

	activeTab tabID
	viewport  viewport.Model
	spinner   spinner.Model

	dataDir string
	cfg     targetConfig
	cfgGen  int

	// Async task states
	netInfoRunning bool
	diagRunning    bool
	qosRunning     bool
	dnsRunning     bool

	netInfo *doctor.NetInfoResponse
	diag    *doctor.DiagnoseResponse
	qos     *doctor.QoSTestResponse
	dns     *doctor.DNSBenchResponse

	// Live monitor state
	monRunning     bool
	monSeq         int
	monTimerSeq    int
	monIntervalIdx int
	monDurationIdx int
	monStopAt      time.Time
	monSamples     []doctor.ProbeResponse

	// One-click full diagnostic suite pipeline state
	suiteStage suiteStage

	// DNS bench options
	dnsPingResult bool

	// FRP studio state
	frpParams FRPParams

	// History state
	history    []HistoryEntry
	histCursor int

	// Modal state
	modal        modalKind
	modalAfter   targetAfterAction
	modalFocus   int
	modalTrace   bool
	targetInputs []textinput.Model
	frpInputs    []textinput.Model

	// Toast notification
	toast    string
	toastErr bool
	toastID  int
}

func newModel(cfg targetConfig, dataDir string, autoRun bool) model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)

	hist, _ := loadHistory(dataDir)

	frpAddr := cfg.Host
	if frpAddr == "" {
		frpAddr = "59.110.156.10"
	}
	frpPort := cfg.FRPPort
	if frpPort <= 0 {
		frpPort = 443
	}
	mcPort := cfg.Port
	if mcPort <= 0 {
		mcPort = 25565
	}

	m := model{
		width:          100,
		height:         32,
		activeTab:      tabOverview,
		spinner:        sp,
		dataDir:        dataDir,
		cfg:            cfg,
		monIntervalIdx: 1, // 1.5s default
		dnsPingResult:  true,
		frpParams: FRPParams{
			Mode:       FRPModeTLS443,
			ServerAddr: frpAddr,
			BindPort:   frpPort,
			MCPort:     mcPort,
			Token:      "ChangeMe_StrongToken_2026",
		},
		history:        hist,
		netInfoRunning: true,
		diagRunning:    autoRun && strings.TrimSpace(cfg.Host) != "",
	}
	m.initInputs()
	return m
}

func (m *model) initInputs() {
	m.targetInputs = make([]textinput.Model, 6)
	placeholders := []string{
		"play.example.com 或 IP:端口",
		"0",
		"443",
		"auto",
		"10",
		"6",
	}
	for i := range m.targetInputs {
		ti := textinput.New()
		ti.Placeholder = placeholders[i]
		ti.CharLimit = 128
		ti.Width = 36
		ti.Prompt = ""
		m.targetInputs[i] = ti
	}

	m.frpInputs = make([]textinput.Model, 4)
	frpPlaceholders := []string{"59.110.156.10 或 frp.example.com", "443", "25565", "ChangeMe_StrongToken_2026"}
	for i := range m.frpInputs {
		ti := textinput.New()
		ti.Placeholder = frpPlaceholders[i]
		ti.CharLimit = 128
		ti.Width = 36
		ti.Prompt = ""
		m.frpInputs[i] = ti
	}
}

func (m *model) openTargetModal(after targetAfterAction) {
	m.modal = modalTarget
	m.modalAfter = after
	m.modalFocus = 0
	m.modalTrace = m.cfg.RunTraceroute
	m.targetInputs[0].SetValue(m.cfg.Host)
	m.targetInputs[1].SetValue(strconv.Itoa(m.cfg.Port))
	m.targetInputs[2].SetValue(strconv.Itoa(m.cfg.FRPPort))
	m.targetInputs[3].SetValue(nonEmpty(m.cfg.DNSServer, "auto"))
	m.targetInputs[4].SetValue(strconv.Itoa(m.cfg.PingCount))
	m.targetInputs[5].SetValue(strconv.Itoa(m.cfg.MCRounds))
	m.syncModalFocus()
}

func (m *model) openFRPModal() {
	m.modal = modalFRP
	m.modalFocus = 0
	m.frpInputs[0].SetValue(m.frpParams.ServerAddr)
	m.frpInputs[1].SetValue(strconv.Itoa(m.frpParams.BindPort))
	m.frpInputs[2].SetValue(strconv.Itoa(m.frpParams.MCPort))
	m.frpInputs[3].SetValue(m.frpParams.Token)
	m.syncModalFocus()
}

func (m *model) syncModalFocus() {
	for i := range m.targetInputs {
		if m.modal == modalTarget && i == m.modalFocus {
			m.targetInputs[i].Focus()
		} else {
			m.targetInputs[i].Blur()
		}
	}
	for i := range m.frpInputs {
		if m.modal == modalFRP && i == m.modalFocus {
			m.frpInputs[i].Focus()
		} else {
			m.frpInputs[i].Blur()
		}
	}
}

func parsePortInput(raw string, allowZero bool, label string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		if allowZero {
			return 0, nil
		}
		return 0, fmt.Errorf("%s 不能为空", label)
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s 必须为数字", label)
	}
	minPort := 1
	if allowZero {
		minPort = 0
	}
	if v < minPort || v > 65535 {
		return 0, fmt.Errorf("%s 必须在 %d~65535 之间", label, minPort)
	}
	return v, nil
}

func parsePositiveIntInput(raw string, defaultVal, maxVal int, label string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultVal, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 || (maxVal > 0 && v > maxVal) {
		if maxVal > 0 {
			return 0, fmt.Errorf("%s 必须为 1~%d 的整数", label, maxVal)
		}
		return 0, fmt.Errorf("%s 必须为正整数", label)
	}
	return v, nil
}

func (m *model) bumpConfigGen() {
	m.cfgGen++
	m.suiteStage = suiteIdle
	m.diagRunning = false
	m.qosRunning = false
	m.dnsRunning = false
	if m.monRunning {
		m.stopMonitor()
	}
}

func (m *model) applyTargetModal() error {
	host := strings.TrimSpace(m.targetInputs[0].Value())
	port, err := parsePortInput(m.targetInputs[1].Value(), true, "MC 端口")
	if err != nil {
		return err
	}
	frpPort, err := parsePortInput(m.targetInputs[2].Value(), true, "FRP 端口")
	if err != nil {
		return err
	}
	dnsSrv := strings.TrimSpace(m.targetInputs[3].Value())
	pingCount, err := parsePositiveIntInput(m.targetInputs[4].Value(), 10, 100, "ICMP 次数")
	if err != nil {
		return err
	}
	mcRounds, err := parsePositiveIntInput(m.targetInputs[5].Value(), 6, 50, "MC 轮次")
	if err != nil {
		return err
	}
	if dnsSrv == "" {
		dnsSrv = "auto"
	}

	nextCfg := targetConfig{
		Host:          host,
		Port:          port,
		FRPPort:       frpPort,
		DNSServer:     dnsSrv,
		PingCount:     pingCount,
		MCRounds:      mcRounds,
		RunTraceroute: m.modalTrace,
	}
	if nextCfg != m.cfg {
		m.cfg = nextCfg
		m.bumpConfigGen()
	}

	if host != "" {
		m.frpParams.ServerAddr = host
	}
	if port > 0 {
		m.frpParams.MCPort = port
	}
	if frpPort > 0 {
		m.frpParams.BindPort = frpPort
	}
	return nil
}

func (m *model) applyFRPModal() error {
	addr := strings.TrimSpace(m.frpInputs[0].Value())
	if addr == "" {
		return fmt.Errorf("中转机 IP / 域名不能为空")
	}
	bindPort, err := parsePortInput(m.frpInputs[1].Value(), false, "FRP 端口")
	if err != nil {
		return err
	}
	mcPort, err := parsePortInput(m.frpInputs[2].Value(), false, "MC 端口")
	if err != nil {
		return err
	}
	token := strings.TrimSpace(m.frpInputs[3].Value())
	if token == "" {
		return fmt.Errorf("认证 Token 不能为空")
	}
	m.frpParams.ServerAddr = addr
	m.frpParams.BindPort = bindPort
	m.frpParams.MCPort = mcPort
	m.frpParams.Token = token
	return nil
}

func (m model) contentWidth() int {
	w := m.width
	if w < 60 {
		return 60
	}
	return w
}

func (m model) displayTarget() string {
	if strings.TrimSpace(m.cfg.Host) == "" {
		return "(未设置目标)"
	}
	if m.cfg.Port > 0 {
		return fmt.Sprintf("%s:%d", m.cfg.Host, m.cfg.Port)
	}
	return m.cfg.Host
}

func (m model) monIntervalLabel() string {
	d := monitorIntervals[m.monIntervalIdx]
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func (m model) monDurationLabel() string {
	d := monitorDurations[m.monDurationIdx]
	if d <= 0 {
		return "持续"
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func (m model) monRemainingSec() int {
	if !m.monRunning || m.monStopAt.IsZero() {
		return 0
	}
	rem := time.Until(m.monStopAt)
	if rem <= 0 {
		return 0
	}
	return int((rem + time.Second - 1) / time.Second)
}

func (m *model) startMonitor(dur time.Duration) tea.Cmd {
	m.monRunning = true
	m.monSeq++
	resolvedIP := ""
	if m.diag != nil && m.diag.DNS.InputHost == m.cfg.Host {
		resolvedIP = m.diag.DNS.ResolvedIP
	}
	cmds := []tea.Cmd{cmdProbe(m.monSeq, m.cfg, resolvedIP)}
	m.monTimerSeq++
	if dur > 0 {
		m.monStopAt = time.Now().Add(dur)
		cmds = append(cmds, cmdMonitorStop(m.monTimerSeq, dur))
	} else {
		m.monStopAt = time.Time{}
	}
	return tea.Batch(cmds...)
}

func (m *model) stopMonitor() {
	m.monRunning = false
	m.monSeq++
	m.monTimerSeq++
	m.monStopAt = time.Time{}
}

func (m *model) startSuite() tea.Cmd {
	if m.monRunning {
		m.stopMonitor()
	}
	m.suiteStage = suiteDiagnose
	m.diagRunning = true
	cmd := m.setToast("✓ 已启动一键诊断（1/4 体检 → QoS → DNS → 定时监控）", false)
	m.resizeViewport()
	return tea.Batch(cmd, cmdDiagnose(m.cfgGen, m.cfg))
}

func (m *model) setToast(msg string, isErr bool) tea.Cmd {
	m.toast = msg
	m.toastErr = isErr
	m.toastID++
	id := m.toastID
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return clearToastMsg{id: id}
	})
}

func (m *model) resizeViewport() {
	headerH := lipgloss.Height(m.renderHeader())
	footerH := lipgloss.Height(m.renderFooter())
	vpH := m.height - headerH - footerH - 1
	if vpH < 5 {
		vpH = 5
	}
	if !m.ready {
		m.viewport = viewport.New(m.width, vpH)
		m.ready = true
	} else {
		m.viewport.Width = m.width
		m.viewport.Height = vpH
	}
	m.viewport.SetContent(m.renderActiveTabContent())
}

func (m *model) refreshContent() {
	if m.ready {
		m.viewport.SetContent(m.renderActiveTabContent())
	}
}

// --- Commands ---

func cmdNetInfo(targetIP string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return netInfoMsg{res: doctor.RunNetInfo(ctx, targetIP)}
	}
}

func cmdDiagnose(gen int, cfg targetConfig) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		req := doctor.DiagnoseRequest{
			Host:          cfg.Host,
			Port:          cfg.Port,
			FRPPort:       cfg.FRPPort,
			PingCount:     cfg.PingCount,
			MCRounds:      cfg.MCRounds,
			RunTraceroute: cfg.RunTraceroute,
			PreferDoH:     true,
			DNSServer:     cfg.DNSServer,
		}
		return diagnoseMsg{gen: gen, res: doctor.RunFullDiagnose(ctx, req)}
	}
}

func cmdQoS(gen int, cfg targetConfig, resolvedIP string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		req := doctor.QoSTestRequest{
			Host:      cfg.Host,
			RealIP:    resolvedIP,
			Port:      cfg.Port,
			FRPPort:   cfg.FRPPort,
			PreferDoH: true,
			DNSServer: cfg.DNSServer,
		}
		return qosMsg{gen: gen, res: doctor.RunQoSTest(ctx, req)}
	}
}

func cmdDNSBench(gen int, host string, pingResult bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		req := doctor.DNSBenchRequest{
			Host:       host,
			PingResult: pingResult,
		}
		return dnsBenchMsg{gen: gen, res: doctor.RunDNSBench(ctx, req)}
	}
}

func cmdProbe(seq int, cfg targetConfig, resolvedIP string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		req := doctor.ProbeRequest{
			Host:      cfg.Host,
			RealIP:    resolvedIP,
			Port:      cfg.Port,
			FRPPort:   cfg.FRPPort,
			PreferDoH: true,
			DNSServer: cfg.DNSServer,
		}
		return probeMsg{seq: seq, res: doctor.RunSingleProbe(ctx, req)}
	}
}

func cmdMonitorTick(seq int, d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return monitorTickMsg{seq: seq}
	})
}

func cmdMonitorStop(seq int, d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return monitorStopMsg{seq: seq}
	})
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spinner.Tick,
		cmdNetInfo(""),
	}
	if m.diagRunning {
		cmds = append(cmds, cmdDiagnose(m.cfgGen, m.cfg))
	}
	return tea.Batch(cmds...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeViewport()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if m.diagRunning || m.qosRunning || m.dnsRunning || m.monRunning || m.netInfoRunning {
			m.refreshContent()
		}
		return m, cmd

	case clearToastMsg:
		if msg.id == m.toastID {
			m.toast = ""
			m.resizeViewport()
		}
		return m, nil

	case netInfoMsg:
		m.netInfoRunning = false
		m.netInfo = &msg.res
		m.refreshContent()
		return m, nil

	case diagnoseMsg:
		if msg.gen != m.cfgGen {
			return m, nil
		}
		m.diagRunning = false
		res := msg.res
		m.diag = &res
		// Sync FRP default server addr / port from real resolved target
		if res.DNS.ResolvedIP != "" {
			if m.frpParams.ServerAddr == "" || m.frpParams.ServerAddr == "59.110.156.10" {
				m.frpParams.ServerAddr = res.DNS.ResolvedIP
			}
		}
		if res.DNS.ResolvedPort > 0 {
			m.frpParams.MCPort = res.DNS.ResolvedPort
		}
		// Auto-save snapshot to .mc-net-doctor/history.json
		entry := HistoryEntry{
			ID:        fmt.Sprintf("%d", time.Now().UnixNano()),
			SavedAt:   res.Timestamp,
			Host:      m.cfg.Host,
			Port:      res.DNS.ResolvedPort,
			FRPPort:   m.cfg.FRPPort,
			DNSServer: m.cfg.DNSServer,
			Diagnose:  res,
		}
		var cmds []tea.Cmd
		if updated, err := appendHistory(m.dataDir, entry); err == nil {
			m.history = updated
		}
		if res.DNS.ResolvedIP != "" {
			m.netInfoRunning = true
			cmds = append(cmds, cmdNetInfo(res.DNS.ResolvedIP))
		}
		if m.suiteStage == suiteDiagnose {
			m.suiteStage = suiteQoS
			m.qosRunning = true
			cmds = append(cmds, cmdQoS(m.cfgGen, m.cfg, res.DNS.ResolvedIP))
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ 1/4 体检完成 (%d/100)，正在执行 2/4 QoS 专项...", res.HealthScore), false))
		} else {
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ 体检完成：评分 %d/100（已自动归档至历史快照）", res.HealthScore), false))
		}
		m.resizeViewport()
		return m, tea.Batch(cmds...)

	case qosMsg:
		if msg.gen != m.cfgGen {
			return m, nil
		}
		m.qosRunning = false
		res := msg.res
		m.qos = &res
		var cmds []tea.Cmd
		if m.suiteStage == suiteQoS {
			m.suiteStage = suiteDNS
			m.dnsRunning = true
			cmds = append(cmds, cmdDNSBench(m.cfgGen, m.cfg.Host, m.dnsPingResult))
			cmds = append(cmds, m.setToast("✓ 2/4 QoS 完成，正在执行 3/4 多 DNS 测速...", false))
		} else {
			cmds = append(cmds, m.setToast("✓ QoS 专项与 PMTU 探测完成", false))
		}
		m.resizeViewport()
		return m, tea.Batch(cmds...)

	case dnsBenchMsg:
		if msg.gen != m.cfgGen {
			return m, nil
		}
		m.dnsRunning = false
		res := msg.res
		m.dns = &res
		var cmds []tea.Cmd
		if m.suiteStage == suiteDNS {
			m.suiteStage = suiteMonitor
			dur := monitorDurations[m.monDurationIdx]
			if dur <= 0 {
				dur = 30 * time.Second
			}
			m.monSamples = nil
			cmds = append(cmds, m.startMonitor(dur))
			cmds = append(cmds, m.setToast(fmt.Sprintf("✓ 3/4 DNS 完成，正在执行 4/4 定时监控 (%ds)...", int(dur.Seconds())), false))
		} else {
			cmds = append(cmds, m.setToast("✓ 多 DNS 并发测速完成", false))
		}
		m.resizeViewport()
		return m, tea.Batch(cmds...)

	case monitorStopMsg:
		if !m.monRunning || msg.seq != m.monTimerSeq {
			return m, nil
		}
		m.stopMonitor()
		var cmd tea.Cmd
		if m.suiteStage == suiteMonitor {
			m.suiteStage = suiteIdle
			cmd = m.setToast("✓ 一键诊断已完成（体检 + QoS + DNS + 定时监控）", false)
		} else {
			cmd = m.setToast("✓ 定时监控已自动停止", false)
		}
		m.resizeViewport()
		return m, cmd

	case probeMsg:
		if !m.monRunning || msg.seq != m.monSeq {
			return m, nil
		}
		m.monSamples = append(m.monSamples, msg.res)
		if len(m.monSamples) > 120 {
			m.monSamples = m.monSamples[len(m.monSamples)-120:]
		}
		m.refreshContent()
		return m, cmdMonitorTick(m.monSeq, monitorIntervals[m.monIntervalIdx])

	case monitorTickMsg:
		if !m.monRunning || msg.seq != m.monSeq {
			return m, nil
		}
		resolvedIP := ""
		if m.diag != nil && m.diag.DNS.InputHost == m.cfg.Host {
			resolvedIP = m.diag.DNS.ResolvedIP
		}
		return m, cmdProbe(m.monSeq, m.cfg, resolvedIP)

	case tea.KeyMsg:
		if m.modal != modalNone {
			return m.updateModal(msg)
		}
		return m.updateMainKey(msg)

	case tea.MouseMsg:
		if m.modal == modalNone && m.ready {
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		}
	}

	return m, nil
}

func (m model) updateModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		m.modal = modalNone
		m.modalAfter = afterDiagnose
		m.resizeViewport()
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	}

	if m.modal == modalTarget {
		totalFields := len(m.targetInputs) + 1 // +1 for traceroute toggle
		switch key {
		case "tab", "down":
			m.modalFocus = (m.modalFocus + 1) % totalFields
			m.syncModalFocus()
			return m, nil
		case "shift+tab", "up":
			m.modalFocus = (m.modalFocus - 1 + totalFields) % totalFields
			m.syncModalFocus()
			return m, nil
		case " ":
			if m.modalFocus == len(m.targetInputs) {
				m.modalTrace = !m.modalTrace
				return m, nil
			}
		case "ctrl+s":
			if err := m.applyTargetModal(); err != nil {
				cmd := m.setToast("✗ "+err.Error(), true)
				return m, cmd
			}
			m.modal = modalNone
			m.modalAfter = afterDiagnose
			cmd := m.setToast("✓ 目标参数已保存", false)
			m.resizeViewport()
			return m, cmd
		case "enter", "ctrl+r":
			if err := m.applyTargetModal(); err != nil {
				cmd := m.setToast("✗ "+err.Error(), true)
				return m, cmd
			}
			after := m.modalAfter
			m.modal = modalNone
			m.modalAfter = afterDiagnose
			if m.cfg.Host != "" && m.suiteStage == suiteIdle {
				switch after {
				case afterSuite:
					if !m.diagRunning && !m.qosRunning && !m.dnsRunning {
						return m, m.startSuite()
					}
				case afterQoS:
					if !m.qosRunning {
						m.qosRunning = true
						m.activeTab = tabQoS
						m.viewport.GotoTop()
						resolvedIP := ""
						if m.diag != nil && m.diag.DNS.InputHost == m.cfg.Host {
							resolvedIP = m.diag.DNS.ResolvedIP
						}
						cmd := m.setToast("✓ 目标已保存，正在执行 QoS 探测...", false)
						m.resizeViewport()
						return m, tea.Batch(cmd, cmdQoS(m.cfgGen, m.cfg, resolvedIP))
					}
				case afterDNS:
					if !m.dnsRunning {
						m.dnsRunning = true
						m.activeTab = tabDNS
						m.viewport.GotoTop()
						cmd := m.setToast("✓ 目标已保存，正在执行 DNS 测速...", false)
						m.resizeViewport()
						return m, tea.Batch(cmd, cmdDNSBench(m.cfgGen, m.cfg.Host, m.dnsPingResult))
					}
				case afterMonitor:
					if !m.monRunning {
						m.activeTab = tabMonitor
						dur := monitorDurations[m.monDurationIdx]
						monCmd := m.startMonitor(dur)
						msg := fmt.Sprintf("✓ 目标已保存，已启动实时监控（间隔 %s · 定时 %s）", m.monIntervalLabel(), m.monDurationLabel())
						cmd := m.setToast(msg, false)
						m.resizeViewport()
						return m, tea.Batch(cmd, monCmd)
					}
				default:
					if !m.diagRunning {
						m.activeTab = tabOverview
						m.diagRunning = true
						m.viewport.GotoTop()
						cmd := m.setToast("✓ 目标已保存，正在执行体检（按 a 可一键诊断）", false)
						m.resizeViewport()
						return m, tea.Batch(cmd, cmdDiagnose(m.cfgGen, m.cfg))
					}
				}
			}
			cmd := m.setToast("✓ 目标参数已更新", false)
			m.resizeViewport()
			return m, cmd
		}

		if m.modalFocus < len(m.targetInputs) {
			var cmd tea.Cmd
			m.targetInputs[m.modalFocus], cmd = m.targetInputs[m.modalFocus].Update(msg)
			return m, cmd
		}
		return m, nil
	}

	if m.modal == modalFRP {
		totalFields := len(m.frpInputs)
		switch key {
		case "tab", "down":
			m.modalFocus = (m.modalFocus + 1) % totalFields
			m.syncModalFocus()
			return m, nil
		case "shift+tab", "up":
			m.modalFocus = (m.modalFocus - 1 + totalFields) % totalFields
			m.syncModalFocus()
			return m, nil
		case "enter":
			if err := m.applyFRPModal(); err != nil {
				cmd := m.setToast("✗ "+err.Error(), true)
				return m, cmd
			}
			m.modal = modalNone
			cmd := m.setToast("✓ FRP 参数已更新", false)
			m.resizeViewport()
			return m, cmd
		}
		var cmd tea.Cmd
		m.frpInputs[m.modalFocus], cmd = m.frpInputs[m.modalFocus].Update(msg)
		return m, cmd
	}

	return m, nil
}

func (m model) updateMainKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "tab", "right", "l":
		m.activeTab = tabID((int(m.activeTab) + 1) % 6)
		m.viewport.GotoTop()
		m.resizeViewport()
		return m, nil

	case "shift+tab", "left", "h":
		m.activeTab = tabID((int(m.activeTab) + 5) % 6)
		m.viewport.GotoTop()
		m.resizeViewport()
		return m, nil

	case "1", "2", "3", "4", "5", "6":
		idx, _ := strconv.Atoi(msg.String())
		m.activeTab = tabID(idx - 1)
		m.viewport.GotoTop()
		m.resizeViewport()
		return m, nil

	case "e":
		m.openTargetModal(afterDiagnose)
		return m, nil

	case "esc":
		if m.suiteStage != suiteIdle {
			wasMon := m.suiteStage == suiteMonitor
			m.suiteStage = suiteIdle
			if wasMon && m.monRunning {
				m.stopMonitor()
			}
			cmd := m.setToast("已取消一键诊断后续步骤", false)
			m.resizeViewport()
			return m, cmd
		}
		if m.monRunning {
			m.stopMonitor()
			cmd := m.setToast("已停止实时监控", false)
			m.resizeViewport()
			return m, cmd
		}
		return m, nil

	case "a":
		if m.suiteStage != suiteIdle {
			return m, nil
		}
		if strings.TrimSpace(m.cfg.Host) == "" {
			m.openTargetModal(afterSuite)
			return m, m.setToast("请先输入目标域名或 IP", true)
		}
		if m.diagRunning || m.qosRunning || m.dnsRunning {
			cmd := m.setToast("当前已有诊断任务运行中，请稍候", true)
			m.resizeViewport()
			return m, cmd
		}
		return m, m.startSuite()

	case "n":
		if !m.netInfoRunning {
			m.netInfoRunning = true
			targetIP := ""
			if m.diag != nil {
				targetIP = m.diag.DNS.ResolvedIP
			}
			m.refreshContent()
			return m, cmdNetInfo(targetIP)
		}
		return m, nil

	case "r":
		if m.suiteStage != suiteIdle {
			cmd := m.setToast("一键诊断进行中，可按 Esc 取消", true)
			m.resizeViewport()
			return m, cmd
		}
		switch m.activeTab {
		case tabOverview:
			if strings.TrimSpace(m.cfg.Host) == "" {
				m.openTargetModal(afterDiagnose)
				return m, m.setToast("请先输入目标域名或 IP", true)
			}
			if !m.diagRunning {
				m.diagRunning = true
				m.viewport.GotoTop()
				m.refreshContent()
				return m, cmdDiagnose(m.cfgGen, m.cfg)
			}
		case tabQoS:
			if strings.TrimSpace(m.cfg.Host) == "" {
				m.openTargetModal(afterQoS)
				return m, m.setToast("请先输入目标域名或 IP", true)
			}
			if !m.qosRunning {
				m.qosRunning = true
				resolvedIP := ""
				if m.diag != nil && m.diag.DNS.InputHost == m.cfg.Host {
					resolvedIP = m.diag.DNS.ResolvedIP
				}
				m.viewport.GotoTop()
				m.refreshContent()
				return m, cmdQoS(m.cfgGen, m.cfg, resolvedIP)
			}
		case tabDNS:
			if strings.TrimSpace(m.cfg.Host) == "" {
				m.openTargetModal(afterDNS)
				return m, m.setToast("请先输入测试域名", true)
			}
			if !m.dnsRunning {
				m.dnsRunning = true
				m.viewport.GotoTop()
				m.refreshContent()
				return m, cmdDNSBench(m.cfgGen, m.cfg.Host, m.dnsPingResult)
			}
		}
		return m, nil

	case " ":
		if m.activeTab == tabMonitor {
			if m.suiteStage != suiteIdle {
				cmd := m.setToast("一键诊断进行中，可按 Esc 取消", true)
				m.resizeViewport()
				return m, cmd
			}
			if m.monRunning {
				m.stopMonitor()
				cmd := m.setToast("已暂停实时监控", false)
				m.resizeViewport()
				return m, cmd
			}
			if strings.TrimSpace(m.cfg.Host) == "" {
				m.openTargetModal(afterMonitor)
				return m, m.setToast("请先输入目标域名或 IP", true)
			}
			dur := monitorDurations[m.monDurationIdx]
			monCmd := m.startMonitor(dur)
			msg := fmt.Sprintf("✓ 已启动实时监控（间隔 %s · 定时 %s）", m.monIntervalLabel(), m.monDurationLabel())
			cmd := m.setToast(msg, false)
			m.resizeViewport()
			return m, tea.Batch(cmd, monCmd)
		}

	case "i":
		if m.activeTab == tabMonitor {
			m.monIntervalIdx = (m.monIntervalIdx + 1) % len(monitorIntervals)
			cmd := m.setToast("采样间隔已切换为 "+m.monIntervalLabel(), false)
			m.resizeViewport()
			return m, cmd
		}

	case "c":
		if m.activeTab == tabMonitor {
			m.monSamples = nil
			cmd := m.setToast("已清空实时监控样本", false)
			m.resizeViewport()
			return m, cmd
		}

	case "p":
		if m.activeTab == tabDNS {
			m.dnsPingResult = !m.dnsPingResult
			m.refreshContent()
			return m, nil
		}

	case "m":
		if m.activeTab == tabFRP {
			switch m.frpParams.Mode {
			case FRPModeTLS443:
				m.frpParams.Mode = FRPModeWS443
			case FRPModeWS443:
				m.frpParams.Mode = FRPModeWSS443
			default:
				m.frpParams.Mode = FRPModeTLS443
			}
			m.viewport.GotoTop()
			m.refreshContent()
			return m, nil
		}

	case "t":
		if m.activeTab == tabMonitor {
			m.monDurationIdx = (m.monDurationIdx + 1) % len(monitorDurations)
			dur := monitorDurations[m.monDurationIdx]
			var cmds []tea.Cmd
			if m.monRunning {
				m.monTimerSeq++
				if dur > 0 {
					m.monStopAt = time.Now().Add(dur)
					cmds = append(cmds, cmdMonitorStop(m.monTimerSeq, dur))
				} else {
					m.monStopAt = time.Time{}
				}
			}
			cmds = append(cmds, m.setToast("定时停止已切换为 "+m.monDurationLabel(), false))
			m.resizeViewport()
			return m, tea.Batch(cmds...)
		}
		if m.activeTab == tabFRP {
			m.openFRPModal()
			return m, nil
		}

	case "w":
		if m.activeTab == tabFRP {
			bundle := generateFRPBundle(m.frpParams)
			dir, err := exportFRPConfigs(m.dataDir, bundle)
			if err != nil {
				cmd := m.setToast("✗ 导出失败: "+err.Error(), true)
				m.resizeViewport()
				return m, cmd
			}
			cmd := m.setToast("✓ FRP 配置已导出至 "+dir, false)
			m.resizeViewport()
			return m, cmd
		}

	case "x":
		if m.activeTab == tabOverview && m.diag != nil {
			p, err := exportJSONFile(m.dataDir, "diagnose", m.diag)
			if err != nil {
				cmd := m.setToast("✗ 导出失败: "+err.Error(), true)
				m.resizeViewport()
				return m, cmd
			}
			cmd := m.setToast("✓ 体检报告已导出至 "+p, false)
			m.resizeViewport()
			return m, cmd
		}
		if m.activeTab == tabHistory && len(m.history) > 0 {
			p, err := exportJSONFile(m.dataDir, "history", m.history)
			if err != nil {
				cmd := m.setToast("✗ 导出失败: "+err.Error(), true)
				m.resizeViewport()
				return m, cmd
			}
			cmd := m.setToast("✓ 历史记录已导出至 "+p, false)
			m.resizeViewport()
			return m, cmd
		}

	case "up", "k":
		if m.activeTab == tabHistory && len(m.history) > 0 {
			if m.histCursor > 0 {
				m.histCursor--
				m.refreshContent()
			}
			return m, nil
		}
	case "down", "j":
		if m.activeTab == tabHistory && len(m.history) > 0 {
			if m.histCursor < len(m.history)-1 {
				m.histCursor++
				m.refreshContent()
			}
			return m, nil
		}
	case "enter":
		if m.activeTab == tabHistory && m.histCursor >= 0 && m.histCursor < len(m.history) {
			sel := m.history[m.histCursor]
			cp := sel.Diagnose
			m.diag = &cp
			nextCfg := m.cfg
			nextCfg.Host = sel.Host
			nextCfg.Port = sel.Port
			if sel.FRPPort > 0 {
				nextCfg.FRPPort = sel.FRPPort
			}
			if sel.DNSServer != "" {
				nextCfg.DNSServer = sel.DNSServer
			}
			if nextCfg != m.cfg {
				m.cfg = nextCfg
				m.bumpConfigGen()
			}
			m.activeTab = tabOverview
			m.viewport.GotoTop()
			cmd := m.setToast("✓ 已载入历史快照 ("+sel.SavedAt+")", false)
			m.resizeViewport()
			return m, cmd
		}
	case "d":
		if m.activeTab == tabHistory && m.histCursor >= 0 && m.histCursor < len(m.history) {
			next := make([]HistoryEntry, 0, len(m.history)-1)
			next = append(next, m.history[:m.histCursor]...)
			next = append(next, m.history[m.histCursor+1:]...)
			if err := saveHistory(m.dataDir, next); err != nil {
				cmd := m.setToast("✗ 删除失败: "+err.Error(), true)
				m.resizeViewport()
				return m, cmd
			}
			m.history = next
			if m.histCursor >= len(m.history) && m.histCursor > 0 {
				m.histCursor--
			}
			cmd := m.setToast("✓ 已删除选中历史快照", false)
			m.resizeViewport()
			return m, cmd
		}
	}

	if m.ready {
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m model) View() string {
	if m.modal == modalTarget {
		return m.renderTargetModal()
	}
	if m.modal == modalFRP {
		return m.renderFRPModal()
	}
	if !m.ready {
		return styleAccent.Render("◆ MC Net Doctor") + " 正在初始化终端界面..."
	}
	return m.renderHeader() + "\n" + m.viewport.View() + "\n" + m.renderFooter()
}

func main() {
	host := flag.String("host", "", "预设目标 MC 服务器域名或 IP（可附带 :端口）")
	port := flag.Int("port", 0, "预设 MC 端口（0 表示自动 SRV 或 25565）")
	frpPort := flag.Int("frp-port", 0, "预设 FRP 端口（可选，如 443 / 7000）")
	dnsServer := flag.String("dns", "auto", "DNS 解析模式（auto/system/alidns/dnspod/cloudflare/google/IP）")
	pingCount := flag.Int("ping-count", 10, "ICMP 探测次数")
	mcRounds := flag.Int("mc-rounds", 6, "MC SLP 握手轮次")
	trace := flag.Bool("trace", false, "体检时执行 Traceroute 路由追踪")
	autoRun := flag.Bool("auto", false, "传入 -host 时启动后立即执行全面体检")
	dataDirFlag := flag.String("data-dir", "", "本地快照与导出目录（默认项目根目录 .mc-net-doctor）")
	flag.Parse()

	cfg := targetConfig{
		Host:          strings.TrimSpace(*host),
		Port:          *port,
		FRPPort:       *frpPort,
		DNSServer:     strings.TrimSpace(*dnsServer),
		PingCount:     *pingCount,
		MCRounds:      *mcRounds,
		RunTraceroute: *trace,
	}
	if cfg.PingCount <= 0 {
		cfg.PingCount = 10
	}
	if cfg.MCRounds <= 0 {
		cfg.MCRounds = 6
	}

	dataDir := resolveDataDir(*dataDirFlag)
	m := newModel(cfg, dataDir, *autoRun)

	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI 启动失败: %v\n", err)
		os.Exit(1)
	}
}
