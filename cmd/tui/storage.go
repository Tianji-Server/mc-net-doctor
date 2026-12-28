package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mc-net-doctor/doctor"
)

const maxHistoryEntries = 15

// HistoryEntry mirrors the Web UI's local snapshot schema for daytime vs peak comparisons.
type HistoryEntry struct {
	ID         string                  `json:"id"`
	SavedAt    string                  `json:"savedAt"`
	Host       string                  `json:"host"`
	Port       int                     `json:"port"`
	FRPPort    int                     `json:"frpPort,omitempty"`
	DNSServer  string                  `json:"dnsServer,omitempty"`
	Diagnose   doctor.DiagnoseResponse `json:"diagnose"`
}

func resolveDataDir(override string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ".mc-net-doctor"
	}
	// If invoked from cmd/tui, anchor to repo root when go.mod exists two levels up.
	if _, err := os.Stat(filepath.Join(cwd, "..", "..", "go.mod")); err == nil {
		if filepath.Base(cwd) == "tui" {
			return filepath.Join(cwd, "..", "..", ".mc-net-doctor")
		}
	}
	return filepath.Join(cwd, ".mc-net-doctor")
}

func historyFilePath(dataDir string) string {
	return filepath.Join(dataDir, "history.json")
}

func loadHistory(dataDir string) ([]HistoryEntry, error) {
	p := historyFilePath(dataDir)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	var list []HistoryEntry
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func saveHistory(dataDir string, entries []HistoryEntry) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	if len(entries) > maxHistoryEntries {
		entries = entries[:maxHistoryEntries]
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(historyFilePath(dataDir), b, 0o644)
}

func appendHistory(dataDir string, entry HistoryEntry) ([]HistoryEntry, error) {
	list, _ := loadHistory(dataDir)
	list = append([]HistoryEntry{entry}, list...)
	if len(list) > maxHistoryEntries {
		list = list[:maxHistoryEntries]
	}
	if err := saveHistory(dataDir, list); err != nil {
		return list, err
	}
	return list, nil
}

func exportJSONFile(dataDir, prefix string, payload interface{}) (string, error) {
	exportDir := filepath.Join(dataDir, "exports")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.json", prefix, time.Now().Format("20060102-150405"))
	fullPath := filepath.Join(exportDir, name)
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(fullPath, b, 0o644); err != nil {
		return "", err
	}
	return fullPath, nil
}

// --- FRP Anti-QoS Config Generator (aligned with web/index.html) ---

type FRPMode string

const (
	FRPModeTLS443 FRPMode = "tls443"
	FRPModeWS443  FRPMode = "ws443"
	FRPModeWSS443 FRPMode = "wss443"
)

type FRPParams struct {
	Mode       FRPMode
	ServerAddr string
	BindPort   int
	MCPort     int
	Token      string
}

type FRPConfigBundle struct {
	ModeLabel  string
	HintLevel  string
	Hint       string
	AddrWarn   string
	Caddyfile  string
	FRPS       string
	FRPC       string
	BBRCommand string
}

const bbrSysctlCmd = `cat << 'EOF' | sudo tee -a /etc/sysctl.conf
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_slow_start_after_idle = 0
EOF
sudo sysctl -p`

func generateFRPBundle(p FRPParams) FRPConfigBundle {
	addr := strings.TrimSpace(p.ServerAddr)
	if addr == "" {
		addr = "你的阿里云IP"
	}
	bindPort := p.BindPort
	if bindPort <= 0 || bindPort > 65535 {
		bindPort = 443
	}
	mcPort := p.MCPort
	if mcPort <= 0 || mcPort > 65535 {
		mcPort = 25565
	}
	token := strings.TrimSpace(p.Token)
	if token == "" {
		token = "ChangeMe_StrongToken_2026"
	}

	b := FRPConfigBundle{BBRCommand: bbrSysctlCmd}

	switch p.Mode {
	case FRPModeWSS443:
		isRawIP := net.ParseIP(addr) != nil || strings.Contains(addr, ":")
		domain := addr
		if isRawIP {
			domain = "frp.你的域名.com"
			b.AddrWarn = "WSS 模式需填有效域名（当前输入为 IP，已临时占位为 frp.你的域名.com）"
		}
		b.ModeLabel = "标准 WSS 443（需域名 + Caddy 前置反代）"
		b.HintLevel = "warn"
		b.Hint = "frps 不在 bindPort 直接终结外层 WSS 证书，需由 Caddy 在 443 终结 TLS 后反代 /~!frp 到本机 127.0.0.1:7000。"
		b.Caddyfile = fmt.Sprintf(`# 阿里云轻量侧 /etc/caddy/Caddyfile（自动申请并续期 HTTPS 证书）
%s:%d {
    handle /~!frp {
        reverse_proxy 127.0.0.1:7000
    }
    respond "OK" 200
}
`, domain, bindPort)
		b.FRPS = fmt.Sprintf(`# 阿里云轻量侧 frps.toml（仅监听回环，由 Caddy 反代 WSS 流量）
bindAddr = "127.0.0.1"
bindPort = 7000
auth.method = "token"
auth.token = %q

# 外层 TLS 已由 Caddy 终结；关闭 tcpMux 避免单流队头阻塞
transport.tcpMux = false
transport.tls.force = false
`, token)
		b.FRPC = fmt.Sprintf(`# 家宽 MC 宿主机侧 frpc.toml (FRP v0.52+)
serverAddr = %q
serverPort = %d
auth.method = "token"
auth.token = %q

transport.tcpMux = false
transport.protocol = "wss"
transport.poolCount = 6
transport.heartbeatInterval = 15
transport.heartbeatTimeout = 45
# 外层 WSS 已走 Caddy TLS，关闭内层重复 TLS 降低开销
transport.tls.enable = false

[[proxies]]
name = "mc-server"
type = "tcp"
localIP = "127.0.0.1"
localPort = %d
remotePort = %d
transport.useCompression = false
transport.useEncryption = false
`, domain, bindPort, token, mcPort, mcPort)

	case FRPModeWS443:
		b.ModeLabel = "原生 WS 443 + 内层 TLS（免反代）"
		b.HintLevel = "info"
		b.Hint = "frps 原生支持在 bindPort 直接接收 websocket，无需域名证书或 Caddy，内层走 FRP TLS 加密，直接可用。"
		b.FRPS = fmt.Sprintf(`# 阿里云轻量侧 frps.toml (FRP v0.52+ 原生 WebSocket)
bindPort = %d
auth.method = "token"
auth.token = %q

transport.tcpMux = false
transport.tls.force = true
`, bindPort, token)
		b.FRPC = fmt.Sprintf(`# 家宽 MC 宿主机侧 frpc.toml (FRP v0.52+)
serverAddr = %q
serverPort = %d
auth.method = "token"
auth.token = %q

transport.tcpMux = false
transport.protocol = "websocket"
transport.poolCount = 6
transport.heartbeatInterval = 15
transport.heartbeatTimeout = 45
transport.tls.enable = true
transport.tls.disableCustomTLSFirstByte = true

[[proxies]]
name = "mc-server"
type = "tcp"
localIP = "127.0.0.1"
localPort = %d
remotePort = %d
transport.useCompression = false
transport.useEncryption = false
`, addr, bindPort, token, mcPort, mcPort)

	default:
		b.ModeLabel = "TCP 443 + 标准 TLS（免反代，推荐）"
		b.HintLevel = "ok"
		b.Hint = fmt.Sprintf("最简推荐方案：利用 %d 端口 + 标准 TLS 握手（disableCustomTLSFirstByte = true 去除 FRP 特征首字节），零反代组件、延迟最低。", bindPort)
		b.FRPS = fmt.Sprintf(`# 阿里云轻量侧 frps.toml (FRP v0.52+)
bindPort = %d
auth.method = "token"
auth.token = %q

# 关闭多路复用：避免单流 QoS 限速与全服队头阻塞
transport.tcpMux = false
transport.tls.force = true
`, bindPort, token)
		b.FRPC = fmt.Sprintf(`# 家宽 MC 宿主机侧 frpc.toml (FRP v0.52+)
serverAddr = %q
serverPort = %d
auth.method = "token"
auth.token = %q

transport.tcpMux = false
transport.protocol = "tcp"
transport.poolCount = 6
transport.heartbeatInterval = 15
transport.heartbeatTimeout = 45
transport.tls.enable = true
# 标准 TLS ClientHello，去除 FRP 特征首字节
transport.tls.disableCustomTLSFirstByte = true

[[proxies]]
name = "mc-server"
type = "tcp"
localIP = "127.0.0.1"
localPort = %d
remotePort = %d
transport.useCompression = false
transport.useEncryption = false
`, addr, bindPort, token, mcPort, mcPort)
	}

	return b
}

func exportFRPConfigs(dataDir string, bundle FRPConfigBundle) (string, error) {
	frpDir := filepath.Join(dataDir, "frp")
	if err := os.MkdirAll(frpDir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(frpDir, "frps.toml"), []byte(bundle.FRPS), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(frpDir, "frpc.toml"), []byte(bundle.FRPC), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(frpDir, "enable-bbr.sh"), []byte("#!/usr/bin/env bash\n"+bundle.BBRCommand+"\n"), 0o755); err != nil {
		return "", err
	}
	caddyPath := filepath.Join(frpDir, "Caddyfile")
	if bundle.Caddyfile != "" {
		if err := os.WriteFile(caddyPath, []byte(bundle.Caddyfile), 0o644); err != nil {
			return "", err
		}
	} else if err := os.Remove(caddyPath); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return frpDir, nil
}
