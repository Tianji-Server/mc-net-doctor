package doctor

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

var geoHTTPClient = &http.Client{
	Timeout: 4 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	},
}

var geoHTTPClientV4 = &http.Client{
	Timeout: 4 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, "tcp4", addr)
		},
	},
}

// --- Client & Target Geo/ISP Network Profile ---

type IPGeoInfo struct {
	IP        string `json:"ip"`
	Country   string `json:"country"`
	Region    string `json:"region"`
	City      string `json:"city"`
	ISP       string `json:"isp"`
	ISPFamily string `json:"ispFamily,omitempty"`
	AS        string `json:"as"`
	Source    string `json:"source,omitempty"`
	Error     string `json:"error,omitempty"`
}

type NetInfoResponse struct {
	Client               IPGeoInfo  `json:"client"`
	ClientIPv4           string     `json:"clientIPv4,omitempty"`
	ClientIPv6Addr       string     `json:"clientIPv6Addr,omitempty"`
	Target               *IPGeoInfo `json:"target,omitempty"`
	ClientIPv6           bool       `json:"clientIPv6"`
	ClientSuspectedProxy bool       `json:"clientSuspectedProxy"`
	CrossRegion          bool       `json:"crossRegion"`
	CrossISP             bool       `json:"crossISP"`
	CrossISPHint         string     `json:"crossISPHint,omitempty"`
}

func normalizeISPFamily(isp, as string) string {
	s := strings.ToLower(isp + " " + as)
	switch {
	case strings.Contains(s, "telecom") || strings.Contains(s, "chinanet") || strings.Contains(s, "电信") || strings.Contains(s, "as4134") || strings.Contains(s, "as4809"):
		return "中国电信"
	case strings.Contains(s, "unicom") || strings.Contains(s, "china169") || strings.Contains(s, "联通") || strings.Contains(s, "as4837") || strings.Contains(s, "as9929"):
		return "中国联通"
	case strings.Contains(s, "mobile") || strings.Contains(s, "cmnet") || strings.Contains(s, "移动") || strings.Contains(s, "as9808") || strings.Contains(s, "as56040"):
		return "中国移动"
	case strings.Contains(s, "cernet") || strings.Contains(s, "教育网"):
		return "教育网"
	case strings.Contains(s, "broadcast") || strings.Contains(s, "广电"):
		return "中国广电"
	case strings.Contains(s, "alibaba") || strings.Contains(s, "aliyun") || strings.Contains(s, "阿里") || strings.Contains(s, "as37963") || strings.Contains(s, "as45102"):
		return "阿里云 BGP"
	case strings.Contains(s, "tencent") || strings.Contains(s, "腾讯") || strings.Contains(s, "as45090"):
		return "腾讯云 BGP"
	case strings.Contains(s, "huawei") || strings.Contains(s, "华为"):
		return "华为云"
	default:
		if isp != "" {
			return isp
		}
		return "未知运营商"
	}
}

func isChinaCountry(c string) bool {
	lc := strings.ToLower(strings.TrimSpace(c))
	return lc == "china" || lc == "cn" || strings.Contains(c, "中国")
}

func normalizeRegionName(r string) string {
	s := strings.TrimSpace(r)
	for _, suf := range []string{"特别行政区", "维吾尔自治区", "壮族自治区", "回族自治区", "自治区", "省", "市"} {
		s = strings.TrimSuffix(s, suf)
	}
	return strings.TrimSpace(s)
}

