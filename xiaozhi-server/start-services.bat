@echo off
cd /d "%~dp0"
title 小智自建后台 - 单窗口模式
chcp 936 >nul
if not exist logs mkdir logs

echo ============================================
echo   小智自建后台 - 单窗口模式
echo   ASR 8001 / TTS 8002 / 音源 8010 / 主服务 8000
echo ============================================
echo.

if not exist .venv\Scripts\python.exe (
  echo [错误] 缺少项目虚拟环境 .venv\Scripts\python.exe
  echo        请在项目目录执行:
  echo        E://devEnvironment//python//python.exe -m venv .venv
  echo        .venv\Scripts\python.exe -m pip install -r python\requirements.txt
  echo.
  pause
  exit /b 1
)
if not exist bin\server.exe (
  echo [错误] 缺少 bin\server.exe，请先编译:
  echo        go build -o bin/server.exe ./cmd/server
  echo.
  pause
  exit /b 1
)
where node >nul 2>nul
if errorlevel 1 (
  echo [错误] 未找到 node，音源服务需要 Node.js。
  echo.
  pause
  exit /b 1
)

".venv\Scripts\python.exe" python\start_all.py

echo.
echo 全部服务已停止。
pause
exit /b 0
