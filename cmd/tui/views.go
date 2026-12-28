package main

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m model) renderHeader() string {
	w := m.width
	if w < 60 {
		w = 60
	}

	left := styleBrand.Render("◆ MC Net Doctor")

	targetLabel := m.cfg.Host
	if targetLabel == "" {
		targetLabel = "(未设置目标 — 按 e 编辑)"
	} else if m.cfg.Port > 0 {
		targetLabel = fmt.Sprintf("%s:%d", m.cfg.Host, m.cfg.Port)
	}
	dnsLabel := m.cfg.DNSServer
	if dnsLabel == "" {
		dnsLabel = "auto"
	}
	targetMeta := fmt.Sprintf("目标 %s · DNS:%s", targetLabel, dnsLabel)
	if m.cfg.FRPPort > 0 {
		targetMeta += fmt.Sprintf(" · FRP:%d", m.cfg.FRPPort)
	}
	if m.cfg.RunTraceroute {
		targetMeta += " · Trace"
	}

	var statusChip string
	switch {
	case m.suiteStage == suiteDiagnose:
		statusChip = styleAccent.Render(m.spinner.View()+" 一键诊断 1/4 · 体检中") + "  "
	case m.suiteStage == suiteQoS:
		statusChip = styleAccent.Render(m.spinner.View()+" 一键诊断 2/4 · QoS 探测中") + "  "
	case m.suiteStage == suiteDNS:
		statusChip = styleAccent.Render(m.spinner.View()+" 一键诊断 3/4 · DNS 测速中") + "  "
	case m.suiteStage == suiteMonitor:
		statusChip = styleOK.Render(fmt.Sprintf("%s 一键诊断 4/4 · 监控剩余 %ds", m.spinner.View(), m.monRemainingSec())) + "  "
	case m.diagRunning:
		statusChip = styleAccent.Render(m.spinner.View()+" 体检中") + "  "
	case m.qosRunning:
		statusChip = styleAccent.Render(m.spinner.View()+" QoS 探测中") + "  "
	case m.dnsRunning:
		statusChip = styleAccent.Render(m.spinner.View()+" DNS 测速中") + "  "
	case m.monRunning:
		if rem := m.monRemainingSec(); rem > 0 {
			statusChip = styleOK.Render(fmt.Sprintf("%s 实时监控中 · 剩余 %ds", m.spinner.View(), rem)) + "  "
		} else {
			statusChip = styleOK.Render(m.spinner.View()+" 实时监控中") + "  "
		}
	case m.netInfoRunning:
		statusChip = styleSubtle.Render(m.spinner.View()+" 识别出口中") + "  "
	}

	right := statusChip + stylePill.Render(targetMeta)

	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	topLine := left + strings.Repeat(" ", gap) + right

	tabNames := []string{
		"1 体检",
		"2 QoS",
		"3 DNS",
		"4 监控",
		"5 FRP",
		"6 历史",
	}
	renderedTabs := make([]string, len(tabNames))
	for i, name := range tabNames {
		if tabID(i) == m.activeTab {
			renderedTabs[i] = styleActiveTab.Render(name)
		} else {
			renderedTabs[i] = styleInactiveTab.Render(name)
		}
	}
	tabRow := lipgloss.JoinHorizontal(lipgloss.Bottom, renderedTabs...)
	rem := w - lipgloss.Width(tabRow)
	if rem > 0 {
		tabRow += lipgloss.NewStyle().
			Foreground(colorBorder).
			Render(strings.Repeat("─", rem))
	}

	return topLine + "\n" + tabRow
}

func (m model) renderFooter() string {
	w := m.width
	if w < 60 {
		w = 60
	}

	var hints []string
	hints = append(hints, styleKey.Render("1-6/Tab")+" 切换")
	hints = append(hints, styleKey.Render("e")+" 目标配置")
	hints = append(hints, styleKey.Render("a")+" 一键诊断")

	switch m.activeTab {
	case tabOverview:
		hints = append(hints, styleKey.Render("r")+" 体检", styleKey.Render("n")+" 刷新出口", styleKey.Render("x")+" 导出JSON", styleKey.Render("↑/↓")+" 滚动")
	case tabMonitor:
		if m.monRunning {
			hints = append(hints, styleKey.Render("Space")+" 暂停")
		} else {
			hints = append(hints, styleKey.Render("Space")+" 启动")
		}
		hints = append(hints, styleKey.Render("i")+" 间隔", styleKey.Render("t")+" 定时("+m.monDurationLabel()+")", styleKey.Render("c")+" 清空", styleKey.Render("↑/↓")+" 滚动")
	case tabQoS:
		hints = append(hints, styleKey.Render("r")+" 测QoS", styleKey.Render("↑/↓")+" 滚动")
	case tabDNS:
		hints = append(hints, styleKey.Render("r")+" 测DNS", styleKey.Render("p")+" 切换Ping", styleKey.Render("↑/↓")+" 滚动")
	case tabFRP:
		hints = append(hints, styleKey.Render("m")+" 切换模式", styleKey.Render("t")+" 编辑FRP参数", styleKey.Render("w")+" 导出至 .mc-net-doctor/frp", styleKey.Render("↑/↓")+" 滚动")
	case tabHistory:
		hints = append(hints, styleKey.Render("↑/↓")+" 选择记录", styleKey.Render("Enter")+" 载入体检页", styleKey.Render("d")+" 删除", styleKey.Render("x")+" 导出全部JSON")
	}
	if m.suiteStage != suiteIdle {
		hints = append(hints, styleKey.Render("Esc")+" 取消")
	} else if m.monRunning {
		hints = append(hints, styleKey.Render("Esc")+" 停止监控")
	}
	hints = append(hints, styleKey.Render("q")+" 退出")

	line := dividerLine(w) + "\n"
	if m.toast != "" {
		toastStyle := styleOK
		if m.toastErr {
			toastStyle = styleErr
		}
		line += toastStyle.Render(m.toast) + "\n"
	}
	line += styleFooter.Render(strings.Join(hints, styleMuted.Render("  ·  ")))
	return line
}

