@echo off
cd /d "%~dp0"
echo 停止小智后台服务（按端口结束进程）...
echo.
set "FOUND="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8010 .*LISTENING"') do set "FOUND=%%p"
if defined FOUND (
  echo   端口 8010 -^> 结束 PID %FOUND%
  taskkill /PID %FOUND% /F >nul 2>nul
) else (
  echo   端口 8010 -^> 无监听进程
)
set "FOUND="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8000 .*LISTENING"') do set "FOUND=%%p"
if defined FOUND (
  echo   端口 8000 -^> 结束 PID %FOUND%
  taskkill /PID %FOUND% /F >nul 2>nul
) else (
  echo   端口 8000 -^> 无监听进程
)
set "FOUND="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8001 .*LISTENING"') do set "FOUND=%%p"
if defined FOUND (
  echo   端口 8001 -^> 结束 PID %FOUND%
  taskkill /PID %FOUND% /F >nul 2>nul
) else (
  echo   端口 8001 -^> 无监听进程
)
set "FOUND="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8002 .*LISTENING"') do set "FOUND=%%p"
if defined FOUND (
  echo   端口 8002 -^> 结束 PID %FOUND%
  taskkill /PID %FOUND% /F >nul 2>nul
) else (
  echo   端口 8002 -^> 无监听进程
)
echo.
echo 完成。端口应已释放。
pause
exit /b 0
