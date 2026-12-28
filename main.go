package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"mc-net-doctor/doctor"
)

//go:embed web/index.html
var webFS embed.FS

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "本地监听地址")
	noOpen := flag.Bool("no-open", false, "启动时不自动打开浏览器")
	flag.Parse()

	mux := http.NewServeMux()

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", fileServer)

	mux.HandleFunc("/api/diagnose", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var req doctor.DiagnoseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数解析失败: " + err.Error()})
			return
		}
		if strings.TrimSpace(req.Host) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入域名或 IP"})
			return
		}
		if req.Port < 0 || req.Port > 65535 || req.FRPPort < 0 || req.FRPPort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口号必须在 1~65535 之间"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		resp := doctor.RunFullDiagnose(ctx, req)
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/api/probe", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var req doctor.ProbeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数解析失败"})
			return
		}
		if strings.TrimSpace(req.Host) == "" && strings.TrimSpace(req.RealIP) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少目标地址"})
			return
		}
		if req.Port < 0 || req.Port > 65535 || req.FRPPort < 0 || req.FRPPort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口号必须在 1~65535 之间"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		resp := doctor.RunSingleProbe(ctx, req)
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/api/netinfo", func(w http.ResponseWriter, r *http.Request) {
		targetIP := r.URL.Query().Get("target")
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, doctor.RunNetInfo(ctx, targetIP))
	})

	mux.HandleFunc("/api/qos-test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var req doctor.QoSTestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数解析失败"})
			return
		}
		if strings.TrimSpace(req.Host) == "" && strings.TrimSpace(req.RealIP) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少目标地址"})
			return
		}
		if req.Port < 0 || req.Port > 65535 || req.FRPPort < 0 || req.FRPPort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口号必须在 1~65535 之间"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, doctor.RunQoSTest(ctx, req))
	})

	mux.HandleFunc("/api/dns-bench", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var req doctor.DNSBenchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求参数解析失败"})
			return
		}
		if strings.TrimSpace(req.Host) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入测试域名"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, doctor.RunDNSBench(ctx, req))
	})

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		// Fall back to any free local port
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatalf("无法监听本地端口: %v", err)
		}
	}

	url := fmt.Sprintf("http://%s", ln.Addr().String())
	fmt.Println("====================================================")
	fmt.Println("  MC Net Doctor — 晚高峰 QoS / FRP 中转可视化诊断工具")
	fmt.Printf("  访问地址: %s\n", url)
	fmt.Println("  按 Ctrl+C 退出程序")
	fmt.Println("====================================================")

	if !*noOpen {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(url)
		}()
	}

	srv := &http.Server{
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second,
	}
	if err := srv.Serve(ln); err != nil {
		log.Fatal(err)
	}
}