func fetchClientDomesticIPIP(ctx context.Context) (IPGeoInfo, error) {
	u := "https://myip.ipip.net/json"
	clients := []*http.Client{geoHTTPClientV4, geoHTTPClient}
	var lastErr error
	for _, cli := range clients {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := cli.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			lastErr = fmt.Errorf("ipip status %d", resp.StatusCode)
			continue
		}
		var raw struct {
			Ret  string `json:"ret"`
			Data struct {
				IP       string   `json:"ip"`
				Location []string `json:"location"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &raw); err != nil || raw.Ret != "ok" || raw.Data.IP == "" {
			lastErr = fmt.Errorf("ipip invalid response")
			continue
		}
		var country, region, city, isp string
		loc := raw.Data.Location
		if len(loc) > 0 {
			country = strings.TrimSpace(loc[0])
		}
		if len(loc) > 1 {
			region = strings.TrimSpace(loc[1])
		}
		if len(loc) > 2 {
			city = strings.TrimSpace(loc[2])
		}
		for i := len(loc) - 1; i >= 3; i-- {
			if v := strings.TrimSpace(loc[i]); v != "" {
				isp = v
				break
			}
		}
		return IPGeoInfo{
			IP:        raw.Data.IP,
			Country:   country,
			Region:    region,
			City:      city,
			ISP:       isp,
			ISPFamily: normalizeISPFamily(isp, ""),
			Source:    "IPIP.net (国内直连)",
		}, nil
	}
	return IPGeoInfo{}, lastErr
}

func fetchClientPConlineIP(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://whois.pconline.com.cn/ipJson.jsp?json=true", nil)
	if err != nil {
		return "", err
	}
	resp, err := geoHTTPClientV4.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	// Extract ASCII IP field without requiring GBK decoding for non-UTF8 Chinese fields
	text := string(body)
	idx := strings.Index(text, `"ip":"`)
	if idx < 0 {
		return "", fmt.Errorf("pconline ip not found")
	}
	rest := text[idx+6:]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		return "", fmt.Errorf("pconline ip malformed")
	}
	ip := strings.TrimSpace(rest[:end])
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("pconline invalid ip %q", ip)
	}
	return ip, nil
}