func (m model) renderActiveTabContent() string {
	w := m.contentWidth()
	switch m.activeTab {
	case tabOverview:
		return m.renderOverviewTab(w)
	case tabMonitor:
		return m.renderMonitorTab(w)
	case tabQoS:
		return m.renderQoSTab(w)
	case tabDNS:
		return m.renderDNSTab(w)
	case tabFRP:
		return m.renderFRPTab(w)
	case tabHistory:
		return m.renderHistoryTab(w)
	default:
		return ""
	}
}

// --- TAB 1: OVERVIEW ---

func (m model) renderOverviewTab(w int) string {
	var sections []string

	// 1. Network Profile Card
	sections = append(sections, m.renderNetInfoCard(w))

	if m.diagRunning {
		body := fmt.Sprintf("%s 正在并发执行 DNS(DoH/Fake-IP/SRV) + ICMP(%d次) + MC SLP(%d轮)",
			m.spinner.View(), m.cfg.PingCount, m.cfg.MCRounds)
		if m.cfg.FRPPort > 0 {
			body += fmt.Sprintf(" + FRP端口(%d)", m.cfg.FRPPort)
		}
		if m.cfg.RunTraceroute {
			body += " + Traceroute"
		}
		body += "...\n" + styleMuted.Render("预计耗时 4~15 秒，请稍候。")
		sections = append(sections, renderCard("全面链路体检", body, w, true))
		return strings.Join(sections, "\n")
	}

	if m.diag == nil {
		var emptyLines []string
		emptyLines = append(emptyLines, styleTitle.Render("尚未执行体检"))
		emptyLines = append(emptyLines, "")
		if m.cfg.Host == "" {
			emptyLines = append(emptyLines, styleSubtle.Render("按 "+styleKey.Render("e")+" 输入目标后按 Enter 直接体检，或在主界面按 "+styleKey.Render("a")+" 一键诊断。"))
		} else {
			emptyLines = append(emptyLines, styleSubtle.Render(fmt.Sprintf("当前目标：%s — 按 %s 执行单项体检，按 %s 执行一键诊断。",
				styleAccent.Render(m.cfg.Host), styleKey.Render("r"), styleKey.Render("a"))))
		}
		emptyLines = append(emptyLines, styleMuted.Render("将分段拆解「本机 → 云中转 (ICMP)」与「云中转 → FRP → 家宽 MC (SLP)」定位晚高峰 QoS 与断流。"))
		sections = append(sections, renderCard("全面链路体检", strings.Join(emptyLines, "\n"), w, false))
		return strings.Join(sections, "\n")
	}

	d := m.diag

	// 2. Score + Server Info + Topology
	statusText := map[string]string{
		"healthy":  "健康 HEALTHY",
		"degraded": "波动 DEGRADED",
		"down":     "不可达 DOWN",
	}[d.OverallStatus]
	if statusText == "" {
		statusText = strings.ToUpper(d.OverallStatus)
	}

	scoreBar := renderMeter(float64(d.HealthScore), 22, scoreColor(d.HealthScore))
	scoreNum := lipgloss.NewStyle().Bold(true).Foreground(scoreColor(d.HealthScore)).Render(fmt.Sprintf("%d / 100", d.HealthScore))

	var topLines []string
	topLines = append(topLines, fmt.Sprintf("%s   健康评分 %s  %s   %s",
		renderBadge(d.OverallStatus, statusText),
		scoreBar,
		scoreNum,
		styleMuted.Render(fmt.Sprintf("(%s · 耗时 %dms)", d.Timestamp, d.DurationMs)),
	))

	if d.MC.ServerInfo != nil {
		si := d.MC.ServerInfo
		motd := si.MOTD
		if motd == "" {
			motd = "(无 MOTD)"
		}
		topLines = append(topLines, "")
		topLines = append(topLines, fmt.Sprintf("%s %s   %s %d/%d   %s %s",
			styleMuted.Render("MC 版本:"), styleTitle.Render(si.VersionName),
			styleMuted.Render("在线:"), si.Online, si.Max,
			styleMuted.Render("MOTD:"), styleSubtle.Render(motd),
		))
	}

	// Three-segment topology
	icmpSeg := styleMuted.Render("ICMP 无响应")
	if d.ICMP.Received > 0 {
		icmpSeg = lipgloss.NewStyle().Foreground(latencyColor(d.ICMP.AvgMs)).Bold(true).
			Render(fmt.Sprintf("ICMP %.1fms (丢包 %.1f%%)", d.ICMP.AvgMs, d.ICMP.LossPct))
	}
	backhaulSeg := styleMuted.Render("回源未知")
	if d.BackhaulDeltaMs != nil {
		sign := "+"
		if *d.BackhaulDeltaMs < 0 {
			sign = ""
		}
		backhaulSeg = lipgloss.NewStyle().Foreground(latencyColor(math.Max(0, *d.BackhaulDeltaMs))).Bold(true).
			Render(fmt.Sprintf("回源 %s%.1fms", sign, *d.BackhaulDeltaMs))
	} else if d.MC.Success > 0 {
		backhaulSeg = lipgloss.NewStyle().Foreground(latencyColor(d.MC.PingAvgMs)).Bold(true).
			Render(fmt.Sprintf("E2E %.1fms", d.MC.PingAvgMs))
	}

	relayNode := d.DNS.ResolvedIP
	if relayNode == "" {
		relayNode = "未解析"
	}
	topLines = append(topLines, "")
	topLines = append(topLines, fmt.Sprintf("  %s  ── %s ──▶  %s  ── %s ──▶  %s",
		stylePill.Render("本机出口"),
		icmpSeg,
		stylePill.Render("云中转 "+relayNode),
		backhaulSeg,
		stylePill.Render(fmt.Sprintf("FRP → 家宽 MC:%d", d.DNS.ResolvedPort)),
	))
	if d.BackhaulNote != "" {
		topLines = append(topLines, "  "+styleMuted.Render(d.BackhaulNote))
	}
	sections = append(sections, renderCard("诊断总览与三段拓扑", strings.Join(topLines, "\n"), w, true))

	// 3. Key Metrics (DNS + ICMP + MC + FRP)
	var kpiLines []string
	// DNS line
	dnsStatus := styleOK.Render("✓ " + d.DNS.ResolvedIP)
	if d.DNS.ResolvedIP == "" {
		dnsStatus = styleErr.Render("✗ " + d.DNS.Error)
	}
	fakeTag := ""
	if d.DNS.FakeIPDetected {
		fakeTag = "  " + renderBadge("warn", "检测到 Fake-IP，已切换真实 IP")
	}
	srvInfo := ""
	if len(d.DNS.SRV) > 0 {
		srvInfo = fmt.Sprintf("  SRV→%s:%d", d.DNS.SRV[0].Target, d.DNS.SRV[0].Port)
	}
	v6Info := styleMuted.Render("无 AAAA")
	if len(d.DNS.DoHIPv6) > 0 {
		v6Info = styleOK.Render("IPv6: " + strings.Join(d.DNS.DoHIPv6, ", "))
	}
	kpiLines = append(kpiLines, fmt.Sprintf("%s %s  %s%s%s  %s",
		padCell(styleSubtle.Render("DNS 解析"), 12), dnsStatus, styleMuted.Render("("+d.DNS.DoHProvider+")"), srvInfo, fakeTag, v6Info))

	// ICMP line
	if d.ICMP.Received > 0 {
		kpiLines = append(kpiLines, fmt.Sprintf("%s 平均 %s · 最小 %s · 最大 %s · 抖动 %s · 丢包 %.1f%% (%d/%d)",
			padCell(styleSubtle.Render("中转 ICMP"), 12),
			lipgloss.NewStyle().Foreground(latencyColor(d.ICMP.AvgMs)).Bold(true).Render(fmtMs(d.ICMP.AvgMs)),
			fmtMs(d.ICMP.MinMs), fmtMs(d.ICMP.MaxMs), fmtMs(d.ICMP.JitterMs),
			d.ICMP.LossPct, d.ICMP.Received, d.ICMP.Sent,
		))
	} else {
		kpiLines = append(kpiLines, fmt.Sprintf("%s %s (%d/%d 收到)",
			padCell(styleSubtle.Render("中转 ICMP"), 12), styleWarn.Render("全部超时 / 目标可能禁 Ping"), d.ICMP.Received, d.ICMP.Sent))
	}

	// MC SLP line
	if d.MC.Success > 0 {
		tunTag := ""
		if d.MC.TUNFakeTCP {
			tunTag = "  " + styleWarn.Render("[疑似 TUN 假握手]")
		}
		kpiLines = append(kpiLines, fmt.Sprintf("%s Ping均值 %s · 抖动 %s · TCP %s · Status %s · 成功 %d/%d (失败率 %.1f%%)%s",
			padCell(styleSubtle.Render("MC 端到端"), 12),
			lipgloss.NewStyle().Foreground(latencyColor(d.MC.PingAvgMs)).Bold(true).Render(fmtMs(d.MC.PingAvgMs)),
			fmtMs(d.MC.PingJitterMs), fmtMs(d.MC.TCPAvgMs), fmtMs(d.MC.StatusAvgMs),
			d.MC.Success, d.MC.Rounds, d.MC.FailPct, tunTag,
		))
	} else {
		kpiLines = append(kpiLines, fmt.Sprintf("%s %s (%d/%d 轮失败)",
			padCell(styleSubtle.Render("MC 端到端"), 12), styleErr.Render("全部失败"), d.MC.Rounds, d.MC.Rounds))
	}

	// FRP port line
	if d.FRPPort != nil {
		if d.FRPPort.OK {
			kpiLines = append(kpiLines, fmt.Sprintf("%s %s (%s)",
				padCell(styleSubtle.Render(fmt.Sprintf("FRP 端口 %d", d.FRPPort.Port)), 12),
				styleOK.Render("✓ 可达"), fmtMs(d.FRPPort.Latency)))
		} else {
			kpiLines = append(kpiLines, fmt.Sprintf("%s %s (%s)",
				padCell(styleSubtle.Render(fmt.Sprintf("FRP 端口 %d", d.FRPPort.Port)), 12),
				styleErr.Render("✗ 不可达"), d.FRPPort.Error))
		}
	}
	sections = append(sections, renderCard("关键指标拆解", strings.Join(kpiLines, "\n"), w, false))

	// 4. Findings
	var fLines []string
	for idx, f := range d.Findings {
		if idx > 0 {
			fLines = append(fLines, "")
		}
		fLines = append(fLines, renderBadge(f.Level, f.Title))
		fLines = append(fLines, "  "+styleSubtle.Render(f.Detail))
		if f.Advice != "" {
			fLines = append(fLines, "  "+styleAccent.Render("建议: ")+styleTitle.Render(f.Advice))
		}
	}
	if len(fLines) == 0 {
		fLines = append(fLines, styleMuted.Render("暂无诊断结论"))
	}
	sections = append(sections, renderCard("自动诊断结论与调优建议", strings.Join(fLines, "\n"), w, false))

	// 5. MC Round-by-round samples
	if len(d.MC.Samples) > 0 {
		var rows []string
		rows = append(rows, styleMuted.Render(joinCells(
			padCell("轮次", 6), padCell("TCP握手", 10), padCell("Status", 10), padCell("E2E Ping", 10), padCell("结果", 8), "备注",
		)))
		for _, s := range d.MC.Samples {
			st := styleOK.Render("✓ OK")
			note := ""
			if !s.OK {
				st = styleErr.Render("✗ FAIL")
				note = s.Error
			}
			rows = append(rows, joinCells(
				padCell(fmt.Sprintf("#%d", s.Round), 6),
				padCell(fmtMs(s.TCPMs), 10),
				padCell(fmtMs(s.StatusMs), 10),
				padCell(fmtMs(s.PingMs), 10),
				padCell(st, 8),
				styleMuted.Render(note),
			))
		}
		sections = append(sections, renderCard("MC SLP 逐轮明细", strings.Join(rows, "\n"), w, false))
	}

	// 6. Traceroute if present
	if d.Trace != nil {
		var tLines []string
		if d.Trace.Error != "" {
			tLines = append(tLines, styleErr.Render(d.Trace.Error))
		} else {
			if d.Trace.SuspectedTUN {
				tLines = append(tLines, styleWarn.Render("▲ 仅 1 跳直达目标，疑似经过代理 TUN，跳点失真"))
			}
			for _, h := range d.Trace.Hops {
				tLines = append(tLines, fmt.Sprintf("  %2d  %-18s  %s",
					h.Hop, h.Address, styleSubtle.Render(strings.Join(h.RTTs, "  "))))
			}
		}
		sections = append(sections, renderCard("路由追踪 Traceroute ("+d.Trace.Target+")", strings.Join(tLines, "\n"), w, false))
	}

	return strings.Join(sections, "\n")
}

