@echo off
cd /d "%~dp0"
echo 停止小智后台服务（按端口结束进程）...
echo.
call :kill 8000
call :kill 8001
call :kill 8002
echo.
echo 完成。端口应已释放。
pause
exit /b

:kill
set "found="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":%~1 .*LISTENING"') do set "found=%%p"
if defined found (
  echo   端口 %~1 -^> 结束 PID %found%
  taskkill /PID %found% /F >nul 2>nul
) else (
  echo   端口 %~1 -^> 无监听进程
)
exit /b
