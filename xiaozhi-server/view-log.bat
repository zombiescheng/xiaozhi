@echo off
cd /d "%~dp0"
echo Watching logs\server.log ... (press Ctrl+C to stop)
echo.
powershell.exe -NoProfile -Command "Get-Content -LiteralPath 'logs\server.log' -Encoding UTF8 -Wait -Tail 30"