func (m model) renderNetInfoCard(w int) string {
	if m.netInfo == nil {
		msg := styleMuted.Render("正在探测本机出口与 IPv6 能力... (按 n 可手动刷新)")
		if m.netInfoRunning {
			msg = m.spinner.View() + " " + msg
		}
		return renderCard("出口与跨网画像", msg, w, false)
	}
	ni := m.netInfo
	clientLoc := strings.TrimSpace(fmt.Sprintf("%s %s %s · %s", ni.Client.Country, ni.Client.Region, ni.Client.City, ni.Client.ISPFamily))
	v6Badge := styleMuted.Render("IPv6: 不可用")
	if ni.ClientIPv6 {
		v6Addr := ni.ClientIPv6Addr
		if v6Addr == "" {
			v6Addr = "支持"
		}
		v6Badge = styleOK.Render("IPv6: " + v6Addr)
	}
	v4Text := ni.ClientIPv4
	if v4Text == "" {
		v4Text = ni.Client.IP
	}

	var lines []string
	lines = append(lines, fmt.Sprintf("%s %s  %s  %s",
		styleSubtle.Render("本机出口:"),
		styleTitle.Render(v4Text),
		styleSubtle.Render("("+clientLoc+")"),
		v6Badge,
	))
	if ni.Target != nil && ni.Target.IP != "" {
		tgLoc := strings.TrimSpace(fmt.Sprintf("%s %s %s · %s", ni.Target.Country, ni.Target.Region, ni.Target.City, ni.Target.ISPFamily))
		lines = append(lines, fmt.Sprintf("%s %s  %s",
			styleSubtle.Render("中转目标:"),
			styleTitle.Render(ni.Target.IP),
			styleSubtle.Render("("+tgLoc+")"),
		))
	}
	if ni.CrossISPHint != "" {
		hintSt := styleOK
		if ni.ClientSuspectedProxy || ni.CrossISP || ni.CrossRegion {
			hintSt = styleWarn
		}
		lines = append(lines, hintSt.Render("● "+ni.CrossISPHint))
	}
	return renderCard("出口与跨网画像", strings.Join(lines, "\n"), w, false)
}

