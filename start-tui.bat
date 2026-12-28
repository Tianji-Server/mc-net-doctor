@echo off
setlocal
chcp 65001 >nul

where pwsh >nul 2>&1
if %errorlevel%==0 (
    pwsh -NoProfile -ExecutionPolicy Bypass -File "%~dp0start-tui.ps1" %*
    exit /b %errorlevel%
)

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0start-tui.ps1" %*
exit /b %errorlevel%
