package doctor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- Request & Response Types ---

type DiagnoseRequest struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	FRPPort       int    `json:"frpPort"`
	PingCount     int    `json:"pingCount"`
	MCRounds      int    `json:"mcRounds"`
	RunTraceroute bool   `json:"runTraceroute"`
	PreferDoH     bool   `json:"preferDoH"`
	DNSServer     string `json:"dnsServer"` // "", "auto", "system", "alidns", "dnspod", "cloudflare", "google", "IP", "https://..."
}

type ProbeRequest struct {
	Host      string `json:"host"`
	RealIP    string `json:"realIP"`
	Port      int    `json:"port"`
	FRPPort   int    `json:"frpPort"`
	PreferDoH bool   `json:"preferDoH"`
	DNSServer string `json:"dnsServer"`
}

type SRVRecord struct {
	Target   string `json:"target"`
	Port     int    `json:"port"`
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
}

type DNSResult struct {
	InputHost       string      `json:"inputHost"`
	SystemIPs       []string    `json:"systemIPs"`
	DoHIPv4         []string    `json:"dohIPv4"`
	DoHIPv6         []string    `json:"dohIPv6"`
	SRV             []SRVRecord `json:"srv"`
	FakeIPDetected  bool        `json:"fakeIPDetected"`
	DoHProvider     string      `json:"dohProvider"`
	ResolvedHost    string      `json:"resolvedHost"`
	ResolvedIP      string      `json:"resolvedIP"`
	ResolvedPort    int         `json:"resolvedPort"`
	Error           string      `json:"error,omitempty"`
}

type PingSample struct {
	Seq     int     `json:"seq"`
	OK      bool    `json:"ok"`
	RTTMs   float64 `json:"rttMs"`
	TTL     int     `json:"ttl,omitempty"`
	Error   string  `json:"error,omitempty"`
}

type PingStats struct {
	Target   string       `json:"target"`
	Sent     int          `json:"sent"`
	Received int          `json:"received"`
	LossPct  float64      `json:"lossPct"`
	MinMs    float64      `json:"minMs"`
	AvgMs    float64      `json:"avgMs"`
	MaxMs    float64      `json:"maxMs"`
	JitterMs float64      `json:"jitterMs"`
	Samples  []PingSample `json:"samples"`
}

type MCServerInfo struct {
	VersionName string `json:"versionName"`
	Protocol    int    `json:"protocol"`
	Online      int    `json:"online"`
	Max         int    `json:"max"`
	MOTD        string `json:"motd"`
	Favicon     string `json:"favicon,omitempty"`
}

type MCSample struct {
	Round      int     `json:"round"`
	TCPMs      float64 `json:"tcpMs"`
	StatusMs   float64 `json:"statusMs"`
	PingMs     float64 `json:"pingMs"`
	StatusOK   bool    `json:"statusOK"`
	PingOK     bool    `json:"pingOK"`
	OK         bool    `json:"ok"`
	ErrorKind  string  `json:"errorKind,omitempty"`
	Error      string  `json:"error,omitempty"`
}

type MCStats struct {
	Target       string         `json:"target"`
	Rounds       int            `json:"rounds"`
	Success      int            `json:"success"`
	StatusOnly   int            `json:"statusOnly"`
	FailPct      float64        `json:"failPct"`
	TCPAvgMs     float64        `json:"tcpAvgMs"`
	StatusAvgMs  float64        `json:"statusAvgMs"`
	PingMinMs    float64        `json:"pingMinMs"`
	PingAvgMs    float64        `json:"pingAvgMs"`
	PingMaxMs    float64        `json:"pingMaxMs"`
	PingJitterMs float64        `json:"pingJitterMs"`
	ErrorCounts  map[string]int `json:"errorCounts"`
	TUNFakeTCP   bool           `json:"tunFakeTCP"`
	ServerInfo   *MCServerInfo  `json:"serverInfo,omitempty"`
	Samples      []MCSample     `json:"samples"`
}

type PortProbeResult struct {
	Port     int     `json:"port"`
	OK       bool    `json:"ok"`
	Latency  float64 `json:"latencyMs"`
	Error    string  `json:"error,omitempty"`
}

type TraceHop struct {
	Hop     int      `json:"hop"`
	Address string   `json:"address"`
	RTTs    []string `json:"rtts"`
	Raw     string   `json:"raw"`
}

type TraceResult struct {
	Target         string     `json:"target"`
	Hops           []TraceHop `json:"hops"`
	SuspectedTUN   bool       `json:"suspectedTUN"`
	Error          string     `json:"error,omitempty"`
}

type Finding struct {
	Level  string `json:"level"` // ok, warn, error, info
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Advice string `json:"advice,omitempty"`
}