func fetchIPGeoFromIPSB(ctx context.Context, ip string) (IPGeoInfo, error) {
	u := "https://api.ip.sb/geoip"
	if ip != "" {
		u += "/" + ip
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return IPGeoInfo{}, err
	}
	req.Header.Set("User-Agent", "mc-net-doctor/2.2")
	resp, err := geoHTTPClient.Do(req)
	if err != nil {
		return IPGeoInfo{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil || resp.StatusCode != 200 {
		return IPGeoInfo{}, fmt.Errorf("ip.sb status %d", resp.StatusCode)
	}
	var raw struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
		Region  string `json:"region"`
		City    string `json:"city"`
		ISP     string `json:"isp"`
		Org     string `json:"organization"`
		ASN     int    `json:"asn"`
		ASNOrg  string `json:"asn_organization"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || raw.IP == "" {
		return IPGeoInfo{}, fmt.Errorf("ip.sb invalid json")
	}
	isp := raw.ISP
	if isp == "" {
		isp = raw.Org
	}
	asStr := ""
	if raw.ASN > 0 {
		asStr = fmt.Sprintf("AS%d %s", raw.ASN, raw.ASNOrg)
	}
	return IPGeoInfo{
		IP:        raw.IP,
		Country:   raw.Country,
		Region:    raw.Region,
		City:      raw.City,
		ISP:       isp,
		ISPFamily: normalizeISPFamily(isp, asStr),
		AS:        asStr,
		Source:    "IP.SB (HTTPS)",
	}, nil
}

func fetchIPGeoFromIPWho(ctx context.Context, ip string) (IPGeoInfo, error) {
	u := "https://ipwho.is/"
	if ip != "" {
		u += ip
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return IPGeoInfo{}, err
	}
	resp, err := geoHTTPClient.Do(req)
	if err != nil {
		return IPGeoInfo{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return IPGeoInfo{}, err
	}
	var raw struct {
		Success    bool   `json:"success"`
		Message    string `json:"message"`
		IP         string `json:"ip"`
		Country    string `json:"country"`
		Region     string `json:"region"`
		City       string `json:"city"`
		Connection struct {
			ASN int    `json:"asn"`
			ISP string `json:"isp"`
			Org string `json:"org"`
		} `json:"connection"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || !raw.Success {
		return IPGeoInfo{}, fmt.Errorf("ipwho.is failed: %s", raw.Message)
	}
	isp := raw.Connection.ISP
	if isp == "" {
		isp = raw.Connection.Org
	}
	asStr := ""
	if raw.Connection.ASN > 0 {
		asStr = fmt.Sprintf("AS%d %s", raw.Connection.ASN, raw.Connection.Org)
	}
	return IPGeoInfo{
		IP:        raw.IP,
		Country:   raw.Country,
		Region:    raw.Region,
		City:      raw.City,
		ISP:       isp,
		ISPFamily: normalizeISPFamily(isp, asStr),
		AS:        asStr,
		Source:    "ipwho.is (HTTPS)",
	}, nil
}

func fetchIPGeoFromIPAPI(ctx context.Context, ip string) (IPGeoInfo, error) {
	endpoint := "http://ip-api.com/json/?lang=zh-CN&fields=status,message,country,regionName,city,isp,as,query"
	if ip != "" {
		endpoint = fmt.Sprintf("http://ip-api.com/json/%s?lang=zh-CN&fields=status,message,country,regionName,city,isp,as,query", ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return IPGeoInfo{}, err
	}
	resp, err := geoHTTPClient.Do(req)
	if err != nil {
		return IPGeoInfo{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return IPGeoInfo{}, err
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
	if err := json.Unmarshal(body, &raw); err != nil || raw.Status != "success" {
		return IPGeoInfo{}, fmt.Errorf("ip-api failed: %s", raw.Message)
	}
	return IPGeoInfo{
		IP:        raw.Query,
		Country:   raw.Country,
		Region:    raw.RegionName,
		City:      raw.City,
		ISP:       raw.ISP,
		ISPFamily: normalizeISPFamily(raw.ISP, raw.AS),
		AS:        raw.AS,
		Source:    "ip-api.com",
	}, nil
}

func fetchIPGeo(ctx context.Context, ip string) IPGeoInfo {
	// Target / generic geo lookup: ip-api (localized Chinese) -> IP.SB (HTTPS) -> ipwho.is (HTTPS)
	if info, err := fetchIPGeoFromIPAPI(ctx, ip); err == nil {
		return info
	}
	if info, err := fetchIPGeoFromIPSB(ctx, ip); err == nil {
		return info
	}
	if info, err := fetchIPGeoFromIPWho(ctx, ip); err == nil {
		return info
	}
	return IPGeoInfo{IP: ip, Error: "归属地查询超时或受限"}
}

func fetchClientExitGeo(ctx context.Context) IPGeoInfo {
	// 1) Domestic direct first (bypasses Clash/Mihomo foreign proxy rules to reveal real home broadband)
	if info, err := fetchClientDomesticIPIP(ctx); err == nil {
		return info
	}
	// 2) PConline domestic IPv4 + UTF-8 geo lookup
	if domIP, err := fetchClientPConlineIP(ctx); err == nil {
		geo := fetchIPGeo(ctx, domIP)
		if geo.IP != "" {
			geo.Source = "PConline 国内直连 + " + geo.Source
			return geo
		}
		return IPGeoInfo{IP: domIP, Source: "PConline (国内直连)"}
	}
	// 3) Generic fallback (ip-api -> IP.SB -> ipwho.is)
	return fetchIPGeo(ctx, "")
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

func fetchPlainIP(ctx context.Context, cli *http.Client, endpoint string, wantV6 bool) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "mc-net-doctor/2.2")
	resp, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	ipStr := strings.TrimSpace(string(body))
	parsed := net.ParseIP(ipStr)
	if parsed == nil {
		return "", fmt.Errorf("invalid ip %q", ipStr)
	}
	isV4 := parsed.To4() != nil
	if wantV6 && isV4 {
		return "", fmt.Errorf("expected ipv6, got ipv4")
	}
	if !wantV6 && !isV4 {
		return "", fmt.Errorf("expected ipv4, got ipv6")
	}
	return parsed.String(), nil
}

var geoHTTPClientV6 = &http.Client{
	Timeout: 3500 * time.Millisecond,
	Transport: &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 2500 * time.Millisecond}
			return d.DialContext(ctx, "tcp6", addr)
		},
	},
}

func fetchClientIPv4Only(ctx context.Context) string {
	// 1. PConline is IPv4-only and routes domestic DIRECT even behind proxy rules
	if ip, err := fetchClientPConlineIP(ctx); err == nil {
		if p := net.ParseIP(ip); p != nil && p.To4() != nil {
			return p.String()
		}
	}
	// 2. Domestic IPv4-only + HTTPS fallbacks
	for _, ep := range []string{"https://4.ipw.cn", "https://api-ipv4.ip.sb/ip", "https://api.ipify.org"} {
		if ip, err := fetchPlainIP(ctx, geoHTTPClientV4, ep, false); err == nil {
			return ip
		}
	}
	return ""
}

func fetchClientIPv6Only(ctx context.Context) string {
	for _, ep := range []string{"https://6.ipw.cn", "https://api-ipv6.ip.sb/ip", "https://api6.ipify.org"} {
		if ip, err := fetchPlainIP(ctx, geoHTTPClientV6, ep, true); err == nil {
			return ip
		}
	}
	return ""
}

func RunNetInfo(ctx context.Context, targetIP string) NetInfoResponse {
	res := NetInfoResponse{}
	var ipipInfo IPGeoInfo
	var ipipErr error
	var v4Addr, v6Addr string
	var tcpV6OK bool

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		ipipInfo, ipipErr = fetchClientDomesticIPIP(ctx)
	}()
	go func() {
		defer wg.Done()
		v4Addr = fetchClientIPv4Only(ctx)
	}()
	go func() {
		defer wg.Done()
		v6Addr = fetchClientIPv6Only(ctx)
	}()
	go func() {
		defer wg.Done()
		tcpV6OK = checkClientIPv6(ctx)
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

	// Merge IPv4 / IPv6 addresses from IPIP + dedicated V4/V6 probes
	if ipipErr == nil && ipipInfo.IP != "" {
		if p := net.ParseIP(ipipInfo.IP); p != nil {
			if p.To4() != nil && v4Addr == "" {
				v4Addr = p.String()
			} else if p.To4() == nil && v6Addr == "" {
				v6Addr = p.String()
			}
		}
		res.Client = ipipInfo
	} else if v4Addr != "" {
		geo := fetchIPGeo(ctx, v4Addr)
		if geo.IP != "" {
			geo.Source = "国内直连 IPv4 + " + geo.Source
			res.Client = geo
		} else {
			res.Client = IPGeoInfo{IP: v4Addr, Source: "国内直连 IPv4"}
		}
	} else {
		res.Client = fetchIPGeo(ctx, "")
		if p := net.ParseIP(res.Client.IP); p != nil {
			if p.To4() != nil && v4Addr == "" {
				v4Addr = p.String()
			} else if p.To4() == nil && v6Addr == "" {
				v6Addr = p.String()
			}
		}
	}

	res.ClientIPv4 = v4Addr
	res.ClientIPv6Addr = v6Addr
	res.ClientIPv6 = tcpV6OK || v6Addr != ""
	if res.Client.IP == "" {
		if v4Addr != "" {
			res.Client.IP = v4Addr
		} else if v6Addr != "" {
			res.Client.IP = v6Addr
		}
	}

	// Only mark proxy exit if the resolved client exit itself is outside China while target is in China
	if res.Target != nil && res.Client.Country != "" && res.Target.Country != "" {
		if !isChinaCountry(res.Client.Country) && isChinaCountry(res.Target.Country) {
			res.ClientSuspectedProxy = true
		}
	}

	if res.ClientSuspectedProxy {
		res.CrossISPHint = fmt.Sprintf("检测到出口查询疑似经过系统代理/海外节点（%s %s），非本机真实宽带出口，跨网判断仅供参考。",
			res.Client.Country, res.Client.ISP)
		return res
	}

	if res.Target != nil && res.Client.Region != "" && res.Target.Region != "" {
		cReg := normalizeRegionName(res.Client.Region)
		tReg := normalizeRegionName(res.Target.Region)
		sameRegion := cReg != "" && cReg == tReg
		sameISP := res.Client.ISPFamily != "" && res.Client.ISPFamily == res.Target.ISPFamily
		res.CrossRegion = !sameRegion
		res.CrossISP = !sameISP

		switch {
		case !sameRegion && !sameISP:
			res.CrossISPHint = fmt.Sprintf("跨省且跨网（%s %s → %s %s），晚高峰省际与跨网结算口较易出现 QoS 波动。",
				cReg, res.Client.ISPFamily, tReg, res.Target.ISPFamily)
		case sameRegion && !sameISP:
			res.CrossISPHint = fmt.Sprintf("同省但跨网（%s %s → %s），如中转非优质多线 BGP，晚高峰仍可能出现跨网拥塞。",
				cReg, res.Client.ISPFamily, res.Target.ISPFamily)
		case !sameRegion && sameISP:
			res.CrossISPHint = fmt.Sprintf("同网但跨省（%s → %s，%s），注意省际骨干网晚高峰波动。",
				cReg, tReg, res.Client.ISPFamily)
		default:
			res.CrossISPHint = fmt.Sprintf("同省同网（%s · %s），地域与运营商匹配度良好。", cReg, res.Client.ISPFamily)
		}
	}
	return res
}

// --- QoS Special Diagnostics: PMTU + Concurrency Stability + Port Matrix ---

type QoSTestRequest struct {
	Host      string `json:"host"`
	RealIP    string `json:"realIP"`
	Port      int    `json:"port"`
	FRPPort   int    `json:"frpPort"`
	PreferDoH bool   `json:"preferDoH"`
	DNSServer string `json:"dnsServer"`
}

type MTUSample struct {
	MTU      int     `json:"mtu"`
	Payload  int     `json:"payload"`
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	OK       bool    `json:"ok"`
	Status   string  `json:"status"` // ok, frag_needed, timeout
	RTTMs    float64 `json:"rttMs"`
}

type MTUResult struct {
	MaxMTU      int         `json:"maxMTU"`
	ICMPBlocked bool        `json:"icmpBlocked"`
	Advice      string      `json:"advice"`
	Samples     []MTUSample `json:"samples"`
}

type FlowModeStats struct {
	Attempts int     `json:"attempts"`
	Success  int     `json:"success"`
	AvgMs    float64 `json:"avgMs"`
	MaxMs    float64 `json:"maxMs"`
	JitterMs float64 `json:"jitterMs"`
}

type ConcurrencyResult struct {
	Mode        string        `json:"mode"` // "mc-slp" or "tcp"
	TUNFakeTCP  bool          `json:"tunFakeTCP"`
	Serial      FlowModeStats `json:"serial"`
	Parallel    FlowModeStats `json:"parallel"`
	Conclusion  string        `json:"conclusion"`
	Limitation  string        `json:"limitation"`
}

type PortMatrixItem struct {
	Port      int     `json:"port"`
	Label     string  `json:"label"`
	OK        bool    `json:"ok"`
	LatencyMs float64 `json:"latencyMs"`
	Note      string  `json:"note,omitempty"`
}

type QoSTestResponse struct {
	Timestamp       string            `json:"timestamp"`
	RealIP          string            `json:"realIP"`
	Port            int               `json:"port"`
	MTU             MTUResult         `json:"mtu"`
	Concurrency     ConcurrencyResult `json:"concurrency"`
	Ports           []PortMatrixItem  `json:"ports"`
	Port443Reachable bool             `json:"port443Reachable"`
	Port443Note     string            `json:"port443Note"`
	Error           string            `json:"error,omitempty"`
}

var gbkFragBytes = []byte{0xb2, 0xf0, 0xb7, 0xd6} // "拆分" in GBK

func isFragNeededOutput(out []byte) bool {
	if bytes.Contains(out, gbkFragBytes) {
		return true
	}
	low := strings.ToLower(string(out))
	return strings.Contains(low, "fragment") ||
		strings.Contains(low, "df set") ||
		strings.Contains(low, "message too long") ||
		strings.Contains(low, "frag needed") ||
		strings.Contains(low, "10040") ||
		strings.Contains(low, "拆分")
}

func testSingleMTUWithRetry(ctx context.Context, target string, mtu int) MTUSample {
	payload := mtu - 28
	s := MTUSample{MTU: mtu, Payload: payload, Status: "timeout"}

	// Up to 3 attempts; stop immediately on first reply or explicit DF fragmentation rejection
	for attempt := 1; attempt <= 3; attempt++ {
		if ctx.Err() != nil {
			break
		}
		s.Sent++
		pCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(pCtx, "ping", "-n", "1", "-w", "1200", "-f", "-l", strconv.Itoa(payload), target)
		} else if runtime.GOOS == "darwin" {
			cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1200", "-D", "-s", strconv.Itoa(payload), target)
		} else {
			cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1", "-M", "do", "-s", strconv.Itoa(payload), target)
		}
		out, _ := cmd.CombinedOutput()
		cancel()

		if isFragNeededOutput(out) {
			s.Status = "frag_needed"
			return s
		}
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
				s.Received++
				s.Status = "ok"
				s.RTTMs = round2(v)
				return s
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
	return s
}

func runMTUTest(ctx context.Context, ip string, baseICMP PingSample) MTUResult {
	if parsed := net.ParseIP(ip); parsed == nil || parsed.To4() == nil {
		return MTUResult{Advice: "当前目标为 IPv6 地址，已跳过 IPv4 PMTU 分片测试。"}
	}
	// Check baseline small ICMP (retry once if first missed)
	if !baseICMP.OK {
		retry := singleICMPPing(ctx, ip, 2)
		if !retry.OK {
			return MTUResult{
				ICMPBlocked: true,
				Advice:      "基础小包 ICMP 均无响应（目标可能禁 Ping 或网络不可达），无法区分分片与丢包，已跳过 PMTU 结论。",
			}
		}
	}

	candidates := []int{1500, 1480, 1452, 1400, 1280}
	res := MTUResult{Samples: make([]MTUSample, len(candidates))}
	var wg sync.WaitGroup
	for i, mtu := range candidates {
		wg.Add(1)
		go func(idx, m int) {
			defer wg.Done()
			res.Samples[idx] = testSingleMTUWithRetry(ctx, ip, m)
		}(i, mtu)
	}
	wg.Wait()

	hasFrag := false
	hasTimeoutAboveMax := false
	for _, s := range res.Samples {
		if s.OK && s.MTU > res.MaxMTU {
			res.MaxMTU = s.MTU
		}
		if s.Status == "frag_needed" {
			hasFrag = true
		}
	}
	for _, s := range res.Samples {
		if s.MTU > res.MaxMTU && s.Status == "timeout" {
			hasTimeoutAboveMax = true
		}
	}

	switch {
	case res.MaxMTU >= 1480:
		res.Advice = fmt.Sprintf("经 3 次重试探测，路径最大不分片 MTU 为 %d（正常）。纯 TCP/FRP 无需下调；如叠加 WireGuard/GRE 等隧道，建议隧道 MTU 设 1380~1420。", res.MaxMTU)
	case res.MaxMTU >= 1400 && hasFrag:
		res.Advice = fmt.Sprintf("检测到明确的分片拒绝（DF），路径最大不分片 MTU 为 %d（常见于 PPPoE/隧道链路），建议将隧道 MTU 调至 %d 以下。", res.MaxMTU, res.MaxMTU-60)
	case res.MaxMTU > 0 && hasTimeoutAboveMax:
		res.Advice = fmt.Sprintf("最大通过 MTU 为 %d，但更高档位表现为超时（未收到明确 DF 分片拒绝，可能是中间节点丢弃大包 ICMP 或晚高峰偶发丢包），建议稍后复测确认。", res.MaxMTU)
	case res.MaxMTU > 0:
		res.Advice = fmt.Sprintf("路径最大不分片 MTU 受限（仅 %d 通行），请将路由器或隧道 MTU 降至 1280 避免分片重传。", res.MaxMTU)
	default:
		res.Advice = "基础小包 ICMP 可通但所有大包档位均超时，中间防火墙可能拦截大包 ICMP，无法确认真实 PMTU。"
	}
	return res
}

func runConcurrencyQoSTest(ctx context.Context, ip, host string, port int, baseICMP PingSample) ConcurrencyResult {
	res := ConcurrencyResult{
		Mode:       "mc-slp",
		Limitation: "说明：本项为短包握手并发稳定性探测，仅反映连接建立与长尾抖动；若要实测晚高峰大流量限速或单流 QoS，请在家宽与中转间使用下方 iperf3 命令压测。",
	}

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

	const rounds = 8
	// 1. Serial 8 attempts
	var sVals []float64
	res.Serial.Attempts = rounds
	for i := 1; i <= rounds; i++ {
		if ctx.Err() != nil {
			break
		}
		ok, ms := probeOnce(i)
		if ok {
			res.Serial.Success++
			sVals = append(sVals, ms)
		}
	}
	if len(sVals) > 0 {
		_, res.Serial.AvgMs, res.Serial.MaxMs, res.Serial.JitterMs = calcStats(sVals)
	}

	// 2. Two waves of 4 concurrent connections (8 total)
	var pVals []float64
	var mu sync.Mutex
	res.Parallel.Attempts = rounds
	for wave := 0; wave < 2; wave++ {
		var wg sync.WaitGroup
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
			}(wave*4 + i)
		}
		wg.Wait()
	}
	if len(pVals) > 0 {
		_, res.Parallel.AvgMs, res.Parallel.MaxMs, res.Parallel.JitterMs = calcStats(pVals)
	}

	// Detect TUN fake TCP handshake when in TCP fallback mode
	if !useMC && baseICMP.OK && baseICMP.RTTMs > 8 && res.Serial.AvgMs > 0 && res.Serial.AvgMs < 2.5 {
		res.TUNFakeTCP = true
	}

	if !useMC {
		if res.TUNFakeTCP {
			res.Conclusion = "MC 协议握手未通，退化为纯 TCP 握手测试；但本机开启了代理 TUN 导致 TCP 出现假握手（<2.5ms），本组并发数据失真，请关闭 TUN 后复测（且不代表 FRP 回源状态）。"
		} else if res.Serial.Success == 0 && res.Parallel.Success == 0 {
			res.Conclusion = "MC 协议与中转端口 TCP 握手均失败，目标端口不可达或未放行。"
		} else {
			res.Conclusion = fmt.Sprintf("MC 协议未通，本次仅退化为对中转机端口的纯 TCP 建连测试（不经过 FRP 回源）：串行 %d/%d（均值 %.1fms），并发 %d/%d（均值 %.1fms）。不能据此判断 FRP 连接池或回源状态。",
				res.Serial.Success, res.Serial.Attempts, res.Serial.AvgMs, res.Parallel.Success, res.Parallel.Attempts, res.Parallel.AvgMs)
		}
		return res
	}

	switch {
	case res.Parallel.Success < res.Serial.Success:
		res.Conclusion = fmt.Sprintf("MC 端到端在 4 并发下出现失败（并发 %d/%d vs 串行 %d/%d），说明多连接同时经过中转/FRP 时存在连接丢弃或建连排队，建议检查 FRP 日志并适度提高 transport.poolCount。",
			res.Parallel.Success, res.Parallel.Attempts, res.Serial.Success, res.Serial.Attempts)
	case res.Serial.AvgMs > 0 && res.Parallel.MaxMs > res.Serial.AvgMs*2.0 && res.Parallel.MaxMs > 100:
		res.Conclusion = fmt.Sprintf("MC 端到端并发峰值明显抬升（峰值 %.1fms vs 串行均值 %.1fms），存在明显长尾抖动；建议晚高峰再用 iperf3 进一步确认是否触发带宽限流。",
			res.Parallel.MaxMs, res.Serial.AvgMs)
	default:
		res.Conclusion = fmt.Sprintf("MC 端到端短包握手表现平稳：串行均值 %.1fms，并发均值 %.1fms（峰值 %.1fms，成功率 %d/%d）。",
			res.Serial.AvgMs, res.Parallel.AvgMs, res.Parallel.MaxMs, res.Parallel.Success, res.Parallel.Attempts)
	}
	return res
}

