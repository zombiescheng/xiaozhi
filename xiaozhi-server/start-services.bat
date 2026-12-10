@echo off
cd /d "%~dp0"
chcp 936 >nul
if not exist logs mkdir logs

echo ============================================
echo   小智自建后台  一键启动
echo   ASR 8001 / TTS 8002 / 音源 8010 / Go 服务 8000
echo ============================================
echo.

rem 这里刻意不用 goto / call :label：cmd 在含中文的批处理里回跳时按字符而非
rem 字节重定位读指针，会从半行开始读、把中文片段当命令执行，然后整个脚本退出。
set "BUSY="

where python >nul 2>nul
if errorlevel 1 (
  echo [错误] 未找到 python，请确认 Python 已安装且在 PATH 中。
  set "BUSY=1"
)
if not exist bin\server.exe (
  echo [错误] 缺少 bin\server.exe，请先编译：
  echo        go build -o bin/server.exe ./cmd/server
  set "BUSY=1"
)
if defined BUSY (
  echo.
  pause
  exit /b 1
)

set "PORT_ASR="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8001 .*LISTENING"') do set "PORT_ASR=%%p"
if defined PORT_ASR (
  echo [占用] 端口 8001 ^(ASR^) 已被 PID %PORT_ASR% 占用
  set "BUSY=1"
)
set "PORT_TTS="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8002 .*LISTENING"') do set "PORT_TTS=%%p"
if defined PORT_TTS (
  echo [占用] 端口 8002 ^(TTS^) 已被 PID %PORT_TTS% 占用
  set "BUSY=1"
)
set "PORT_GO="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8000 .*LISTENING"') do set "PORT_GO=%%p"
if defined PORT_GO (
  echo [占用] 端口 8000 ^(主服务^) 已被 PID %PORT_GO% 占用
  set "BUSY=1"
)
set "PORT_MUSIC="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8010 .*LISTENING"') do set "PORT_MUSIC=%%p"
if defined PORT_MUSIC (
  echo [占用] 端口 8010 ^(音源^) 已被 PID %PORT_MUSIC% 占用
  set "BUSY=1"
)
if defined BUSY (
  echo.
  echo [提示] 上面的端口已被占用，多半是上次启动的服务还在跑。
  echo        关闭对应的 cmd 窗口，或双击 stop-services.bat 结束后再启动。
  echo.
  pause
  exit /b 1
)

echo [1/4] 启动音源（8010）...
start "小智-音源-8010" run-music.bat
timeout /t 2 /nobreak >nul
echo [2/4] 启动 ASR + VAD（8001）...
start "小智-ASR-8001" run-asr.bat
timeout /t 2 /nobreak >nul
echo [3/4] 启动 TTS（8002）...
start "小智-TTS-8002" run-tts.bat
timeout /t 2 /nobreak >nul
echo [4/4] 启动 Go 主服务（8000）...
start "小智-主服务-8000" run-server.bat

echo.
echo 等待服务就绪（约 14 秒）...
timeout /t 14 /nobreak >nul
echo.
echo ---------- 启动结果自检 ----------
set "CODE="
for /f "delims=" %%c in ('curl -s -o nul -m 6 -w "%%{http_code}" http://127.0.0.1:8001/healthz 2^>nul') do set "CODE=%%c"
if "%CODE%"=="200" (echo   [OK]   ASR + VAD  8001  HTTP 200) else (echo   [FAIL] ASR + VAD  8001  HTTP %CODE%)
set "CODE="
for /f "delims=" %%c in ('curl -s -o nul -m 6 -w "%%{http_code}" http://127.0.0.1:8002/healthz 2^>nul') do set "CODE=%%c"
if "%CODE%"=="200" (echo   [OK]   TTS        8002  HTTP 200) else (echo   [FAIL] TTS        8002  HTTP %CODE%)
set "CODE="
for /f "delims=" %%c in ('curl -s -o nul -m 6 -w "%%{http_code}" http://127.0.0.1:8010/healthz 2^>nul') do set "CODE=%%c"
if "%CODE%"=="200" (echo   [OK]   音源       8010  HTTP 200) else (echo   [FAIL] 音源       8010  HTTP %CODE%)
set "CODE="
for /f "delims=" %%c in ('curl -s -o nul -m 6 -w "%%{http_code}" http://127.0.0.1:8000/api/admin/overview 2^>nul') do set "CODE=%%c"
if "%CODE%"=="200" (echo   [OK]   Go 主服务  8000  HTTP 200) else (echo   [FAIL] Go 主服务  8000  HTTP %CODE%)
echo.
echo 四项都是 200 就表示启动成功（点歌还需要设备刷音乐固件）。
echo   管理台:  http://127.0.0.1:8000/
echo   运行日志: 管理台 -^> 运行日志
echo   设备 OTA: http://^<本机IP^>:8000/xiaozhi/ota/
echo.
echo 四个服务各自占一个窗口，关掉窗口即停该服务；也可运行 stop-services.bat。
echo.
pause
exit /b 0