// --- TAB 4: LIVE MONITOR ---

func (m model) renderMonitorTab(w int) string {
	var sections []string

	stateBadge := renderBadge("info", "已暂停")
	if m.monRunning {
		if rem := m.monRemainingSec(); rem > 0 {
			stateBadge = renderBadge("ok", fmt.Sprintf("采样运行中 · 剩余 %ds", rem))
		} else {
			stateBadge = renderBadge("ok", "采样运行中")
		}
	}
	timerLabel := m.monDurationLabel()
	if m.suiteStage == suiteMonitor && monitorDurations[m.monDurationIdx] <= 0 {
		timerLabel = "30s (自动默认)"
	}
	ctrl := fmt.Sprintf("%s   采样间隔: %s   定时: %s   已采样: %d 点   目标: %s",
		stateBadge,
		styleAccent.Render(m.monIntervalLabel()),
		styleAccent.Render(timerLabel),
		len(m.monSamples),
		styleTitle.Render(m.displayTarget()),
	)
	sections = append(sections, renderCard("实时监控控制台", ctrl, w, m.monRunning))

	// Compute stats
	var icmpVals, mcVals []float64
	var icmpOKVals, mcOKVals []float64
	icmpFail, mcFail := 0, 0
	for _, s := range m.monSamples {
		if s.ICMP.OK {
			icmpVals = append(icmpVals, s.ICMP.RTTMs)
			icmpOKVals = append(icmpOKVals, s.ICMP.RTTMs)
		} else {
			icmpVals = append(icmpVals, 0)
			icmpFail++
		}
		if s.MC.OK {
			mcVals = append(mcVals, s.MC.PingMs)
			mcOKVals = append(mcOKVals, s.MC.PingMs)
		} else {
			mcVals = append(mcVals, 0)
			mcFail++
		}
	}

	sparkW := w - 22
	if sparkW < 20 {
		sparkW = 20
	}
	if sparkW > 90 {
		sparkW = 90
	}

	var chartLines []string
	chartLines = append(chartLines, fmt.Sprintf("%s  %s",
		styleSubtle.Render("中转 ICMP :"), renderSparkline(icmpVals, sparkW, colorInfo)))
	chartLines = append(chartLines, fmt.Sprintf("            %s",
		styleMuted.Render(formatSeriesSummary(icmpOKVals, icmpFail, len(m.monSamples)))))
	chartLines = append(chartLines, "")
	chartLines = append(chartLines, fmt.Sprintf("%s  %s",
		styleSubtle.Render("MC 端到端 :"), renderSparkline(mcVals, sparkW, colorAccent)))
	chartLines = append(chartLines, fmt.Sprintf("            %s",
		styleMuted.Render(formatSeriesSummary(mcOKVals, mcFail, len(m.monSamples)))))

	sections = append(sections, renderCard("实时延迟曲线 (× 表示超时/丢包)", strings.Join(chartLines, "\n"), w, false))

	// Recent log table (newest first, up to 15)
	var rows []string
	rows = append(rows, styleMuted.Render(joinCells(
		padCell("时间", 10), padCell("ICMP", 10), padCell("MC TCP", 10), padCell("MC Status", 10), padCell("MC Ping", 10), padCell("回源估算", 10), "状态",
	)))
	if len(m.monSamples) == 0 {
		rows = append(rows, styleMuted.Render("按 Space 启动实时监控（先按 e 设置目标地址）。"))
	} else {
		start := len(m.monSamples) - 1
		limit := start - 14
		if limit < 0 {
			limit = 0
		}
		for i := start; i >= limit; i-- {
			s := m.monSamples[i]
			icmpStr := styleErr.Render("超时")
			if s.ICMP.OK {
				icmpStr = fmtMs(s.ICMP.RTTMs)
			}
			mcStr := styleErr.Render("失败")
			if s.MC.OK {
				mcStr = fmtMs(s.MC.PingMs)
			}
			deltaStr := "--"
			if s.ICMP.OK && s.MC.OK {
				d := s.MC.PingMs - s.ICMP.RTTMs
				deltaStr = fmt.Sprintf("%+.1fms", d)
			}
			st := styleOK.Render("✓")
			if !s.MC.OK {
				st = styleErr.Render("✗ " + s.MC.ErrorKind)
			} else if !s.ICMP.OK {
				st = styleWarn.Render("▲ ICMP丢包")
			}
			rows = append(rows, joinCells(
				padCell(s.Timestamp, 10),
				padCell(icmpStr, 10),
				padCell(fmtMs(s.MC.TCPMs), 10),
				padCell(fmtMs(s.MC.StatusMs), 10),
				padCell(mcStr, 10),
				padCell(deltaStr, 10),
				st,
			))
		}
	}
	sections = append(sections, renderCard("最近采样记录", strings.Join(rows, "\n"), w, false))

	return strings.Join(sections, "\n")
}