type DiagnoseResponse struct {
	Timestamp         string           `json:"timestamp"`
	DurationMs        int64            `json:"durationMs"`
	DNS               DNSResult        `json:"dns"`
	ICMP              PingStats        `json:"icmp"`
	MC                MCStats          `json:"mc"`
	FRPPort           *PortProbeResult `json:"frpPort,omitempty"`
	Trace             *TraceResult     `json:"trace,omitempty"`
	BackhaulDeltaMs   *float64         `json:"backhaulDeltaMs,omitempty"`
	BackhaulNote      string           `json:"backhaulNote,omitempty"`
	OverallStatus     string           `json:"overallStatus"` // healthy, degraded, down
	HealthScore       int              `json:"healthScore"`   // 0-100
	Findings          []Finding        `json:"findings"`
}

type ProbeResponse struct {
	Timestamp string           `json:"timestamp"`
	RealIP    string           `json:"realIP"`
	Port      int              `json:"port"`
	ICMP      PingSample       `json:"icmp"`
	MC        MCSample         `json:"mc"`
	FRPPort   *PortProbeResult `json:"frpPort,omitempty"`
}

// --- DoH & DNS Resolution ---

type dohResponse struct {
	Status int `json:"Status"`
	Answer []struct {
		Name string `json:"name"`
		Type int    `json:"type"`
		TTL  int    `json:"TTL"`
		Data string `json:"data"`
	} `json:"Answer"`
}

var dohEndpoints = []struct {
	Name string
	URL  string
}{
	{"AliDNS (223.5.5.5)", "https://223.5.5.5/resolve"},
	{"DNSPod (doh.pub)", "https://doh.pub/resolve"},
}

var dohHTTPClient = &http.Client{
	Timeout: 4500 * time.Millisecond,
	Transport: &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	},
}

func queryDoH(ctx context.Context, name, qtype string) (*dohResponse, string, error) {
	var lastErr error
	for _, ep := range dohEndpoints {
		u := fmt.Sprintf("%s?name=%s&type=%s", ep.URL, url.QueryEscape(name), url.QueryEscape(qtype))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := dohHTTPClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			lastErr = fmt.Errorf("status %d: %v", resp.StatusCode, err)
			continue
		}
		var dr dohResponse
		if err := json.Unmarshal(body, &dr); err != nil {
			lastErr = err
			continue
		}
		return &dr, ep.Name, nil
	}
	return nil, "", lastErr
}

