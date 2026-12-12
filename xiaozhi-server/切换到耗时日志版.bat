@echo off
cd /d "%~dp0"
title 更新服务到最新版本
chcp 936 >nul

echo ============================================
echo   更新 server.exe 到最新版本（耗时日志 + 性能分析）
echo   会短暂停止服务（约 3 秒），设备会自动重连
echo ============================================
echo.

if not exist bin\server_new.exe (
  echo [错误] 找不到 bin\server_new.exe，无法切换。
  echo.
  pause
  exit /b 1
)

echo [1/3] 停止当前服务（若在运行）...
for /f "tokens=5" %%a in ('netstat -ano ^| findstr ":8000" ^| findstr "LISTENING"') do (
  echo       停止 PID %%a
  taskkill /PID %%a /F >nul 2>nul
)
timeout /t 2 /nobreak >nul

echo [2/3] 替换 server.exe...
copy /Y bin\server.exe bin\server.exe.bak-prev >nul 2>&1
copy /Y bin\server_new.exe bin\server.exe >nul 2>&1
if errorlevel 1 (
  echo [错误] 替换失败，可能被占用。请确认所有窗口的服务都已停止后重试。
  echo.
  pause
  exit /b 1
)
del bin\server_new.exe >nul 2>&1
echo       完成（旧版备份为 server.exe.bak-prev）

echo [3/3] 提示：请用你平时的启动方式重新启动服务。
echo       - 单窗口模式：双击 start-services.bat
echo       - 或手动运行 bin\server.exe -config configs\config.test.yaml
echo.
echo 重启后，管理台「运行日志」里每轮对话末尾会有一行绿色 [耗时] 本轮汇总。
echo.
pause
exit /b 0