func formatSeriesSummary(okVals []float64, failCount, total int) string {
	if total == 0 {
		return "暂无样本"
	}
	lossPct := float64(failCount) / float64(total) * 100
	if len(okVals) == 0 {
		return fmt.Sprintf("全部失败 (失败率 %.1f%%)", lossPct)
	}
	cp := append([]float64(nil), okVals...)
	sort.Float64s(cp)
	sum := 0.0
	for _, v := range cp {
		sum += v
	}
	avg := sum / float64(len(cp))
	p95Idx := int(math.Ceil(float64(len(cp))*0.95)) - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= len(cp) {
		p95Idx = len(cp) - 1
	}
	return fmt.Sprintf("最新 %.1fms · 均值 %.1fms · P95 %.1fms · 最小 %.1fms · 最大 %.1fms · 丢包/失败 %.1f%%",
		okVals[len(okVals)-1], avg, cp[p95Idx], cp[0], cp[len(cp)-1], lossPct)
}

// --- TAB 2: QoS & PMTU ---

func (m model) renderQoSTab(w int) string {
	if m.qosRunning {
		return renderCard("QoS 专项与 PMTU 探测",
			m.spinner.View()+" 正在并发执行 PMTU 阶梯测试 + 串行/4并发对比 + 中转机端口矩阵扫描...",
			w, true)
	}
	if m.qos == nil {
		return renderCard("QoS 专项与 PMTU 探测",
			"按 "+styleKey.Render("r")+" 对当前目标 ("+styleAccent.Render(m.displayTarget())+") 执行：\n"+
				"  • PMTU 最大不分片阶梯探测（1500 / 1480 / 1452 / 1400 / 1280）\n"+
				"  • 单流串行 vs 4 并发流稳定性对比\n"+
				"  • 中转机常用端口矩阵扫描（检查 443 是否适合 FRP TLS 伪装）",
			w, false)
	}
	q := m.qos
	if q.Error != "" {
		return renderCard("QoS 专项与 PMTU 探测", styleErr.Render("✗ "+q.Error), w, true)
	}

	var sections []string

	// 1. PMTU
	var mtuLines []string
	if q.MTU.MaxMTU > 0 {
		mtuLines = append(mtuLines, fmt.Sprintf("最大不分片 MTU: %s   %s",
			styleAccent.Render(fmt.Sprintf("%d", q.MTU.MaxMTU)),
			styleMuted.Render("(目标 "+q.RealIP+" · "+q.Timestamp+")")))
	}
	for _, s := range q.MTU.Samples {
		var st string
		switch s.Status {
		case "ok":
			st = styleOK.Render(fmt.Sprintf("✓ 通过 (%s)", fmtMs(s.RTTMs)))
		case "frag_needed":
			st = styleWarn.Render("▲ 需分片 (DF拒绝)")
		default:
			st = styleErr.Render("✗ 超时")
		}
		bar := renderMeter(float64(s.MTU)/1500.0*100, 16, colorAccent)
		if s.Status != "ok" {
			bar = renderMeter(float64(s.MTU)/1500.0*100, 16, colorMuted)
		}
		mtuLines = append(mtuLines, fmt.Sprintf("  MTU %-4d (payload %-4d)  %s  %s", s.MTU, s.Payload, bar, st))
	}
	if q.MTU.Advice != "" {
		mtuLines = append(mtuLines, "", styleSubtle.Render(q.MTU.Advice))
	}
	sections = append(sections, renderCard("PMTU 最大不分片阶梯探测", strings.Join(mtuLines, "\n"), w, true))

	// 2. Concurrency
	c := q.Concurrency
	var cLines []string
	cLines = append(cLines, fmt.Sprintf("测试协议: %s", styleAccent.Render(strings.ToUpper(c.Mode))))
	cLines = append(cLines, fmt.Sprintf("  串行 8 次  : 成功 %d/%d · 均值 %s · 峰值 %s · 抖动 %s",
		c.Serial.Success, c.Serial.Attempts, fmtMs(c.Serial.AvgMs), fmtMs(c.Serial.MaxMs), fmtMs(c.Serial.JitterMs)))
	cLines = append(cLines, fmt.Sprintf("  4并发 × 2波: 成功 %d/%d · 均值 %s · 峰值 %s · 抖动 %s",
		c.Parallel.Success, c.Parallel.Attempts, fmtMs(c.Parallel.AvgMs), fmtMs(c.Parallel.MaxMs), fmtMs(c.Parallel.JitterMs)))
	cLines = append(cLines, "", styleTitle.Render(c.Conclusion))
	if c.Limitation != "" {
		cLines = append(cLines, styleMuted.Render(c.Limitation))
	}
	sections = append(sections, renderCard("单流串行 vs 4 并发稳定性对比", strings.Join(cLines, "\n"), w, false))

	// 3. Port Matrix
	var pLines []string
	pLines = append(pLines, styleMuted.Render(joinCells(
		padCell("端口", 8), padCell("用途说明", 20), padCell("状态", 10), padCell("耗时", 10), "备注",
	)))
	for _, p := range q.Ports {
		st := styleMuted.Render("○ 无响应")
		if p.OK {
			st = styleOK.Render("● 可达")
		}
		pLines = append(pLines, joinCells(
			padCell(fmt.Sprintf("%d", p.Port), 8),
			padCell(p.Label, 20),
			padCell(st, 10),
			padCell(fmtMs(p.LatencyMs), 10),
			styleSubtle.Render(p.Note),
		))
	}
	if q.Port443Note != "" {
		pLines = append(pLines, "", styleAccent.Render("443 端口评估: ")+styleSubtle.Render(q.Port443Note))
	}
	sections = append(sections, renderCard("中转机常用端口矩阵", strings.Join(pLines, "\n"), w, false))

	return strings.Join(sections, "\n")
}