var fakeIPNets = func() []*net.IPNet {
	cidrs := []string{
		"198.18.0.0/15", // Clash / Mihomo / sing-box IPv4 Fake-IP (RFC 2544)
		"2001:2::/48",   // Clash / Mihomo IPv6 Fake-IP
		"fc00::/7",      // sing-box default IPv6 Fake-IP / ULA
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

func isFakeIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	for _, n := range fakeIPNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func parseHostPortInput(rawHost string, explicitPort int) (host string, port int, portExplicit bool) {
	h := strings.TrimSpace(rawHost)
	h = strings.TrimPrefix(h, "http://")
	h = strings.TrimPrefix(h, "https://")
	h = strings.TrimSuffix(h, "/")

	port = explicitPort
	portExplicit = explicitPort > 0
	if hostOnly, portStr, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 && explicitPort <= 0 {
			port = p
			portExplicit = true
		}
	}
	return h, port, portExplicit
}

func resolveTargetDNS(ctx context.Context, rawHost string, explicitPort int, preferDoH bool) DNSResult {
	host, port, portExplicit := parseHostPortInput(rawHost, explicitPort)
	res := DNSResult{
		InputHost:    host,
		ResolvedHost: host,
		ResolvedPort: port,
	}
	if res.ResolvedPort <= 0 {
		res.ResolvedPort = 25565
	}

	// If already a raw IP address
	if ip := net.ParseIP(host); ip != nil {
		res.ResolvedIP = ip.String()
		if ip.To4() != nil {
			res.DoHIPv4 = []string{ip.String()}
		} else {
			res.DoHIPv6 = []string{ip.String()}
		}
		return res
	}

	// 1. System DNS lookup (to detect Fake-IP)
	sysCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	sysIPs, _ := net.DefaultResolver.LookupHost(sysCtx, host)
	cancel()
	res.SystemIPs = sysIPs
	for _, sip := range sysIPs {
		if isFakeIP(sip) {
			res.FakeIPDetected = true
			break
		}
	}

	// 2. DoH SRV lookup for _minecraft._tcp.<host> (only if no port was explicitly given via input or host:port)
	srvTarget := host
	if !portExplicit {
		if dr, prov, err := queryDoH(ctx, "_minecraft._tcp."+host, "SRV"); err == nil && dr != nil {
			res.DoHProvider = prov
			for _, ans := range dr.Answer {
				if ans.Type == 33 {
					parts := strings.Fields(ans.Data)
					if len(parts) == 4 {
						prio, _ := strconv.Atoi(parts[0])
						weight, _ := strconv.Atoi(parts[1])
						srvPort, _ := strconv.Atoi(parts[2])
						target := strings.TrimSuffix(parts[3], ".")
						res.SRV = append(res.SRV, SRVRecord{
							Target:   target,
							Port:     srvPort,
							Priority: prio,
							Weight:   weight,
						})
					}
				}
			}
			if len(res.SRV) > 0 {
				sort.Slice(res.SRV, func(i, j int) bool {
					return res.SRV[i].Priority < res.SRV[j].Priority
				})
				srvTarget = res.SRV[0].Target
				res.ResolvedHost = srvTarget
				res.ResolvedPort = res.SRV[0].Port
			}
		}
	}

	// 3. DoH A and AAAA lookups
	var wg sync.WaitGroup
	var mu sync.Mutex
	wg.Add(2)
	go func() {
		defer wg.Done()
		if dr, prov, err := queryDoH(ctx, srvTarget, "A"); err == nil && dr != nil {
			mu.Lock()
			if res.DoHProvider == "" {
				res.DoHProvider = prov
			}
			for _, ans := range dr.Answer {
				if ans.Type == 1 && net.ParseIP(ans.Data) != nil {
					res.DoHIPv4 = append(res.DoHIPv4, ans.Data)
				}
			}
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		if dr, _, err := queryDoH(ctx, srvTarget, "AAAA"); err == nil && dr != nil {
			mu.Lock()
			for _, ans := range dr.Answer {
				if ans.Type == 28 && net.ParseIP(ans.Data) != nil {
					res.DoHIPv6 = append(res.DoHIPv6, ans.Data)
				}
			}
			mu.Unlock()
		}
	}()
	wg.Wait()

	// Pick resolved IP
	if (preferDoH || res.FakeIPDetected) && len(res.DoHIPv4) > 0 {
		res.ResolvedIP = res.DoHIPv4[0]
	} else if (preferDoH || res.FakeIPDetected) && len(res.DoHIPv6) > 0 {
		res.ResolvedIP = res.DoHIPv6[0]
	} else if len(res.SystemIPs) > 0 && !res.FakeIPDetected {
		res.ResolvedIP = res.SystemIPs[0]
	} else if len(res.DoHIPv4) > 0 {
		res.ResolvedIP = res.DoHIPv4[0]
	} else if len(res.SystemIPs) > 0 {
		res.ResolvedIP = res.SystemIPs[0]
	} else {
		res.Error = "DNS 解析失败：未找到 A/AAAA 记录"
	}
	return res
}

// --- ICMP Ping (Cross-platform, Locale-independent) ---

var (
	rePingTime    = regexp.MustCompile(`(?i)([=<])\s*([0-9.]+)\s*ms`)
	rePingTTL     = regexp.MustCompile(`(?i)ttl[=:]\s*(\d+)`)
	rePingReplyKW = regexp.MustCompile(`(?i)(?:ttl[=:]|time\s*[=<])`)
)

func singleICMPPing(ctx context.Context, target string, seq int) PingSample {
	sample := PingSample{Seq: seq}
	pCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(pCtx, "ping", "-n", "1", "-w", "1500", target)
	} else if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1500", target)
	} else {
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "2", target)
	}

	out, err := cmd.CombinedOutput()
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
			sample.OK = true
			sample.RTTMs = round2(v)
			if mt := rePingTTL.FindStringSubmatch(line); len(mt) == 2 {
				sample.TTL, _ = strconv.Atoi(mt[1])
			}
			return sample
		}
	}
	if err != nil {
		sample.Error = "超时 / 丢包"
	} else {
		sample.Error = "无响应"
	}
	return sample
}

func runICMPSeries(ctx context.Context, target string, count int) PingStats {
	if count <= 0 {
		count = 10
	}
	if count > 30 {
		count = 30
	}
	stats := PingStats{
		Target:  target,
		Sent:    count,
		Samples: make([]PingSample, 0, count),
	}
	var rtts []float64
	for i := 1; i <= count; i++ {
		if ctx.Err() != nil {
			break
		}
		s := singleICMPPing(ctx, target, i)
		stats.Samples = append(stats.Samples, s)
		if s.OK {
			stats.Received++
			rtts = append(rtts, s.RTTMs)
		}
		if i < count {
			select {
			case <-ctx.Done():
			case <-time.After(180 * time.Millisecond):
			}
		}
	}
	stats.Sent = len(stats.Samples)
	if stats.Sent > 0 {
		stats.LossPct = round2(float64(stats.Sent-stats.Received) / float64(stats.Sent) * 100)
	}
	if len(rtts) > 0 {
		stats.MinMs, stats.AvgMs, stats.MaxMs, stats.JitterMs = calcStats(rtts)
	}
	return stats
}

// --- Minecraft Java Server List Ping (SLP) ---

func writeVarInt(buf *bytes.Buffer, val int32) {
	u := uint32(val)
	for {
		if (u & 0xFFFFFF80) == 0 {
			buf.WriteByte(byte(u))
			return
		}
		buf.WriteByte(byte((u & 0x7F) | 0x80))
		u >>= 7
	}
}

func readVarInt(r io.ByteReader) (int32, error) {
	var numRead uint
	var result int32
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		result |= int32(b&0x7F) << (7 * numRead)
		numRead++
		if numRead > 5 {
			return 0, errors.New("varint too big")
		}
		if (b & 0x80) == 0 {
			break
		}
	}
	return result, nil
}

func classifyNetErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, io.EOF) {
		return "eof"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline"):
		return "timeout"
	case strings.Contains(msg, "refused"):
		return "refused"
	case strings.Contains(msg, "reset") || strings.Contains(msg, "aborted") || strings.Contains(msg, "closed"):
		return "reset"
	case strings.Contains(msg, "eof"):
		return "eof"
	default:
		return "other"
	}
}

var reMCColorCode = regexp.MustCompile(`§[0-9a-fk-orA-FK-OR]`)

func stripMCFormatting(s string) string {
	return strings.TrimSpace(reMCColorCode.ReplaceAllString(s, ""))
}

func extractMOTD(raw interface{}) string {
	switch v := raw.(type) {
	case string:
		return stripMCFormatting(v)
	case map[string]interface{}:
		var sb strings.Builder
		if t, ok := v["text"].(string); ok {
			sb.WriteString(t)
		}
		if extra, ok := v["extra"].([]interface{}); ok {
			for _, item := range extra {
				sb.WriteString(extractMOTD(item))
			}
		}
		return stripMCFormatting(sb.String())
	default:
		return ""
	}
}

func singleMCSLPPing(ctx context.Context, connectIP, handshakeHost string, port int, round int) (MCSample, *MCServerInfo) {
	sample := MCSample{Round: round}
	addr := net.JoinHostPort(connectIP, strconv.Itoa(port))

	dialer := &net.Dialer{Timeout: 3500 * time.Millisecond}
	t0 := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		sample.TCPMs = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = err.Error()
		return sample, nil
	}
	defer conn.Close()
	sample.TCPMs = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))

	// Build Handshake (0x00) + Status Request (0x00)
	var body bytes.Buffer
	writeVarInt(&body, 0)   // packet id 0
	writeVarInt(&body, 767) // protocol version (1.21+)
	writeVarInt(&body, int32(len(handshakeHost)))
	body.WriteString(handshakeHost)
	_ = binary.Write(&body, binary.BigEndian, uint16(port))
	writeVarInt(&body, 1) // next state = status

	var pkt bytes.Buffer
	writeVarInt(&pkt, int32(body.Len()))
	pkt.Write(body.Bytes())
	// Status request packet: len=1, id=0
	pkt.Write([]byte{0x01, 0x00})

	br := bufio.NewReader(conn)
	tStatus := time.Now()
	if _, err := conn.Write(pkt.Bytes()); err != nil {
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "发送握手失败: " + err.Error()
		return sample, nil
	}

	pktLen, err := readVarInt(br)
	if err != nil || pktLen <= 0 || pktLen > 2*1024*1024 {
		if err == nil {
			err = fmt.Errorf("无效数据包长度 %d", pktLen)
		}
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "读取状态包失败: " + err.Error()
		return sample, nil
	}
	pktID, err := readVarInt(br)
	if err != nil || pktID != 0 {
		if err == nil {
			err = fmt.Errorf("意外包ID %d", pktID)
		}
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "解析状态包ID失败: " + err.Error()
		return sample, nil
	}
	jsonLen, err := readVarInt(br)
	if err != nil || jsonLen < 0 || jsonLen > 1024*1024 {
		if err == nil {
			err = fmt.Errorf("无效JSON长度 %d", jsonLen)
		}
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "读取JSON长度失败: " + err.Error()
		return sample, nil
	}
	jsonBuf := make([]byte, jsonLen)
	if _, err := io.ReadFull(br, jsonBuf); err != nil {
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "读取JSON主体失败: " + err.Error()
		return sample, nil
	}
	sample.StatusMs = round2(float64(time.Since(tStatus).Microseconds()) / 1000.0)
	sample.StatusOK = true

	var info *MCServerInfo
	var parsed struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int    `json:"protocol"`
		} `json:"version"`
		Players struct {
			Online int `json:"online"`
			Max    int `json:"max"`
		} `json:"players"`
		Description interface{} `json:"description"`
		Favicon     string      `json:"favicon"`
	}
	if err := json.Unmarshal(jsonBuf, &parsed); err == nil {
		fav := ""
		if strings.HasPrefix(parsed.Favicon, "data:image/") && len(parsed.Favicon) < 64*1024 {
			fav = parsed.Favicon
		}
		info = &MCServerInfo{
			VersionName: stripMCFormatting(parsed.Version.Name),
			Protocol:    parsed.Version.Protocol,
			Online:      parsed.Players.Online,
			Max:         parsed.Players.Max,
			MOTD:        extractMOTD(parsed.Description),
			Favicon:     fav,
		}
	}

	// Send MC Ping (0x01) + 8-byte payload to measure pure E2E RTT
	var pingBuf bytes.Buffer
	pingBuf.Write([]byte{0x09, 0x01})
	_ = binary.Write(&pingBuf, binary.BigEndian, time.Now().UnixMilli())

	tPing := time.Now()
	if _, err := conn.Write(pingBuf.Bytes()); err != nil {
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "Status 成功但发送 Ping(0x01) 失败: " + err.Error()
		return sample, info
	}
	if _, err := readVarInt(br); err != nil {
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "Status 成功但读取 Pong 长度失败: " + err.Error()
		return sample, info
	}
	pongID, err := readVarInt(br)
	if err != nil || pongID != 1 {
		if err == nil {
			err = fmt.Errorf("意外 Pong 包ID %d", pongID)
		}
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "Status 成功但解析 Pong 失败: " + err.Error()
		return sample, info
	}
	pong := make([]byte, 8)
	if _, err := io.ReadFull(br, pong); err != nil {
		sample.ErrorKind = classifyNetErr(err)
		sample.Error = "Status 成功但读取 Pong 载荷失败: " + err.Error()
		return sample, info
	}
	sample.PingMs = round2(float64(time.Since(tPing).Microseconds()) / 1000.0)
	sample.PingOK = true
	sample.OK = true
	return sample, info
}

