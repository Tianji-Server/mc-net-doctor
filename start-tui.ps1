#!/usr/bin/env pwsh
# MC Net Doctor — TUI 独立调试启动脚本 (Windows PowerShell)
# 用法示例:
#   .\start-tui.ps1
#   .\start-tui.ps1 -host play.example.com -auto
#   .\start-tui.ps1 -Rebuild -host 59.110.156.10 -port 25565 -frp-port 443

$ErrorActionPreference = "Stop"

$RootDir = $PSScriptRoot
$TuiDir = Join-Path $RootDir "cmd\tui"
$CacheDir = Join-Path $RootDir ".mc-net-doctor\bin"
$BinPath = Join-Path $CacheDir "mc-net-doctor-tui.exe"

# 解析 --rebuild / -Rebuild 并透传其余参数给 TUI
$ForceRebuild = $false
$PassArgs = New-Object System.Collections.Generic.List[string]
foreach ($a in $args) {
    if ($a -ieq "-Rebuild" -or $a -ieq "--rebuild") {
        $ForceRebuild = $true
    } else {
        $PassArgs.Add($a)
    }
}

# 1. 查找 Go 可执行文件（优先 PATH，其次常见安装路径）
$GoBin = $null
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($goCmd) {
    $GoBin = $goCmd.Source
} else {
    $candidates = @(
        "C:\Program Files\Go\bin\go.exe",
        "C:\Go\bin\go.exe",
        (Join-Path $env:LOCALAPPDATA "Programs\Go\bin\go.exe")
    )
    foreach ($c in $candidates) {
        if (Test-Path $c) {
            $GoBin = $c
            break
        }
    }
}

if (-not $GoBin) {
    Write-Host "[错误] 未找到 Go 环境。请先安装 Go 1.24+ 并加入 PATH。" -ForegroundColor Red
    exit 1
}

# 2. 检查是否需要编译或增量重编缓存二进制
$NeedBuild = $ForceRebuild -or (-not (Test-Path $BinPath))
if (-not $NeedBuild) {
    $binTime = (Get-Item $BinPath).LastWriteTimeUtc
    $watchPaths = @(
        (Join-Path $RootDir "doctor"),
        $TuiDir
    )
    $newestSrc = Get-ChildItem -Path $watchPaths -Recurse -File -Include *.go, go.mod, go.sum -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTimeUtc -Descending |
        Select-Object -First 1
    if ($newestSrc -and $newestSrc.LastWriteTimeUtc -gt $binTime) {
        $NeedBuild = $true
    }
}

if ($NeedBuild) {
    New-Item -ItemType Directory -Force -Path $CacheDir | Out-Null
    Write-Host "◆ 正在编译 MC Net Doctor TUI 调试缓存..." -ForegroundColor DarkYellow
    Push-Location $TuiDir
    try {
        & $GoBin build -o $BinPath .
        if ($LASTEXITCODE -ne 0) {
            Write-Host "[错误] TUI 编译失败 (exit $LASTEXITCODE)" -ForegroundColor Red
            exit $LASTEXITCODE
        }
    } finally {
        Pop-Location
    }
}

# 3. 启动 TUI（以项目根目录为工作目录，确保 .mc-net-doctor 落盘在根目录）
Push-Location $RootDir
try {
    & $BinPath @PassArgs
    exit $LASTEXITCODE
} finally {
    Pop-Location
}