// --- TAB 3: MULTI-DNS BENCH ---

func (m model) renderDNSTab(w int) string {
	pingFlag := styleMuted.Render("关闭")
	if m.dnsPingResult {
		pingFlag = styleOK.Render("开启 (附加目标 IP Ping)")
	}
	if m.dnsRunning {
		return renderCard("多 DNS 并发解析对比",
			m.spinner.View()+" 正在并发查询本机系统 / 阿里 / 腾讯 / Cloudflare / Google / 114 / 百度 DNS...",
			w, true)
	}
	if m.dns == nil {
		return renderCard("多 DNS 并发解析对比",
			fmt.Sprintf("当前目标: %s   附加目标 Ping: %s\n\n按 %s 运行多公共 DNS 并发解析对比，按 %s 切换是否附带 Ping。",
				styleAccent.Render(m.displayTarget()), pingFlag, styleKey.Render("r"), styleKey.Render("p")),
			w, false)
	}

	d := m.dns
	var sections []string

	badge := renderBadge("ok", "解析一致")
	if len(d.UniqueIPv4s) == 0 {
		badge = renderBadge("error", "未解析到真实 IPv4")
	} else if !d.Consistent {
		badge = renderBadge("warn", fmt.Sprintf("存在 %d 个不同 IP", len(d.UniqueIPv4s)))
	}

	var sumLines []string
	sumLines = append(sumLines, fmt.Sprintf("%s   最快 DoH: %s   附加 Ping: %s",
		badge, styleAccent.Render(nonEmpty(d.FastestDNS, "--")), pingFlag))
	sumLines = append(sumLines, "", styleSubtle.Render(d.Summary))
	sections = append(sections, renderCard("DNS 一致性评估 ("+d.Host+")", strings.Join(sumLines, "\n"), w, true))

	var rows []string
	rows = append(rows, styleMuted.Render(joinCells(
		padCell("DNS 服务商", 24), padCell("协议", 8), padCell("解析耗时", 10), padCell("IPv4 结果", 18), padCell("目标Ping", 10), "标记/错误",
	)))
	for _, it := range d.Items {
		ipStr := "--"
		if len(it.IPv4) > 0 {
			ipStr = strings.Join(it.IPv4, ",")
		}
		pingStr := "--"
		if it.PingOK {
			pingStr = fmtMs(it.PingMs)
		}
		var tag string
		if !it.OK {
			tag = styleErr.Render("✗ " + it.Error)
		} else if it.FakeIP {
			tag = styleWarn.Render("▲ Fake-IP")
		} else if len(it.SRV) > 0 {
			tag = styleInfo.Render(fmt.Sprintf("SRV:%d", it.ResolvedPort))
		} else {
			tag = styleOK.Render("✓")
		}
		rows = append(rows, joinCells(
			padCell(it.Label, 24),
			padCell(it.Protocol, 8),
			padCell(fmtMs(it.LatencyMs), 10),
			padCell(ipStr, 18),
			padCell(pingStr, 10),
			tag,
		))
	}
	sections = append(sections, renderCard("各 DNS 解析明细", strings.Join(rows, "\n"), w, false))

	return strings.Join(sections, "\n")
}

