@echo off
cd /d "%~dp0"
chcp 936 >nul

rem 音源服务：给 music_play 提供搜索/直链/歌词，主服务通过 8010 调用。
rem 不启动它，点歌一定失败（日志会是「音源服务暂不可达 / music_play 调用失败」）。

where node >nul 2>nul
if errorlevel 1 (
  echo [错误] 未找到 node。音源服务需要 Node.js 18 以上，请安装后重试。
  pause
  exit /b 1
)

if not exist music-source\server.mjs (
  echo [错误] 缺少 music-source\server.mjs
  pause
  exit /b 1
)

if not exist music-source\node_modules (
  echo [准备] 首次运行，安装音源依赖（约 10 秒）...
  pushd music-source
  call npm install --no-audit --no-fund
  popd
  if not exist music-source\node_modules (
    echo [错误] 依赖安装失败，请在 music-source 目录手动执行 npm install
    pause
    exit /b 1
  )
)

set "TAKEN="
for /f "tokens=5" %%p in ('netstat -ano ^| findstr /R /C:":8010 .*LISTENING"') do set "TAKEN=%%p"
if defined TAKEN (
  echo [提示] 端口 8010 已被 PID %TAKEN% 占用，多半是音源服务已在运行。
  echo        本窗口退出，不影响已有实例。
  exit /b 0
)

rem 音源要访问网易云，代理会拦成 403，这里清掉
set "HTTP_PROXY="
set "HTTPS_PROXY="
set "http_proxy="
set "https_proxy="

rem ===== 可选：外部 LX 音源（能拿到网易云匿名接口不给的版权曲直链）=====
rem 音源地址/Key 不写在这里，统一放 xiaozhi-server\.env 的 MUSIC_LX_* 三项，
rem server.mjs 启动时会自动读取，避免 Key 进入版本库。

echo [音源] 监听 8010（聆澜音源优先，网易云官方兜底）
cd /d "%~dp0music-source"
node server.mjs
echo.
echo [音源] 服务已退出。按任意键关闭窗口。
pause
