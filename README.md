# MC Net Doctor v2.4

针对 **家宽 + FRP + 云中转** 架构的 Minecraft 晚高峰 QoS / 延迟 / 断流可视化诊断与调优工作台。

零第三方依赖，纯 Go 标准库 + 内嵌单页 Web 仪表盘，编译后为单个可执行文件，可直接发给玩家或放到家宽/阿里云机器运行。

## 核心功能

- **出口与跨网画像**：自动识别本机公网出口归属地、运营商、IPv6 直连能力，并与中转机归属地对比提示跨省/跨网风险。
- **防 Fake-IP / 代理干扰**：同时读取系统 DNS 与 DoH（AliDNS / DNSPod），自动识别 Mihomo/Clash Fake-IP（`198.18.0.0/15`）并切真实 IP 测速；支持 `_minecraft._tcp` SRV 与 AAAA 检测。
- **三段式动画拓扑 + 健康评分环（0~100）**：
  - 实时拆解 `本机 → 云中转 (ICMP)` 与 `中转 → FRP → 家宽 MC (端到端 SLP Ping)`，自动计算回源增量并显示真实 MC 服务器图标与 MOTD。
- **交互式延迟曲线 & 实时监控**：支持 `1s / 1.5s / 3s / 5s` 采样、鼠标悬停十字准星查看每点详细数值、P95 统计以及一键导出 PNG 截图。
- **QoS 专项 & MTU 探测**：
  - PMTU 最大不分片阶梯探测（`1500 / 1480 / 1452 / 1400 / 1280`）
  - 单流串行 vs 4 并发流对比（识别排队拥塞 / `tcpMux` 队头阻塞）
  - 中转机常用端口矩阵扫描（检查 `443` 是否适合做 FRP TLS 伪装口）
- **FRP 抗 QoS 配置生成器**：联动实测结果一键生成 `frps.toml`、`frpc.toml`（支持 TCP 443 标准 TLS 与 WSS 443 伪装）及 Linux BBR 调优命令。
- **历史对比**：浏览器本地自动保存最近 15 次体检快照，方便白天 vs 晚高峰或改配置前后一键回看对比并导出 JSON。

## 编译与运行

```powershell
cd d:\IntelliJWorkspace\ARC\mc-net-doctor
go build -ldflags="-s -w" -o mc-net-doctor.exe .
.\mc-net-doctor.exe
```

编译为 Linux 版本（可在家宽 Linux 宿主机或阿里云运行，加 `-no-open`）：

```powershell
$env:GOOS="linux"; $env:GOARCH="amd64"
go build -ldflags="-s -w" -o mc-net-doctor-linux .
```

### 命令行参数

- `-addr 127.0.0.1:18080`：自定义监听地址（局域网访问可改为 `0.0.0.0:18080`）。
- `-no-open`：启动时不自动打开浏览器。

## TUI 调试模式（独立启动，不编入 Web exe）

项目提供独立的tui终端仪表盘（位于 `cmd/tui`，使用独立 `go.mod`，不影响主 Web 程序的纯标准库零依赖编译）：

```powershell
# Windows (PowerShell 或双击/CMD 运行 start-tui.bat)
.\start-tui.ps1
.\start-tui.bat -host play.example.com -port 25565 -auto
.\start-tui.ps1 -Rebuild
```

```bash
# Linux / macOS
chmod +x ./start-tui.sh
./start-tui.sh
./start-tui.sh -host play.example.com -port 25565 -auto
./start-tui.sh --rebuild
```

- 启动脚本会自动检测 Go 环境，并将 TUI 编译缓存到 `.mc-net-doctor/bin/` 以加速二次启动（源码变更自动重编）。
- TUI 内的历史快照、导出 JSON 与 FRP 配置文件统一保存在 `.mc-net-doctor/` 下。
