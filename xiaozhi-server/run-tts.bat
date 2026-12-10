@echo off
cd /d "%~dp0"
title 小智-TTS-8002
set "TTS_VOICE=zh-CN-XiaoxiaoNeural"
set "TTS_LISTEN=127.0.0.1"
set "TTS_PORT=8002"
rem 清掉代理，避免代理拦截 edge-tts 的微软接口
set "HTTP_PROXY="
set "HTTPS_PROXY="
set "http_proxy="
set "https_proxy="
set "ALL_PROXY="
set "all_proxy="

rem 从 .env 读 XIAOZHI_PYTHON（本机有两个 python，必须固定用装好依赖的那个）
if exist .env (
  for /f "usebackq eol=# tokens=1,* delims==" %%a in (".env") do set "%%a=%%b"
)
set "PY=%XIAOZHI_PYTHON%"
if not defined PY set "PY=python"

echo ============================================
echo   TTS 服务（edge-tts）   端口 8002
echo ============================================
echo [TTS] 解释器: %PY%
"%PY%" -c "import edge_tts, imageio_ffmpeg" >nul 2>nul
if errorlevel 1 (
  echo [错误] 这个 Python 缺少依赖 edge-tts / imageio-ffmpeg。
  echo        修复: "%PY%" -m pip install edge-tts imageio-ffmpeg
  echo        或在 .env 里把 XIAOZHI_PYTHON 指向已装好依赖的 python.exe
  echo.
  pause
  exit /b 1
)
echo [TTS] 首次合成需要联网，请保持网络可用。
echo.
"%PY%" python/tts_http_server.py
echo.
echo [TTS] 服务已退出，退出码 = %errorlevel%
echo       （若是端口冲突，请先运行 stop-services.bat）
echo.
pause
exit /b
