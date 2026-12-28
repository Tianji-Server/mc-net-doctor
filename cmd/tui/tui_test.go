package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"mc-net-doctor/doctor"
)

func TestGenerateFRPBundleModes(t *testing.T) {
	// TLS 443
	b1 := generateFRPBundle(FRPParams{
		Mode:       FRPModeTLS443,
		ServerAddr: "59.110.156.10",
		BindPort:   443,
		MCPort:     25565,
		Token:      "tok123",
	})
	if b1.Caddyfile != "" {
		t.Error("tls443 should not generate Caddyfile")
	}
	if !strings.Contains(b1.FRPC, "disableCustomTLSFirstByte = true") {
		t.Error("tls443 frpc should disable custom TLS first byte")
	}

	// WSS 443 with raw IP should warn and substitute placeholder domain
	b2 := generateFRPBundle(FRPParams{
		Mode:       FRPModeWSS443,
		ServerAddr: "59.110.156.10",
		BindPort:   443,
		MCPort:     25565,
		Token:      "tok123",
	})
	if b2.Caddyfile == "" || b2.AddrWarn == "" {
		t.Error("wss443 with raw IP should include Caddyfile and AddrWarn")
	}
	if !strings.Contains(b2.FRPC, `transport.protocol = "wss"`) {
		t.Error("wss443 frpc should use wss protocol")
	}
}

func TestHistoryPersistenceAndExport(t *testing.T) {
	tmp := t.TempDir()
	entry := HistoryEntry{
		ID:      "1",
		SavedAt: "2026-12-28 17:30:00",
		Host:    "play.example.com",
		Port:    25565,
		Diagnose: doctor.DiagnoseResponse{
			HealthScore:   92,
			OverallStatus: "healthy",
		},
	}
	list, err := appendHistory(tmp, entry)
	if err != nil {
		t.Fatalf("appendHistory failed: %v", err)
	}
	if len(list) != 1 || list[0].Diagnose.HealthScore != 92 {
		t.Fatalf("unexpected history list: %+v", list)
	}

	loaded, err := loadHistory(tmp)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loadHistory failed: %v, len=%d", err, len(loaded))
	}

	bundle := generateFRPBundle(FRPParams{Mode: FRPModeWSS443, ServerAddr: "frp.example.com", BindPort: 443, MCPort: 25565, Token: "secret"})
	frpDir, err := exportFRPConfigs(tmp, bundle)
	if err != nil {
		t.Fatalf("exportFRPConfigs failed: %v", err)
	}
	for _, fname := range []string{"frps.toml", "frpc.toml", "Caddyfile", "enable-bbr.sh"} {
		if _, err := os.Stat(filepath.Join(frpDir, fname)); err != nil {
			t.Errorf("expected exported file %s: %v", fname, err)
		}
	}
}

