package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- Custom DNS Resolver & Multi-DNS Benchmark ---

type DNSServerOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Addr  string `json:"addr"` // "system", "auto", "https://...", or "IP[:53]"
}

type DNSBenchRequest struct {
	Host       string            `json:"host"`
	Servers    []DNSServerOption `json:"servers"`
	PingResult bool              `json:"pingResult"`
}

type DNSBenchItem struct {
	ID             string      `json:"id"`
	Label          string      `json:"label"`
	Addr           string      `json:"addr"`
	Protocol       string      `json:"protocol"` // DoH, UDP, System
	OK             bool        `json:"ok"`
	LatencyMs      float64     `json:"latencyMs"`
	IPv4           []string    `json:"ipv4"`
	IPv6           []string    `json:"ipv6"`
	SRV            []SRVRecord `json:"srv"`
	ResolvedTarget string      `json:"resolvedTarget"`
	ResolvedPort   int         `json:"resolvedPort"`
	FakeIP         bool        `json:"fakeIP"`
	PingOK         bool        `json:"pingOK,omitempty"`
	PingMs         float64     `json:"pingMs,omitempty"`
	Error          string      `json:"error,omitempty"`
}

type DNSBenchResponse struct {
	Timestamp     string         `json:"timestamp"`
	Host          string         `json:"host"`
	Consistent    bool           `json:"consistent"`
	UniqueIPv4s   []string       `json:"uniqueIPv4s"`
	FastestDNS    string         `json:"fastestDNS"`
	Summary       string         `json:"summary"`
	Items         []DNSBenchItem `json:"items"`
}

var presetDoHMap = map[string]struct {
	Name string
	URL  string
}{
	"alidns":     {"AliDNS DoH (223.5.5.5)", "https://223.5.5.5/resolve"},
	"dnspod":     {"DNSPod DoH (doh.pub)", "https://doh.pub/resolve"},
	"cloudflare": {"Cloudflare DoH (1.1.1.1)", "https://1.1.1.1/dns-query"},
	"google":     {"Google DoH (8.8.8.8)", "https://8.8.8.8/resolve"},
}

func querySingleDoHURL(ctx context.Context, endpointURL, name, qtype string) (*dohResponse, error) {
	sep := "?"
	if strings.Contains(endpointURL, "?") {
		sep = "&"
	}
	u := fmt.Sprintf("%s%sname=%s&type=%s", endpointURL, sep, url.QueryEscape(name), url.QueryEscape(qtype))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := dohHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var dr dohResponse
	if err := json.Unmarshal(body, &dr); err != nil {
		return nil, fmt.Errorf("JSON解析失败: %v", err)
	}
	return &dr, nil
}

func newUDPResolver(serverAddr string) *net.Resolver {
	addr := strings.TrimSpace(serverAddr)
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "53")
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3500 * time.Millisecond}
			return d.DialContext(ctx, "udp", addr)
		},
	}
}

func normalizeDNSAddr(spec string) (mode, label, addr string) {
	s := strings.TrimSpace(spec)
	if s == "" || s == "auto" {
		return "auto", "自动 DoH (AliDNS/DNSPod)", "auto"
	}
	if s == "system" {
		return "system", "本机系统 DNS", "system"
	}
	if p, ok := presetDoHMap[strings.ToLower(s)]; ok {
		return "doh", p.Name, p.URL
	}
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return "doh", s, s
	}
	s = strings.TrimPrefix(s, "udp://")
	s = strings.TrimPrefix(s, "udp:")
	return "udp", "UDP DNS (" + s + ")", s
}