// --- TAB 5: FRP STUDIO ---

func (m model) renderFRPTab(w int) string {
	bundle := generateFRPBundle(m.frpParams)
	var sections []string

	var headLines []string
	headLines = append(headLines, fmt.Sprintf("当前策略: %s   %s",
		styleAccent.Render(bundle.ModeLabel), styleMuted.Render("(按 m 切换)")))
	headLines = append(headLines, fmt.Sprintf("中转地址: %s   FRP端口: %d   MC端口: %d   Token: %s   %s",
		styleTitle.Render(m.frpParams.ServerAddr),
		m.frpParams.BindPort,
		m.frpParams.MCPort,
		styleSubtle.Render(m.frpParams.Token),
		styleMuted.Render("(按 t 编辑)"),
	))
	headLines = append(headLines, "", renderBadge(bundle.HintLevel, bundle.Hint))
	if bundle.AddrWarn != "" {
		headLines = append(headLines, styleWarn.Render("▲ "+bundle.AddrWarn))
	}
	sections = append(sections, renderCard("FRP 抗 QoS 配置工作台", strings.Join(headLines, "\n"), w, true))

	codeW := w - 6
	if codeW < 30 {
		codeW = 30
	}
	if bundle.Caddyfile != "" {
		sections = append(sections, renderCard("Caddyfile (阿里云侧前置 HTTPS/WSS 反代)",
			styleCodeBox.Width(codeW).Render(strings.TrimRight(bundle.Caddyfile, "\n")), w, false))
	}
	sections = append(sections, renderCard("frps.toml (阿里云轻量侧)",
		styleCodeBox.Width(codeW).Render(strings.TrimRight(bundle.FRPS, "\n")), w, false))
	sections = append(sections, renderCard("frpc.toml (家宽 MC 宿主机侧)",
		styleCodeBox.Width(codeW).Render(strings.TrimRight(bundle.FRPC, "\n")), w, false))
	sections = append(sections, renderCard("双端 Linux 内核 BBR + 防空闲降速命令",
		styleCodeBox.Width(codeW).Render(bundle.BBRCommand), w, false))

	return strings.Join(sections, "\n")
}

// --- TAB 6: HISTORY ---

func (m model) renderHistoryTab(w int) string {
	var sections []string

	if len(m.history) == 0 {
		return renderCard("本地诊断历史快照 (.mc-net-doctor/history.json)",
			"暂无历史记录。在「1 体检」中执行体检后，结果会自动保存至此（最多保留 15 条）。",
			w, false)
	}

	var rows []string
	rows = append(rows, styleMuted.Render("  "+joinCells(
		padCell("时间", 19), padCell("目标", 22), padCell("评分", 6), padCell("ICMP均值", 10), padCell("MC Ping", 10), padCell("回源增量", 10), "状态",
	)))
	for i, h := range m.history {
		cursor := "  "
		if i == m.histCursor {
			cursor = styleAccent.Render("▸ ")
		}
		d := h.Diagnose
		delta := "--"
		if d.BackhaulDeltaMs != nil {
			delta = fmt.Sprintf("%+.1fms", *d.BackhaulDeltaMs)
		}
		target := h.Host
		if h.Port > 0 {
			target = fmt.Sprintf("%s:%d", h.Host, h.Port)
		}
		if len(target) > 22 {
			target = target[:19] + "..."
		}
		line := joinCells(
			padCell(h.SavedAt, 19),
			padCell(target, 22),
			padCell(fmt.Sprintf("%d", d.HealthScore), 6),
			padCell(fmtMs(d.ICMP.AvgMs), 10),
			padCell(fmtMs(d.MC.PingAvgMs), 10),
			padCell(delta, 10),
			d.OverallStatus,
		)
		if i == m.histCursor {
			rows = append(rows, cursor+styleTitle.Render(line))
		} else {
			rows = append(rows, cursor+styleSubtle.Render(line))
		}
	}
	sections = append(sections, renderCard(fmt.Sprintf("历史快照列表 (%d/%d) — Enter 载入体检页 · d 删除 · x 导出JSON", len(m.history), maxHistoryEntries),
		strings.Join(rows, "\n"), w, true))

	// Selected entry preview
	if m.histCursor >= 0 && m.histCursor < len(m.history) {
		sel := m.history[m.histCursor]
		d := sel.Diagnose
		var det []string
		det = append(det, fmt.Sprintf("目标: %s (%s:%d)   评分: %d/100   耗时: %dms",
			styleTitle.Render(sel.Host), d.DNS.ResolvedIP, d.DNS.ResolvedPort, d.HealthScore, d.DurationMs))
		det = append(det, fmt.Sprintf("ICMP: 均值 %s · 抖动 %s · 丢包 %.1f%%   |   MC: 均值 %s · 抖动 %s · 失败率 %.1f%%",
			fmtMs(d.ICMP.AvgMs), fmtMs(d.ICMP.JitterMs), d.ICMP.LossPct,
			fmtMs(d.MC.PingAvgMs), fmtMs(d.MC.PingJitterMs), d.MC.FailPct))
		for _, f := range d.Findings {
			det = append(det, "  "+renderBadge(f.Level, f.Title))
		}
		sections = append(sections, renderCard("选中快照摘要 ("+sel.SavedAt+")", strings.Join(det, "\n"), w, false))
	}

	return strings.Join(sections, "\n")
}