func TestModelRenderAllTabs(t *testing.T) {
	m := newModel(targetConfig{Host: "play.example.com", Port: 25565, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.resizeViewport()

	for tab := tabOverview; tab <= tabHistory; tab++ {
		m.activeTab = tab
		m.refreshContent()
		out := m.View()
		if !strings.Contains(out, "MC Net Doctor") {
			t.Errorf("tab %d view missing brand header", tab)
		}
	}

	// Verify tab order matches diagnostic pipeline: 1 体检 -> 2 QoS -> 3 DNS -> 4 监控 -> 5 FRP -> 6 历史
	m.activeTab = tabOverview
	wantOrder := []tabID{tabQoS, tabDNS, tabMonitor, tabFRP, tabHistory, tabOverview}
	for _, want := range wantOrder {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m = updated.(model)
		if m.activeTab != want {
			t.Fatalf("expected Tab to advance to %v, got %v", want, m.activeTab)
		}
	}
}

func TestTargetModalEnterAutoDiagnoseAndCtrlSSaveOnly(t *testing.T) {
	m := newModel(targetConfig{Host: "", Port: 0, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.resizeViewport()
	m.activeTab = tabDNS

	// Ctrl+S saves without starting diagnosis or switching tab
	m.openTargetModal(afterDiagnose)
	m.targetInputs[0].SetValue("play.example.com")
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = updated.(model)
	if m.modal != modalNone {
		t.Fatalf("expected modal closed after Ctrl+S")
	}
	if m.cfg.Host != "play.example.com" {
		t.Fatalf("expected host saved, got %q", m.cfg.Host)
	}
	if m.diagRunning {
		t.Fatalf("expected Ctrl+S not to start diagnosis")
	}
	if m.activeTab != tabDNS {
		t.Fatalf("expected active tab unchanged on Ctrl+S, got %v", m.activeTab)
	}

	// Enter saves, switches to overview, and starts diagnosis
	m.openTargetModal(afterDiagnose)
	m.targetInputs[0].SetValue("mc.example.org")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(model)
	if m.cfg.Host != "mc.example.org" {
		t.Fatalf("expected host updated, got %q", m.cfg.Host)
	}
	if !m.diagRunning {
		t.Fatalf("expected Enter to start diagnosis")
	}
	if m.activeTab != tabOverview {
		t.Fatalf("expected Enter to switch to overview tab, got %v", m.activeTab)
	}
	if cmd == nil {
		t.Fatalf("expected non-nil command when auto-starting diagnosis")
	}
}

func TestEmptyTargetPressATriggersFullSuiteAfterModalEnter(t *testing.T) {
	m := newModel(targetConfig{Host: "", Port: 0, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.resizeViewport()

	// Press 'a' with empty host -> opens target modal with afterSuite intent
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.modal != modalTarget || m.modalAfter != afterSuite {
		t.Fatalf("expected modalTarget with afterSuite, got modal=%v after=%v", m.modal, m.modalAfter)
	}
	if !strings.Contains(m.View(), "保存并一键诊断") {
		t.Fatalf("expected modal view to clearly indicate one-click diagnosis on Enter")
	}

	// Fill host and press Enter -> directly starts full diagnostic suite
	m.targetInputs[0].SetValue("play.example.com")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(model)
	if m.modal != modalNone {
		t.Fatalf("expected modal closed")
	}
	if m.suiteStage != suiteDiagnose || !m.diagRunning {
		t.Fatalf("expected full suite started (suiteDiagnose), got stage=%v diagRunning=%v", m.suiteStage, m.diagRunning)
	}
}

func TestFullSuitePipelineAndCancel(t *testing.T) {
	m := newModel(targetConfig{Host: "play.example.com", Port: 25565, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.activeTab = tabQoS
	m.resizeViewport()

	// Press 'a' to start full diagnostic suite without forcing tab switch
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.suiteStage != suiteDiagnose || !m.diagRunning {
		t.Fatalf("expected suiteDiagnose & diagRunning, got stage=%v diagRunning=%v", m.suiteStage, m.diagRunning)
	}
	if m.activeTab != tabQoS {
		t.Fatalf("expected activeTab preserved, got %v", m.activeTab)
	}

	// Step 1 -> Step 2 (QoS)
	updated, _ = m.Update(diagnoseMsg{res: doctor.DiagnoseResponse{
		HealthScore: 95,
		DNS:         doctor.DNSResult{InputHost: "play.example.com", ResolvedIP: "1.2.3.4", ResolvedPort: 25565},
	}})
	m = updated.(model)
	if m.suiteStage != suiteQoS || !m.qosRunning {
		t.Fatalf("expected suiteQoS & qosRunning, got stage=%v qosRunning=%v", m.suiteStage, m.qosRunning)
	}

	// Step 2 -> Step 3 (DNS)
	updated, _ = m.Update(qosMsg{res: doctor.QoSTestResponse{RealIP: "1.2.3.4"}})
	m = updated.(model)
	if m.suiteStage != suiteDNS || !m.dnsRunning {
		t.Fatalf("expected suiteDNS & dnsRunning, got stage=%v dnsRunning=%v", m.suiteStage, m.dnsRunning)
	}

	// Step 3 -> Step 4 (Timed Monitor, default 30s when duration is 持续)
	updated, _ = m.Update(dnsBenchMsg{res: doctor.DNSBenchResponse{Host: "play.example.com"}})
	m = updated.(model)
	if m.suiteStage != suiteMonitor || !m.monRunning || m.monStopAt.IsZero() {
		t.Fatalf("expected suiteMonitor with active timer, got stage=%v monRunning=%v stopAt=%v", m.suiteStage, m.monRunning, m.monStopAt)
	}

	// Timer expiry completes suite
	updated, _ = m.Update(monitorStopMsg{seq: m.monTimerSeq})
	m = updated.(model)
	if m.suiteStage != suiteIdle || m.monRunning {
		t.Fatalf("expected suiteIdle & monRunning=false after timer stop, got stage=%v monRunning=%v", m.suiteStage, m.monRunning)
	}

	// Start again: pressing 'a' while running should NOT cancel; only Esc cancels
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.suiteStage != suiteDiagnose {
		t.Fatalf("expected suiteDiagnose")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.suiteStage != suiteDiagnose {
		t.Fatalf("expected pressing 'a' during suite not to cancel, got %v", m.suiteStage)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(model)
	if m.suiteStage != suiteIdle {
		t.Fatalf("expected Esc to cancel suite, got %v", m.suiteStage)
	}
}

func TestMonitorDurationToggle(t *testing.T) {
	m := newModel(targetConfig{Host: "play.example.com", Port: 25565, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.activeTab = tabMonitor
	m.resizeViewport()

	if m.monDurationLabel() != "持续" {
		t.Fatalf("expected default duration 持续, got %s", m.monDurationLabel())
	}
	// Cycle: 持续 -> 30s -> 60s -> 180s -> 持续
	expected := []string{"30s", "60s", "180s", "持续"}
	for _, want := range expected {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
		m = updated.(model)
		if m.monDurationLabel() != want {
			t.Fatalf("expected duration %s, got %s", want, m.monDurationLabel())
		}
	}

	// Start manual monitor with Space, then stop via Esc from any tab
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	m = updated.(model)
	if !m.monRunning {
		t.Fatalf("expected Space to start monitor")
	}
	m.activeTab = tabOverview
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(model)
	if m.monRunning {
		t.Fatalf("expected Esc to stop manual monitor")
	}
}

func TestModalToastAndStrictValidation(t *testing.T) {
	m := newModel(targetConfig{Host: "", Port: 0, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.resizeViewport()

	// Empty host + 'r' -> opens modal and renders guidance toast inside modal
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = updated.(model)
	if m.modal != modalTarget {
		t.Fatalf("expected modalTarget")
	}
	if !strings.Contains(m.View(), "请先输入目标域名或 IP") {
		t.Fatalf("expected guidance toast visible inside target modal")
	}

	// Non-numeric port -> stays open and shows validation error in modal
	m.targetInputs[0].SetValue("play.example.com")
	m.targetInputs[1].SetValue("abc")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(model)
	if m.modal != modalTarget {
		t.Fatalf("expected target modal to stay open on invalid port")
	}
	if !strings.Contains(m.View(), "MC 端口 必须为数字") {
		t.Fatalf("expected port validation error inside target modal, got toast=%q", m.toast)
	}

	// Close target modal, open FRP modal, test strict port validation
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(model)
	m.activeTab = tabFRP
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	m = updated.(model)
	if m.modal != modalFRP {
		t.Fatalf("expected modalFRP")
	}
	m.frpInputs[1].SetValue("70000")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(model)
	if m.modal != modalFRP {
		t.Fatalf("expected FRP modal to stay open on out-of-range port")
	}
	if !strings.Contains(m.View(), "FRP 端口 必须在 1~65535 之间") {
		t.Fatalf("expected FRP port error visible inside FRP modal, got toast=%q", m.toast)
	}
}

func TestConfigChangeCancelsSuiteAndDiscardsStaleResults(t *testing.T) {
	tmp := t.TempDir()
	m := newModel(targetConfig{Host: "old.example.com", Port: 25565, PingCount: 10, MCRounds: 6}, tmp, false)
	m.width = 110
	m.height = 36
	m.resizeViewport()

	// Start suite at gen 0
	oldGen := m.cfgGen
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.suiteStage != suiteDiagnose || !m.diagRunning {
		t.Fatalf("expected suite running")
	}

	// User edits target host and saves with Ctrl+S -> bumps cfgGen, cancels suite
	m.openTargetModal(afterDiagnose)
	m.targetInputs[0].SetValue("new.example.com")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = updated.(model)
	if m.cfgGen == oldGen {
		t.Fatalf("expected cfgGen incremented after target change")
	}
	if m.suiteStage != suiteIdle || m.diagRunning {
		t.Fatalf("expected suite cancelled and diagRunning reset on target change")
	}

	// Stale diagnoseMsg from oldGen arrives -> must be discarded (no view update, no history entry)
	updated, _ = m.Update(diagnoseMsg{
		gen: oldGen,
		res: doctor.DiagnoseResponse{HealthScore: 88, DNS: doctor.DNSResult{InputHost: "old.example.com"}},
	})
	m = updated.(model)
	if m.diag != nil {
		t.Fatalf("expected stale diagnoseMsg discarded, got %+v", m.diag)
	}
	if len(m.history) != 0 {
		t.Fatalf("expected stale diagnoseMsg not archived to history, got %d entries", len(m.history))
	}
}

func TestSuiteBlocksManualRAndSpace(t *testing.T) {
	m := newModel(targetConfig{Host: "play.example.com", Port: 25565, PingCount: 10, MCRounds: 6}, t.TempDir(), false)
	m.width = 110
	m.height = 36
	m.resizeViewport()

	// Start suite
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(model)
	if m.suiteStage != suiteDiagnose {
		t.Fatalf("expected suiteDiagnose")
	}

	// Switch to DNS tab and press 'r' -> blocked
	m.activeTab = tabDNS
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = updated.(model)
	if m.dnsRunning {
		t.Fatalf("expected 'r' blocked during active suite")
	}

	// Advance suite to monitor stage, switch to Monitor tab, press Space -> blocked
	m.suiteStage = suiteMonitor
	m.monRunning = true
	m.activeTab = tabMonitor
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	m = updated.(model)
	if !m.monRunning || m.suiteStage != suiteMonitor {
		t.Fatalf("expected Space blocked during active suite monitor stage")
	}
}

func TestFRPExportRemovesStaleCaddyfileAndEscapesTOML(t *testing.T) {
	tmp := t.TempDir()
	wss := generateFRPBundle(FRPParams{
		Mode:       FRPModeWSS443,
		ServerAddr: "frp.example.com",
		BindPort:   443,
		MCPort:     25565,
		Token:      `tok"with\quote`,
	})
	if !strings.Contains(wss.FRPS, `auth.token = "tok\"with\\quote"`) {
		t.Fatalf("expected TOML token properly quoted, got:\n%s", wss.FRPS)
	}
	frpDir, err := exportFRPConfigs(tmp, wss)
	if err != nil {
		t.Fatalf("export wss failed: %v", err)
	}
	caddyPath := filepath.Join(frpDir, "Caddyfile")
	if _, err := os.Stat(caddyPath); err != nil {
		t.Fatalf("expected Caddyfile after WSS export: %v", err)
	}

	tls := generateFRPBundle(FRPParams{
		Mode:       FRPModeTLS443,
		ServerAddr: "59.110.156.10",
		BindPort:   443,
		MCPort:     25565,
		Token:      "plain",
	})
	if _, err := exportFRPConfigs(tmp, tls); err != nil {
		t.Fatalf("export tls failed: %v", err)
	}
	if _, err := os.Stat(caddyPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale Caddyfile removed after TLS443 export, err=%v", err)
	}
}

func TestPadCellVisualWidth(t *testing.T) {
	got := padCell(styleSubtle.Render("DNS 解析"), 12)
	if w := lipgloss.Width(got); w != 12 {
		t.Fatalf("expected visual width 12, got %d (%q)", w, got)
	}
}