func resolveWithSpecifiedDNS(ctx context.Context, host string, dnsSpec string, explicitPort int, portExplicit bool) DNSBenchItem {
	mode, defLabel, addr := normalizeDNSAddr(dnsSpec)
	item := DNSBenchItem{
		ID:             dnsSpec,
		Label:          defLabel,
		Addr:           addr,
		ResolvedTarget: host,
		ResolvedPort:   explicitPort,
	}
	if item.ResolvedPort <= 0 {
		item.ResolvedPort = 25565
	}

	t0 := time.Now()
	switch mode {
	case "auto":
		item.Protocol = "DoH"
		passPort := 0
		if portExplicit {
			passPort = item.ResolvedPort
		}
		dnsRes := resolveTargetDNS(ctx, host, passPort, true)
		item.LatencyMs = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
		item.Label = dnsRes.DoHProvider
		if item.Label == "" {
			item.Label = defLabel
		}
		item.IPv4 = dnsRes.DoHIPv4
		item.IPv6 = dnsRes.DoHIPv6
		item.SRV = dnsRes.SRV
		item.ResolvedTarget = dnsRes.ResolvedHost
		item.ResolvedPort = dnsRes.ResolvedPort
		item.Error = dnsRes.Error
		item.OK = len(item.IPv4) > 0 || len(item.IPv6) > 0

	case "doh":
		item.Protocol = "DoH"
		srvTarget := host
		if !portExplicit {
			if dr, err := querySingleDoHURL(ctx, addr, "_minecraft._tcp."+host, "SRV"); err == nil && dr != nil {
				for _, ans := range dr.Answer {
					if ans.Type == 33 {
						parts := strings.Fields(ans.Data)
						if len(parts) == 4 {
							prio, _ := strconv.Atoi(parts[0])
							weight, _ := strconv.Atoi(parts[1])
							sp, _ := strconv.Atoi(parts[2])
							tg := strings.TrimSuffix(parts[3], ".")
							item.SRV = append(item.SRV, SRVRecord{Target: tg, Port: sp, Priority: prio, Weight: weight})
						}
					}
				}
				if len(item.SRV) > 0 {
					sort.Slice(item.SRV, func(i, j int) bool { return item.SRV[i].Priority < item.SRV[j].Priority })
					srvTarget = item.SRV[0].Target
					item.ResolvedTarget = srvTarget
					item.ResolvedPort = item.SRV[0].Port
				}
			}
		}

		var wg sync.WaitGroup
		var mu sync.Mutex
		var errA error
		wg.Add(2)
		go func() {
			defer wg.Done()
			dr, err := querySingleDoHURL(ctx, addr, srvTarget, "A")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errA = err
				return
			}
			for _, ans := range dr.Answer {
				if ans.Type == 1 && net.ParseIP(ans.Data) != nil {
					item.IPv4 = append(item.IPv4, ans.Data)
				}
			}
		}()
		go func() {
			defer wg.Done()
			dr, err := querySingleDoHURL(ctx, addr, srvTarget, "AAAA")
			if err != nil || dr == nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, ans := range dr.Answer {
				if ans.Type == 28 && net.ParseIP(ans.Data) != nil {
					item.IPv6 = append(item.IPv6, ans.Data)
				}
			}
		}()
		wg.Wait()
		item.LatencyMs = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
		if len(item.IPv4) > 0 || len(item.IPv6) > 0 {
			item.OK = true
		} else if errA != nil {
			item.Error = errA.Error()
		} else {
			item.Error = "无 A/AAAA 记录"
		}

	case "system", "udp":
		var resolver *net.Resolver
		if mode == "system" {
			item.Protocol = "System"
			resolver = net.DefaultResolver
		} else {
			item.Protocol = "UDP:53"
			resolver = newUDPResolver(addr)
		}

		qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()

		srvTarget := host
		if !portExplicit {
			if _, srvs, err := resolver.LookupSRV(qCtx, "minecraft", "tcp", host); err == nil && len(srvs) > 0 {
				for _, s := range srvs {
					item.SRV = append(item.SRV, SRVRecord{
						Target:   strings.TrimSuffix(s.Target, "."),
						Port:     int(s.Port),
						Priority: int(s.Priority),
						Weight:   int(s.Weight),
					})
				}
				srvTarget = item.SRV[0].Target
				item.ResolvedTarget = srvTarget
				item.ResolvedPort = item.SRV[0].Port
			}
		}

		var wg sync.WaitGroup
		var mu sync.Mutex
		var errV4 error
		wg.Add(2)
		go func() {
			defer wg.Done()
			ips, err := resolver.LookupIP(qCtx, "ip4", srvTarget)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errV4 = err
				return
			}
			for _, ip := range ips {
				item.IPv4 = append(item.IPv4, ip.String())
			}
		}()
		go func() {
			defer wg.Done()
			ips, err := resolver.LookupIP(qCtx, "ip6", srvTarget)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, ip := range ips {
				item.IPv6 = append(item.IPv6, ip.String())
			}
		}()
		wg.Wait()
		item.LatencyMs = round2(float64(time.Since(t0).Microseconds()) / 1000.0)
		if len(item.IPv4) > 0 || len(item.IPv6) > 0 {
			item.OK = true
		} else if errV4 != nil {
			item.Error = errV4.Error()
		} else {
			item.Error = "无解析记录"
		}
	}

	for _, ip := range item.IPv4 {
		if isFakeIP(ip) {
			item.FakeIP = true
			break
		}
	}
	if !item.FakeIP {
		for _, ip := range item.IPv6 {
			if isFakeIP(ip) {
				item.FakeIP = true
				break
			}
		}
	}
	sort.Strings(item.IPv4)
	sort.Strings(item.IPv6)
	return item
}