func runMCSeries(ctx context.Context, connectIP, handshakeHost string, port int, rounds int) MCStats {
	if rounds <= 0 {
		rounds = 6
	}
	if rounds > 20 {
		rounds = 20
	}
	stats := MCStats{
		Target:      fmt.Sprintf("%s:%d", connectIP, port),
		Rounds:      rounds,
		ErrorCounts: make(map[string]int),
		Samples:     make([]MCSample, 0, rounds),
	}

	var tcpVals, statusVals, pingVals []float64
	for i := 1; i <= rounds; i++ {
		if ctx.Err() != nil {
			break
		}
		s, info := singleMCSLPPing(ctx, connectIP, handshakeHost, port, i)
		stats.Samples = append(stats.Samples, s)
		if info != nil && stats.ServerInfo == nil {
			stats.ServerInfo = info
		}
		if s.TCPMs > 0 {
			tcpVals = append(tcpVals, s.TCPMs)
		}
		if s.StatusOK {
			statusVals = append(statusVals, s.StatusMs)
		}
		if s.OK {
			stats.Success++
			pingVals = append(pingVals, s.PingMs)
		} else {
			if s.StatusOK && !s.PingOK {
				stats.StatusOnly++
			}
			if s.ErrorKind != "" {
				stats.ErrorCounts[s.ErrorKind]++
			}
		}
		if i < rounds {
			select {
			case <-ctx.Done():
			case <-time.After(220 * time.Millisecond):
			}
		}
	}
	stats.Rounds = len(stats.Samples)
	if stats.Rounds > 0 {
		stats.FailPct = round2(float64(stats.Rounds-stats.Success) / float64(stats.Rounds) * 100)
	}
	if len(tcpVals) > 0 {
		_, stats.TCPAvgMs, _, _ = calcStats(tcpVals)
	}
	if len(statusVals) > 0 {
		_, stats.StatusAvgMs, _, _ = calcStats(statusVals)
	}
	if len(pingVals) > 0 {
		stats.PingMinMs, stats.PingAvgMs, stats.PingMaxMs, stats.PingJitterMs = calcStats(pingVals)
	}
	return stats
}

func probeTCPPort(ctx context.Context, ip string, port int) *PortProbeResult {
	if port <= 0 || port > 65535 {
		return nil
	}
	res := &PortProbeResult{Port: port}
	t0 := time.Now()
	d := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	res.Latency = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	conn.Close()
	res.OK = true
	return res
}

// --- Traceroute ---

var (
	reHopLine = regexp.MustCompile(`^\s*(\d+)\s+(.*)$`)
	reRTTTok  = regexp.MustCompile(`(<\d+\s*ms|\d+(?:\.\d+)?\s*ms|\*)`)
)

func runTraceroute(ctx context.Context, target string) *TraceResult {
	res := &TraceResult{Target: target}
	tCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(tCtx, "tracert", "-d", "-h", "15", "-w", "500", target)
	} else {
		cmd = exec.CommandContext(tCtx, "traceroute", "-n", "-m", "15", "-w", "1", target)
	}
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		res.Error = "路由追踪执行失败: " + err.Error()
		return res
	}

	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		m := reHopLine.FindStringSubmatch(line)
		if len(m) != 3 {
			continue
		}
		hopNum, _ := strconv.Atoi(m[1])
		rest := m[2]
		rtts := reRTTTok.FindAllString(rest, 3)
		addr := "*"
		// Find last IP-like token
		fields := strings.Fields(rest)
		for i := len(fields) - 1; i >= 0; i-- {
			tok := strings.Trim(fields[i], "[]()")
			if net.ParseIP(tok) != nil {
				addr = tok
				break
			}
		}
		res.Hops = append(res.Hops, TraceHop{
			Hop:     hopNum,
			Address: addr,
			RTTs:    rtts,
			Raw:     line,
		})
	}
	if len(res.Hops) == 1 && res.Hops[0].Address == target {
		res.SuspectedTUN = true
	}
	return res
}

// --- Auto-Diagnosis Engine ---