// --- MODALS ---

func (m model) renderTargetModal() string {
	labels := []string{
		"目标域名 / IP",
		"MC 端口 (0=SRV/25565)",
		"FRP 端口 (可选, 0=不测)",
		"DNS (auto/system/alidns/dnspod/IP)",
		"ICMP 次数 (默认 10)",
		"MC 轮次 (默认 6)",
	}
	var lines []string
	lines = append(lines, styleMuted.Render("Tab/↑/↓ 切项  ·  Space 开关路由追踪"))
	lines = append(lines, "")
	for i, lbl := range labels {
		prefix := "  "
		if i == m.modalFocus {
			prefix = styleAccent.Render("▸ ")
		}
		lines = append(lines, fmt.Sprintf("%s%s %s", prefix, padCell(styleSubtle.Render(lbl), 34), m.targetInputs[i].View()))
	}
	trPrefix := "  "
	if m.modalFocus == len(labels) {
		trPrefix = styleAccent.Render("▸ ")
	}
	trVal := "[ ] 关闭"
	if m.modalTrace {
		trVal = styleOK.Render("[✓] 开启（较慢，约 +8~15s）")
	}
	lines = append(lines, fmt.Sprintf("%s%s %s", trPrefix, padCell(styleSubtle.Render("执行 Traceroute 路由追踪"), 34), trVal))
	title := "编辑诊断目标参数"
	enterLabel := "保存并体检"
	switch m.modalAfter {
	case afterSuite:
		title = "配置诊断目标 · 一键诊断"
		enterLabel = "保存并一键诊断"
	case afterQoS:
		title = "配置诊断目标 · QoS 专项"
		enterLabel = "保存并测QoS"
	case afterDNS:
		title = "配置诊断目标 · DNS 测速"
		enterLabel = "保存并测DNS"
	case afterMonitor:
		title = "配置诊断目标 · 实时监控"
		enterLabel = "保存并启动监控"
	}

	if m.toast != "" {
		toastStyle := styleOK
		if m.toastErr {
			toastStyle = styleErr
		}
		lines = append(lines, "", toastStyle.Render(m.toast))
	}
	lines = append(lines, "")
	lines = append(lines, styleKey.Render("Enter")+" "+enterLabel+"  ·  "+styleKey.Render("Ctrl+S")+" 仅保存  ·  "+styleKey.Render("Esc")+" 取消")
	if m.modalAfter == afterDiagnose {
		lines = append(lines, styleMuted.Render("如需一次跑完 体检→QoS→DNS→定时监控，保存后在主界面按 a"))
	}

	boxW := m.width - 8
	if boxW > 84 {
		boxW = 84
	}
	if boxW < 54 {
		boxW = 54
	}
	box := renderCard(title, strings.Join(lines, "\n"), boxW, true)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

func (m model) renderFRPModal() string {
	labels := []string{
		"中转机 IP / 域名",
		"FRP 对外端口 (默认 443)",
		"MC 端口 (默认 25565)",
		"认证 Token",
	}
	var lines []string
	lines = append(lines, styleSubtle.Render("编辑 FRP 抗 QoS 配置生成参数（Tab/↑/↓ 切换，Enter 保存，Esc 取消）"))
	lines = append(lines, "")
	for i, lbl := range labels {
		prefix := "  "
		if i == m.modalFocus {
			prefix = styleAccent.Render("▸ ")
		}
		lines = append(lines, fmt.Sprintf("%s%s %s", prefix, padCell(styleSubtle.Render(lbl), 26), m.frpInputs[i].View()))
	}
	if m.toast != "" {
		toastStyle := styleOK
		if m.toastErr {
			toastStyle = styleErr
		}
		lines = append(lines, "", toastStyle.Render(m.toast))
	}

	boxW := m.width - 8
	if boxW > 78 {
		boxW = 78
	}
	if boxW < 50 {
		boxW = 50
	}
	box := renderCard("编辑 FRP 配置参数", strings.Join(lines, "\n"), boxW, true)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// padCell pads s on the right with spaces to reach visual width w (ANSI & CJK aware).
func padCell(s string, w int) string {
	vw := lipgloss.Width(s)
	if vw >= w {
		return s
	}
	return s + strings.Repeat(" ", w-vw)
}

func joinCells(cells ...string) string {
	return strings.Join(cells, " ")
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