func runPortMatrix(ctx context.Context, ip string, mcPort, frpPort int, baseICMP PingSample) ([]PortMatrixItem, bool, string) {
	type spec struct {
		port  int
		label string
	}
	raw := []spec{
		{mcPort, "MC 游戏端口"},
		{443, "HTTPS / 常用 TLS 端口"},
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
				if pr.OK && baseICMP.OK && baseICMP.RTTMs > 8 && pr.Latency < 2.5 {
					item.Note = "疑似本地 TUN 假握手"
				} else if !pr.OK {
					item.Note = "公网不可达 / 安全组未放行"
				}
			}
			items[idx] = item
		}(i, sp)
	}
	wg.Wait()

	sort.Slice(items, func(i, j int) bool { return items[i].Port < items[j].Port })
	p443OK := false
	p443TUN := false
	for _, it := range items {
		if it.Port == 443 {
			p443OK = it.OK
			if strings.Contains(it.Note, "TUN") {
				p443TUN = true
			}
		}
	}

	var note string
	switch {
	case p443TUN:
		note = "受本地代理 TUN 影响，公网端口握手探测失真；请在阿里云控制台检查安全组并在中转机执行 ss -tlnp 核对 443 占用。"
	case p443OK:
		note = "公网探测 443 当前有服务响应（如 Nginx/现有 FRP）；部署 FRP 443 前请先在服务器核对进程占用，冲突时可改用 8443。"
	default:
		note = "公网探测 443 无响应（可能是未监听，也可能是云安全组/防火墙未放行，不能直接判定本机空闲；部署前请先在控制台放行并核对端口占用）。"
	}
	return items, p443OK, note
}

func RunQoSTest(ctx context.Context, req QoSTestRequest) QoSTestResponse {
	host, port, portExplicit := parseHostPortInput(req.Host, req.Port)
	ip := strings.TrimSpace(req.RealIP)
	if ip == "" {
		passPort := 0
		if portExplicit {
			passPort = port
		}
		var dns DNSResult
		if strings.TrimSpace(req.DNSServer) != "" && req.DNSServer != "auto" {
			dns = resolveTargetWithCustomDNS(ctx, host, passPort, req.DNSServer)
		} else {
			dns = resolveTargetDNS(ctx, host, passPort, req.PreferDoH)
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

	// Quick baseline small ICMP probe first so MTU / TUN detection have ground truth
	baseICMP := singleICMPPing(ctx, ip, 1)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		resp.MTU = runMTUTest(ctx, ip, baseICMP)
	}()
	go func() {
		defer wg.Done()
		resp.Concurrency = runConcurrencyQoSTest(ctx, ip, host, port, baseICMP)
	}()
	go func() {
		defer wg.Done()
		resp.Ports, resp.Port443Reachable, resp.Port443Note = runPortMatrix(ctx, ip, port, req.FRPPort, baseICMP)
	}()
	wg.Wait()
	return resp
}