func RunDNSBench(ctx context.Context, req DNSBenchRequest) DNSBenchResponse {
	host, port, portExplicit := parseHostPortInput(req.Host, 0)
	resp := DNSBenchResponse{
		Timestamp: time.Now().Format("2006-01-02 15:04:05"),
		Host:      host,
	}
	if host == "" {
		resp.Summary = "请输入需要测试的域名"
		return resp
	}

	servers := req.Servers
	if len(servers) == 0 {
		servers = []DNSServerOption{
			{ID: "system", Label: "本机系统 DNS", Addr: "system"},
			{ID: "alidns", Label: "阿里 DoH (223.5.5.5)", Addr: "alidns"},
			{ID: "dnspod", Label: "腾讯 DNSPod DoH", Addr: "dnspod"},
			{ID: "cloudflare", Label: "Cloudflare DoH (1.1.1.1)", Addr: "cloudflare"},
			{ID: "google", Label: "Google DoH (8.8.8.8)", Addr: "google"},
			{ID: "114", Label: "114 DNS (UDP)", Addr: "114.114.114.114"},
			{ID: "baidu", Label: "百度 DNS (UDP)", Addr: "180.76.76.76"},
		}
	}

	items := make([]DNSBenchItem, len(servers))
	var wg sync.WaitGroup
	for i, sv := range servers {
		wg.Add(1)
		go func(idx int, opt DNSServerOption) {
			defer wg.Done()
			res := resolveWithSpecifiedDNS(ctx, host, opt.Addr, port, portExplicit)
			res.ID = opt.ID
			if opt.Label != "" {
				res.Label = opt.Label
			}
			if req.PingResult && res.OK && !res.FakeIP && len(res.IPv4) > 0 {
				ps := singleICMPPing(ctx, res.IPv4[0], 1)
				res.PingOK = ps.OK
				res.PingMs = ps.RTTMs
			}
			items[idx] = res
		}(i, sv)
	}
	wg.Wait()
	resp.Items = items

	uniqueSet := map[string]bool{}
	var fastestDoH string
	fastestDoHMs := 999999.0
	for _, it := range items {
		if it.OK && !it.FakeIP {
			for _, ip := range it.IPv4 {
				uniqueSet[ip] = true
			}
			if it.Protocol == "DoH" && it.LatencyMs > 0 && it.LatencyMs < fastestDoHMs {
				fastestDoHMs = it.LatencyMs
				fastestDoH = fmt.Sprintf("%s (%.1fms)", it.Label, it.LatencyMs)
			}
		}
	}
	for ip := range uniqueSet {
		resp.UniqueIPv4s = append(resp.UniqueIPv4s, ip)
	}
	sort.Strings(resp.UniqueIPv4s)
	resp.FastestDNS = fastestDoH
	resp.Consistent = len(resp.UniqueIPv4s) <= 1

	switch {
	case len(resp.UniqueIPv4s) == 0:
		resp.Summary = "所有有效公共 DNS 均未返回真实 IPv4 记录，请检查域名配置或网络连通性。"
	case len(resp.UniqueIPv4s) == 1:
		resp.Summary = fmt.Sprintf("各公共 DNS 解析一致，均指向 %s（未见分流或污染差异）。注意：DoH 耗时含 HTTPS/TLS 握手且可能经过系统代理，仅建议同协议对比，核心应关注解析 IP 一致性与目标 IP 延迟。", resp.UniqueIPv4s[0])
	default:
		resp.Summary = fmt.Sprintf("检测到 %d 个不同解析 IP（%s），说明存在智能分流、多线负载或部分缓存/劫持差异。建议重点对比各解析 IP 的 ICMP 延迟选出最优入口。", len(resp.UniqueIPv4s), strings.Join(resp.UniqueIPv4s, " / "))
	}
	return resp
}

func resolveTargetWithCustomDNS(ctx context.Context, rawHost string, explicitPort int, dnsSpec string) DNSResult {
	host, port, portExplicit := parseHostPortInput(rawHost, explicitPort)
	res := DNSResult{
		InputHost:    host,
		ResolvedHost: host,
		ResolvedPort: port,
	}
	if res.ResolvedPort <= 0 {
		res.ResolvedPort = 25565
	}
	if ip := net.ParseIP(host); ip != nil {
		res.ResolvedIP = ip.String()
		if ip.To4() != nil {
			res.DoHIPv4 = []string{ip.String()}
		} else {
			res.DoHIPv6 = []string{ip.String()}
		}
		return res
	}

	sysCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	sysIPs, _ := net.DefaultResolver.LookupHost(sysCtx, host)
	cancel()
	res.SystemIPs = sysIPs
	for _, sip := range sysIPs {
		if isFakeIP(sip) {
			res.FakeIPDetected = true
			break
		}
	}

	item := resolveWithSpecifiedDNS(ctx, host, dnsSpec, port, portExplicit)
	res.DoHProvider = item.Label
	res.DoHIPv4 = item.IPv4
	res.DoHIPv6 = item.IPv6
	res.SRV = item.SRV
	res.ResolvedHost = item.ResolvedTarget
	res.ResolvedPort = item.ResolvedPort
	if len(item.IPv4) > 0 {
		res.ResolvedIP = item.IPv4[0]
	} else if len(item.IPv6) > 0 {
		res.ResolvedIP = item.IPv6[0]
	} else {
		res.Error = fmt.Sprintf("指定 DNS (%s) 解析失败: %s", item.Label, item.Error)
	}
	return res
}
