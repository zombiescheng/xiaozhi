@echo off
cd /d "%~dp0"
if not exist logs mkdir logs

rem 从 .env 加载本地密钥等环境变量（.env 已 gitignore，不入库）
if exist .env (
  for /f "usebackq eol=# tokens=1,* delims==" %%a in (".env") do set "%%a=%%b"
)

echo Starting ASR service (port 8001)...
start "xiaozhi-asr-8001" cmd /c "set ASR_ENGINE=sherpa& set ASR_MODEL_DIR=./models/sensevoice& set ASR_TOKENS=./models/sensevoice/tokens.txt& set ASR_LISTEN=127.0.0.1& set ASR_PORT=8001& python python/sherpa_asr_server.py > logs\asr.log 2>&1"

echo Starting TTS service (port 8002)...
start "xiaozhi-tts-8002" cmd /c "set TTS_VOICE=zh-CN-XiaoxiaoNeural& set TTS_LISTEN=127.0.0.1& set TTS_PORT=8002& python python/tts_http_server.py > logs\tts.log 2>&1"

echo Starting Go server (port 8000)...
start "xiaozhi-server-8000" cmd /c "set HTTP_PROXY=& set HTTPS_PROXY=& set http_proxy=& set https_proxy=& set ALL_PROXY=& set all_proxy=& bin\server.exe -config configs\config.test.yaml > logs\server.log 2>&1"

echo.
echo All three services started.
echo Logs: logs\server.log  logs\asr.log  logs\tts.log
echo Close each service window to stop that service.
timeout /t 3 >nul
