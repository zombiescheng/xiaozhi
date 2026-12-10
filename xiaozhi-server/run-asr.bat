@echo off
cd /d "%~dp0"
title 小智-ASR-8001
chcp 936 >nul
set "ASR_ENGINE=sherpa"
set "ASR_MODEL_DIR=./models/sensevoice"
set "ASR_TOKENS=./models/sensevoice/tokens.txt"
set "ASR_LISTEN=127.0.0.1"
set "ASR_PORT=8001"

rem 从 .env 读 XIAOZHI_PYTHON（本机有两个 python，必须固定用装好依赖的那个）
if exist .env (
  for /f "usebackq eol=# tokens=1,* delims==" %%a in (".env") do set "%%a=%%b"
)
set "PY=%XIAOZHI_PYTHON%"
if not defined PY set "PY=python"

echo ============================================
echo   ASR + Silero VAD 服务   端口 8001
echo ============================================
echo [ASR] 解释器: %PY%
"%PY%" -c "import sherpa_onnx, onnxruntime, av, numpy" >nul 2>nul
if errorlevel 1 (
  echo [错误] 这个 Python 缺少依赖 sherpa-onnx / onnxruntime / av / numpy。
  echo        修复: "%PY%" -m pip install sherpa-onnx onnxruntime av numpy
  echo        或在 .env 里把 XIAOZHI_PYTHON 指向已装好依赖的 python.exe
  echo.
  pause
  exit /b 1
)
echo [ASR] 加载 SenseVoice 模型需要几秒，看到「服务就绪」才算好。
echo [ASR] 崩溃自动重启（2/4/8 秒退避）；退出码 2 表示配置/端口问题，不再重启。
echo [ASR] 日志同时写入 logs\asr.log（崩溃调用栈也在里面）。
echo.

"%PY%" python/asr_supervisor.py

echo.
echo [ASR] 守护进程已退出，按任意键关闭窗口。
pause