func buildFindings(resp *DiagnoseResponse) {
	findings := make([]Finding, 0)

	// 1. Proxy / TUN interference check
	if resp.DNS.FakeIPDetected || resp.MC.TUNFakeTCP || (resp.Trace != nil && resp.Trace.SuspectedTUN) {
		findings = append(findings, Finding{
			Level:  "info",
			Title:  "检测到本机处于代理 TUN / Fake-IP 环境",
			Detail: fmt.Sprintf("本机 DNS 返回 Fake-IP (%s) 或 TCP 握手被本地 TUN 接管。本工具已自动通过 DoH (%s) 解析真实 IP (%s) 进行测试。", strings.Join(resp.DNS.SystemIPs, ", "), resp.DNS.DoHProvider, resp.DNS.ResolvedIP),
			Advice: "TCP 延迟和路由追踪在 TUN 模式下会失真，建议关闭代理 TUN 或在家宽宿主机直接运行本工具以获取真实路由跳点。",
		})
	}

	// 2. IPv6 offload check
	if len(resp.DNS.DoHIPv6) == 0 && net.ParseIP(resp.DNS.InputHost) == nil {
		findings = append(findings, Finding{
			Level:  "info",
			Title:  "未配置 IPv6 (AAAA) 直连分流",
			Detail: "当前域名仅解析到 IPv4 中转地址，所有玩家流量均经过中转与 FRP 回源。",
			Advice: "如果家宽拥有公网 IPv6，可额外配置一条家宽 IPv6 DDNS 域名供支持 IPv6 的玩家直连，大幅减轻晚高峰中转和回源压力。",
		})
	}

	// 3. Evaluate Relay (ICMP)
	relayHealthy := resp.ICMP.LossPct <= 2 && resp.ICMP.AvgMs < 80 && resp.ICMP.JitterMs < 20
	relayBad := resp.ICMP.LossPct >= 10 || resp.ICMP.AvgMs >= 150 || resp.ICMP.JitterMs >= 40

	if resp.ICMP.Received == 0 {
		findings = append(findings, Finding{
			Level:  "warn",
			Title:  "中转机 ICMP 全部无响应（可能禁 Ping 或网络不可达）",
			Detail: fmt.Sprintf("向 %s 发送 %d 个 ICMP 包全部超时。", resp.ICMP.Target, resp.ICMP.Sent),
			Advice: "如果阿里云安全组未放行 ICMP，此项会显示超时；请结合下方 MC 端到端测试结果综合判断。",
		})
	} else if relayBad {
		findings = append(findings, Finding{
			Level:  "error",
			Title:  "本机 → 中转机公网链路异常（晚高峰拥塞或限速）",
			Detail: fmt.Sprintf("中转机 ICMP 丢包 %.1f%%，平均延迟 %.1fms，抖动 %.1fms。", resp.ICMP.LossPct, resp.ICMP.AvgMs, resp.ICMP.JitterMs),
			Advice: "问题出在「玩家 → 阿里云轻量」这一段（跨网拥塞或 200M 轻量共享峰值被限速）。建议检查轻量监控带宽水位、降低晚高峰 MC 视距，或更换同运营商/更近地域中转。",
		})
	} else if !relayHealthy {
		findings = append(findings, Finding{
			Level:  "warn",
			Title:  "本机 → 中转机链路存在轻度波动",
			Detail: fmt.Sprintf("中转机 ICMP 丢包 %.1f%%，平均 %.1fms，抖动 %.1fms。", resp.ICMP.LossPct, resp.ICMP.AvgMs, resp.ICMP.JitterMs),
			Advice: "晚高峰轻微拥塞，建议双端开启 BBR 并持续开启下方「实时监控」观察是否周期性丢包。",
		})
	} else {
		findings = append(findings, Finding{
			Level:  "ok",
			Title:  "本机 → 中转机公网链路非常健康",
			Detail: fmt.Sprintf("中转机 %s ICMP 丢包 %.1f%%，平均 %.1fms，抖动 %.1fms。", resp.ICMP.Target, resp.ICMP.LossPct, resp.ICMP.AvgMs, resp.ICMP.JitterMs),
		})
	}

	// 4. Evaluate MC End-to-End (Relay + FRP + Home Broadband + MC Server)
	if resp.MC.StatusOnly > 0 {
		findings = append(findings, Finding{
			Level:  "warn",
			Title:  fmt.Sprintf("MC Status 响应正常，但有 %d 轮在 Ping(0x01) 阶段断开", resp.MC.StatusOnly),
			Detail: "服务端返回了 MOTD/版本信息，但紧接着发送 Ping 测速包时连接被关闭或超时。常见于部分反代/防火墙在 Status 后主动断连，或回源链路存在瞬时断流。",
			Advice: "如未配置主动断连的反代，请重点检查 FRP 日志是否出现短暂连接重置。",
		})
	}
	if resp.MC.Success == 0 {
		resp.OverallStatus = "down"
		errSummary := formatErrorCounts(resp.MC.ErrorCounts)
		if relayHealthy {
			findings = append(findings, Finding{
				Level:  "error",
				Title:  "中转机健康，但 MC 端到端全部失败（高度疑似 FRP 回源断连或端口不匹配）",
				Detail: fmt.Sprintf("目标 %s %d 轮 MC 握手全部失败（%s）。由于中转机 ICMP 极稳，说明故障在阿里云之后。", resp.MC.Target, resp.MC.Rounds, errSummary),
				Advice: "1) 确认 MC 端口是否确实为当前测试端口；2) 登录家宽/阿里云检查 frpc 与 frps 日志是否断连或报 timeout；3) 若出现 EOF+超时混杂，大概率是晚高峰家宽回源 QoS 卡死，建议关闭 tcpMux 并改为 443 + TLS / wss。",
			})
		} else {
			findings = append(findings, Finding{
				Level:  "error",
				Title:  "MC 服务端端到端无法连通",
				Detail: fmt.Sprintf("目标 %s %d 轮 MC 握手全部失败（%s）。", resp.MC.Target, resp.MC.Rounds, errSummary),
				Advice: "请先确认目标端口、防火墙放行规则以及 MC/FRP 服务运行状态。",
			})
		}
		resp.Findings = findings
		return
	}

	// Compute backhaul delta if both ICMP and MC succeeded (measured concurrently)
	if resp.ICMP.Received > 0 && resp.MC.Success > 0 {
		delta := round2(resp.MC.PingAvgMs - resp.ICMP.AvgMs)
		resp.BackhaulDeltaMs = &delta
		if resp.DNS.FakeIPDetected || resp.MC.TUNFakeTCP {
			resp.BackhaulNote = "估算值（本机开启了代理 TUN，ICMP 与 TCP 可能走不同路径/队列，仅供参考）"
		} else {
			resp.BackhaulNote = "估算值（同期并发采样；注意运营商对 ICMP 与 TCP 可能应用不同 QoS 策略）"
		}

		if resp.MC.FailPct > 0 {
			resp.OverallStatus = "degraded"
			findings = append(findings, Finding{
				Level:  "error",
				Title:  "MC 端到端存在间歇性失败 / 断流（典型 FRP 回源 QoS 症状）",
				Detail: fmt.Sprintf("MC 协议握手失败率 %.1f%%（%s），成功轮次平均端到端延迟 %.1fms（回源增量约 +%.1fms）。", resp.MC.FailPct, formatErrorCounts(resp.MC.ErrorCounts), resp.MC.PingAvgMs, delta),
				Advice: "强烈建议：在 frps/frpc 两端关闭 transport.tcpMux = false（消除单流队头阻塞），监听端口改为 443 并开启标准 TLS（disableCustomTLSFirstByte = true），若仍丢包则切 wss 协议。",
			})
		} else if delta > 80 || resp.MC.PingJitterMs > 30 {
			resp.OverallStatus = "degraded"
			findings = append(findings, Finding{
				Level:  "warn",
				Title:  "FRP 回源段延迟偏高或抖动明显",
				Detail: fmt.Sprintf("中转机延迟 %.1fms，但 MC 端到端平均 %.1fms（回源段增加约 +%.1fms），MC 抖动 %.1fms。", resp.ICMP.AvgMs, resp.MC.PingAvgMs, delta, resp.MC.PingJitterMs),
				Advice: "卡顿主要发生在「阿里云 → FRP → 家宽」回源段：检查家宽上行是否跑满（建议路由器/宿主机配置 SQM 限速至晚高峰可用上行的 85%）、关闭 FRP 压缩 (useCompression=false) 与 tcpMux，并确认双端已开启 BBR。",
			})
		} else if relayBad {
			resp.OverallStatus = "degraded"
		} else {
			resp.OverallStatus = "healthy"
			findings = append(findings, Finding{
				Level:  "ok",
				Title:  "MC 端到端与 FRP 回源链路状态良好",
				Detail: fmt.Sprintf("MC 端到端平均 %.1fms（回源段仅增加约 +%.1fms），抖动 %.1fms，成功率 100%%。", resp.MC.PingAvgMs, math.Max(0, delta), resp.MC.PingJitterMs),
			})
		}
	} else {
		if resp.MC.FailPct == 0 && resp.MC.PingAvgMs < 120 {
			resp.OverallStatus = "healthy"
		} else {
			resp.OverallStatus = "degraded"
		}
	}

	resp.Findings = findings
}

