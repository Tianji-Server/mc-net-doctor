package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- Client & Target Geo/ISP Network Profile ---

type IPGeoInfo struct {
	IP       string `json:"ip"`
	Country  string `json:"country"`
	Region   string `json:"region"`
	City     string `json:"city"`
	ISP      string `json:"isp"`
	AS       string `json:"as"`
	Error    string `json:"error,omitempty"`
}

type NetInfoResponse struct {
	Client       IPGeoInfo  `json:"client"`
	Target       *IPGeoInfo `json:"target,omitempty"`
	ClientIPv6   bool       `json:"clientIPv6"`
	CrossRegion  bool       `json:"crossRegion"`
	CrossISPHint string     `json:"crossISPHint,omitempty"`
}

func fetchIPGeo(ctx context.Context, ip string) IPGeoInfo {
	info := IPGeoInfo{IP: ip}
	endpoint := "http://ip-api.com/json/?lang=zh-CN&fields=status,message,country,regionName,city,isp,as,query"
	if ip != "" {
		endpoint = fmt.Sprintf("http://ip-api.com/json/%s?lang=zh-CN&fields=status,message,country,regionName,city,isp,as,query", ip)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	resp, err := client.Do(req)
	if err != nil {
		info.Error = "归属地查询超时"
		return info
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		info.Error = err.Error()
		return info
	}
	var raw struct {
		Status     string `json:"status"`
		Message    string `json:"message"`
		Country    string `json:"country"`
		RegionName string `json:"regionName"`
		City       string `json:"city"`
		ISP        string `json:"isp"`
		AS         string `json:"as"`
		Query      string `json:"query"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		info.Error = "解析归属地失败"
		return info
	}
	if raw.Status != "success" {
		info.Error = raw.Message
		return info
	}
	info.IP = raw.Query
	info.Country = raw.Country
	info.Region = raw.RegionName
	info.City = raw.City
	info.ISP = raw.ISP
	info.AS = raw.AS
	return info
}

func checkClientIPv6(ctx context.Context) bool {
	targets := []string{"[2400:3200::1]:53", "[2402:4e00::]:53"}
	d := &net.Dialer{Timeout: 1800 * time.Millisecond}
	for _, t := range targets {
		c, err := d.DialContext(ctx, "tcp6", t)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

func runNetInfo(ctx context.Context, targetIP string) NetInfoResponse {
	res := NetInfoResponse{}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res.Client = fetchIPGeo(ctx, "")
	}()
	go func() {
		defer wg.Done()
		res.ClientIPv6 = checkClientIPv6(ctx)
	}()
	if targetIP != "" && net.ParseIP(targetIP) != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tg := fetchIPGeo(ctx, targetIP)
			res.Target = &tg
		}()
	}
	wg.Wait()

	if res.Target != nil && res.Client.Region != "" && res.Target.Region != "" {
		if res.Client.Region != res.Target.Region {
			res.CrossRegion = true
			res.CrossISPHint = fmt.Sprintf("当前出口在 %s（%s），中转位于 %s（%s），存在跨省链路，晚高峰省际结算口容易出现 QoS 波动。",
				res.Client.Region, res.Client.ISP, res.Target.Region, res.Target.ISP)
		} else {
			res.CrossISPHint = fmt.Sprintf("当前出口与中转同处 %s，地域匹配度良好。", res.Client.Region)
		}
	}
	return res
}

// --- QoS Special Diagnostics: PMTU + Concurrency Compare + Port Matrix ---

type QoSTestRequest struct {
	Host      string `json:"host"`
	RealIP    string `json:"realIP"`
	Port      int    `json:"port"`
	FRPPort   int    `json:"frpPort"`
	PreferDoH bool   `json:"preferDoH"`
	DNSServer string `json:"dnsServer"`
}

type MTUSample struct {
	MTU     int     `json:"mtu"`
	Payload int     `json:"payload"`
	OK      bool    `json:"ok"`
	RTTMs   float64 `json:"rttMs"`
}

type MTUResult struct {
	MaxMTU  int         `json:"maxMTU"`
	Advice  string      `json:"advice"`
	Samples []MTUSample `json:"samples"`
}

type FlowModeStats struct {
	Attempts int     `json:"attempts"`
	Success  int     `json:"success"`
	AvgMs    float64 `json:"avgMs"`
	MaxMs    float64 `json:"maxMs"`
	JitterMs float64 `json:"jitterMs"`
}

type ConcurrencyResult struct {
	Mode       string        `json:"mode"` // "mc-slp" or "tcp"
	Serial     FlowModeStats `json:"serial"`
	Parallel   FlowModeStats `json:"parallel"`
	Conclusion string        `json:"conclusion"`
}

type PortMatrixItem struct {
	Port      int     `json:"port"`
	Label     string  `json:"label"`
	OK        bool    `json:"ok"`
	LatencyMs float64 `json:"latencyMs"`
	Note      string  `json:"note,omitempty"`
}

type QoSTestResponse struct {
	Timestamp   string            `json:"timestamp"`
	RealIP      string            `json:"realIP"`
	Port        int               `json:"port"`
	MTU         MTUResult         `json:"mtu"`
	Concurrency ConcurrencyResult `json:"concurrency"`
	Ports       []PortMatrixItem  `json:"ports"`
	Port443Free bool              `json:"port443Free"`
	Error       string            `json:"error,omitempty"`
}

func testSingleMTU(ctx context.Context, target string, mtu int) MTUSample {
	payload := mtu - 28 // IPv4 header (20) + ICMP header (8)
	s := MTUSample{MTU: mtu, Payload: payload}
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(pCtx, "ping", "-n", "1", "-w", "1200", "-f", "-l", strconv.Itoa(payload), target)
	} else if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1200", "-D", "-s", strconv.Itoa(payload), target)
	} else {
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1", "-M", "do", "-s", strconv.Itoa(payload), target)
	}
	out, _ := cmd.CombinedOutput()
	for _, rawLine := range bytes.Split(out, []byte("\n")) {
		line := string(rawLine)
		if !rePingReplyKW.MatchString(line) {
			continue
		}
		if m := rePingTime.FindStringSubmatch(line); len(m) == 3 {
			v, _ := strconv.ParseFloat(m[2], 64)
			if m[1] == "<" && v == 1 {
				v = 0.5
			}
			s.OK = true
			s.RTTMs = round2(v)
			return s
		}
	}
	return s
}

func runMTUTest(ctx context.Context, ip string) MTUResult {
	// Skip IPv6 for IPv4-specific -l payload test
	if parsed := net.ParseIP(ip); parsed == nil || parsed.To4() == nil {
		return MTUResult{Advice: "当前目标为 IPv6 地址，已跳过 IPv4 PMTU 分片测试。"}
	}
	candidates := []int{1500, 1480, 1452, 1400, 1280}
	res := MTUResult{Samples: make([]MTUSample, len(candidates))}
	var wg sync.WaitGroup
	for i, mtu := range candidates {
		wg.Add(1)
		go func(idx, m int) {
			defer wg.Done()
			res.Samples[idx] = testSingleMTU(ctx, ip, m)
		}(i, mtu)
	}
	wg.Wait()

	for _, s := range res.Samples {
		if s.OK && s.MTU > res.MaxMTU {
			res.MaxMTU = s.MTU
		}
	}
	switch {
	case res.MaxMTU >= 1480:
		res.Advice = fmt.Sprintf("路径最大不分片 MTU 为 %d（良好），正常 TCP/FRP 无需下调，如叠加 WireGuard/GRE 隧道建议设 1380~1420。", res.MaxMTU)
	case res.MaxMTU >= 1400:
		res.Advice = fmt.Sprintf("路径最大不分片 MTU 偏低（%d），PPPoE 或隧道封包容易触发分片丢包，建议隧道 MTU 降至 %d 以下。", res.MaxMTU, res.MaxMTU-60)
	case res.MaxMTU > 0:
		res.Advice = fmt.Sprintf("路径 MTU 受限（仅 %d 通行），晚高峰分片重传风险高，请务必调低路由器/隧道 MTU 至 1280。", res.MaxMTU)
	default:
		res.Advice = "ICMP 不分片探测全部无响应（可能对端禁 Ping 或中间节点拦截大包 ICMP）。"
	}
	return res
}

func runConcurrencyQoSTest(ctx context.Context, ip, host string, port int) ConcurrencyResult {
	res := ConcurrencyResult{Mode: "mc-slp"}

	// Quick probe: decide if MC-SLP responds; if not, benchmark TCP connect
	first, _ := singleMCSLPPing(ctx, ip, host, port, 1)
	useMC := first.OK
	if !useMC {
		res.Mode = "tcp"
	}

	probeOnce := func(idx int) (bool, float64) {
		if useMC {
			s, _ := singleMCSLPPing(ctx, ip, host, port, idx)
			return s.OK, s.PingMs
		}
		pr := probeTCPPort(ctx, ip, port)
		if pr == nil {
			return false, 0
		}
		return pr.OK, pr.Latency
	}

	// 1. Serial 4 attempts
	var sVals []float64
	res.Serial.Attempts = 4
	for i := 1; i <= 4; i++ {
		ok, ms := probeOnce(i)
		if ok {
			res.Serial.Success++
			sVals = append(sVals, ms)
		}
	}
	if len(sVals) > 0 {
		_, res.Serial.AvgMs, res.Serial.MaxMs, res.Serial.JitterMs = calcStats(sVals)
	}

	// 2. Parallel 4 attempts
	var pVals []float64
	var mu sync.Mutex
	var wg sync.WaitGroup
	res.Parallel.Attempts = 4
	for i := 1; i <= 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ok, ms := probeOnce(idx)
			mu.Lock()
			if ok {
				res.Parallel.Success++
				pVals = append(pVals, ms)
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if len(pVals) > 0 {
		_, res.Parallel.AvgMs, res.Parallel.MaxMs, res.Parallel.JitterMs = calcStats(pVals)
	}

	switch {
	case res.Serial.Success == 0 && res.Parallel.Success == 0:
		res.Conclusion = "串行与 4 并发探测均失败，端口不可达或回源已断开。"
	case res.Parallel.Success < res.Serial.Success:
		res.Conclusion = "并发连接出现失败，疑似中转机连接数/突发限流，或 FRP 连接池不足（建议增大 transport.poolCount 并关闭 tcpMux）。"
	case res.Serial.AvgMs > 0 && res.Parallel.MaxMs > res.Serial.AvgMs*1.8 && res.Parallel.MaxMs > 80:
		res.Conclusion = fmt.Sprintf("4 并发下出现明显长尾尖刺（峰值 %.1fms vs 串行均值 %.1fms），存在排队拥塞或 tcpMux 队头阻塞风险。", res.Parallel.MaxMs, res.Serial.AvgMs)
	default:
		res.Conclusion = fmt.Sprintf("串行均值 %.1fms、4 并发均值 %.1fms（峰值 %.1fms），多连接稳定性正常。", res.Serial.AvgMs, res.Parallel.AvgMs, res.Parallel.MaxMs)
	}
	return res
}

func runPortMatrix(ctx context.Context, ip string, mcPort, frpPort int) ([]PortMatrixItem, bool) {
	type spec struct {
		port  int
		label string
	}
	raw := []spec{
		{mcPort, "MC 游戏端口"},
		{443, "HTTPS / 推荐 FRP 伪装口"},
		{8443, "备选 TLS 端口"},
		{80, "HTTP 端口"},
		{7000, "FRP 默认控制口"},
		{25565, "MC 默认端口"},
	}
	if frpPort > 0 {
		raw = append([]spec{{frpPort, "自定义 FRP 端口"}}, raw...)
	}

	seen := map[int]bool{}
	specs := make([]spec, 0, len(raw))
	for _, sp := range raw {
		if sp.port <= 0 || seen[sp.port] {
			continue
		}
		seen[sp.port] = true
		specs = append(specs, sp)
	}

	items := make([]PortMatrixItem, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, s spec) {
			defer wg.Done()
			pr := probeTCPPort(ctx, ip, s.port)
			item := PortMatrixItem{
				Port:  s.port,
				Label: s.label,
			}
			if pr != nil {
				item.OK = pr.OK
				item.LatencyMs = pr.Latency
				if pr.OK && pr.Latency < 2.0 {
					item.Note = "极低握手(可能受本地TUN影响)"
				} else if !pr.OK {
					item.Note = "未开放 / 超时"
				}
			}
			items[idx] = item
		}(i, sp)
	}
	wg.Wait()

	sort.Slice(items, func(i, j int) bool { return items[i].Port < items[j].Port })
	port443Free := true
	for _, it := range items {
		if it.Port == 443 && it.OK {
			port443Free = false
		}
	}
	return items, port443Free
}

func runQoSTest(ctx context.Context, req QoSTestRequest) QoSTestResponse {
	host, port := parseHostPortInput(req.Host, req.Port)
	ip := strings.TrimSpace(req.RealIP)
	if ip == "" {
		var dns DNSResult
		if strings.TrimSpace(req.DNSServer) != "" && req.DNSServer != "auto" {
			dns = resolveTargetWithCustomDNS(ctx, host, port, req.DNSServer)
		} else {
			dns = resolveTargetDNS(ctx, host, port, req.PreferDoH)
		}
		ip = dns.ResolvedIP
		port = dns.ResolvedPort
	}
	if port <= 0 {
		port = 25565
	}
	resp := QoSTestResponse{
		Timestamp: time.Now().Format("2006-01-02 15:04:05"),
		RealIP:    ip,
		Port:      port,
	}
	if ip == "" {
		resp.Error = "无法解析目标 IP"
		return resp
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		resp.MTU = runMTUTest(ctx, ip)
	}()
	go func() {
		defer wg.Done()
		resp.Concurrency = runConcurrencyQoSTest(ctx, ip, host, port)
	}()
	go func() {
		defer wg.Done()
		resp.Ports, resp.Port443Free = runPortMatrix(ctx, ip, port, req.FRPPort)
	}()
	wg.Wait()
	return resp
}
