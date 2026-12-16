@echo off
cd /d "%~dp0"
title 小智-主服务-8000
if not exist logs mkdir logs

rem 必须清代理，否则 Go 调 LLM 会 403（网关在局域网，代理会拦）
set "HTTP_PROXY="
set "HTTPS_PROXY="
set "http_proxy="
set "https_proxy="
set "ALL_PROXY="
set "all_proxy="

echo ============================================
echo   Go 主服务   端口 8000
echo ============================================
if not exist bin\server.exe (
  echo [错误] 缺少 bin\server.exe，请先编译：
  echo        go build -o bin/server.exe ./cmd/server
  echo.
  pause
  exit /b 1
)
if exist .env (
  echo [服务] 将自动加载 .env 中的密钥
) else (
  echo [警告] 没有 .env 文件，LLM 会因缺少 api_key 启动失败
)
echo [服务] 配置: configs\config.device.yaml
echo.
bin\server.exe -config configs\config.device.yaml
echo.
echo [服务] 已退出，退出码 = %errorlevel%
echo       （若是端口冲突，请先运行 stop-services.bat）
echo.
pause
exit /b