func formatErrorCounts(m map[string]int) string {
	if len(m) == 0 {
		return "未知错误"
	}
	parts := make([]string, 0, len(m))
	labels := map[string]string{
		"timeout": "超时",
		"eof":     "EOF断开",
		"refused": "端口拒绝",
		"reset":   "连接重置",
		"other":   "其他错误",
	}
	for k, v := range m {
		lbl := labels[k]
		if lbl == "" {
			lbl = k
		}
		parts = append(parts, fmt.Sprintf("%s×%d", lbl, v))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func calcStats(vals []float64) (minV, avgV, maxV, jitterV float64) {
	if len(vals) == 0 {
		return
	}
	minV, maxV = vals[0], vals[0]
	var sum float64
	for i, v := range vals {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
		sum += v
		if i > 0 {
			jitterV += math.Abs(v - vals[i-1])
		}
	}
	avgV = round2(sum / float64(len(vals)))
	if len(vals) > 1 {
		jitterV = round2(jitterV / float64(len(vals)-1))
	}
	minV = round2(minV)
	maxV = round2(maxV)
	return
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func RunFullDiagnose(ctx context.Context, req DiagnoseRequest) DiagnoseResponse {
	start := time.Now()
	if req.PingCount <= 0 {
		req.PingCount = 10
	}
	if req.MCRounds <= 0 {
		req.MCRounds = 6
	}

	resp := DiagnoseResponse{
		Timestamp: time.Now().Format("2006-01-02 15:04:05"),
	}
	if strings.TrimSpace(req.DNSServer) != "" && req.DNSServer != "auto" {
		resp.DNS = resolveTargetWithCustomDNS(ctx, req.Host, req.Port, req.DNSServer)
	} else {
		resp.DNS = resolveTargetDNS(ctx, req.Host, req.Port, req.PreferDoH)
	}
	if resp.DNS.ResolvedIP == "" {
		resp.OverallStatus = "down"
		resp.Findings = []Finding{{
			Level:  "error",
			Title:  "域名解析失败",
			Detail: resp.DNS.Error,
			Advice: "请检查域名拼写或本地网络连接。",
		}}
		resp.DurationMs = time.Since(start).Milliseconds()
		return resp
	}

	realIP := resp.DNS.ResolvedIP
	port := resp.DNS.ResolvedPort
	handshakeHost := resp.DNS.InputHost

	var wg sync.WaitGroup
	var icmpStats PingStats
	var mcStats MCStats
	var frpRes *PortProbeResult
	var traceRes *TraceResult

	// Run ICMP, MC SLP, FRP port probe, and Traceroute concurrently in the same time window
	wg.Add(2)
	go func() {
		defer wg.Done()
		icmpStats = runICMPSeries(ctx, realIP, req.PingCount)
	}()
	go func() {
		defer wg.Done()
		mcStats = runMCSeries(ctx, realIP, handshakeHost, port, req.MCRounds)
	}()

	if req.FRPPort > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			frpRes = probeTCPPort(ctx, realIP, req.FRPPort)
		}()
	}

	if req.RunTraceroute {
		wg.Add(1)
		go func() {
			defer wg.Done()
			traceRes = runTraceroute(ctx, realIP)
		}()
	}

	wg.Wait()
	if mcStats.TCPAvgMs > 0 && icmpStats.Received > 0 && icmpStats.AvgMs > 8 && mcStats.TCPAvgMs < 2.5 {
		mcStats.TUNFakeTCP = true
	}
	resp.ICMP = icmpStats
	resp.MC = mcStats
	resp.FRPPort = frpRes
	resp.Trace = traceRes

	buildFindings(&resp)
	resp.HealthScore = computeHealthScore(&resp)
	resp.DurationMs = time.Since(start).Milliseconds()
	return resp
}

func computeHealthScore(r *DiagnoseResponse) int {
	if r.DNS.ResolvedIP == "" {
		return 0
	}
	score := 100.0
	if r.ICMP.Received > 0 {
		score -= r.ICMP.LossPct * 2.2
		if r.ICMP.AvgMs > 40 {
			score -= math.Min(25, (r.ICMP.AvgMs-40)*0.18)
		}
		if r.ICMP.JitterMs > 8 {
			score -= math.Min(15, (r.ICMP.JitterMs-8)*0.5)
		}
	} else {
		score -= 10 // may just block ICMP
	}

	if r.MC.Rounds > 0 {
		score -= r.MC.FailPct * 0.65
		if r.MC.Success > 0 {
			if r.MC.PingAvgMs > 60 {
				score -= math.Min(20, (r.MC.PingAvgMs-60)*0.12)
			}
			if r.MC.PingJitterMs > 12 {
				score -= math.Min(15, (r.MC.PingJitterMs-12)*0.45)
			}
		}
	}
	if r.BackhaulDeltaMs != nil && *r.BackhaulDeltaMs > 40 {
		score -= math.Min(20, (*r.BackhaulDeltaMs-40)*0.2)
	}
	if r.MC.Success == 0 && score > 28 {
		score = 28
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return int(math.Round(score))
}

func RunSingleProbe(ctx context.Context, req ProbeRequest) ProbeResponse {
	host, port, _ := parseHostPortInput(req.Host, req.Port)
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

	res := ProbeResponse{
		Timestamp: time.Now().Format("15:04:05"),
		RealIP:    ip,
		Port:      port,
	}
	if ip == "" {
		res.ICMP = PingSample{OK: false, Error: "DNS解析失败"}
		res.MC = MCSample{OK: false, ErrorKind: "other", Error: "DNS解析失败"}
		return res
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res.ICMP = singleICMPPing(ctx, ip, 1)
	}()
	go func() {
		defer wg.Done()
		s, _ := singleMCSLPPing(ctx, ip, host, port, 1)
		res.MC = s
	}()
	if req.FRPPort > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res.FRPPort = probeTCPPort(ctx, ip, req.FRPPort)
		}()
	}
	wg.Wait()
	return res
}
