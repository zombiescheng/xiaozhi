@echo off
chcp 65001 >nul
cd /d "%~dp0"
echo ============================================
echo   小智音乐固件网页烧录器
echo ============================================
echo.
echo 正在启动本地服务器，请稍候...
echo.

where python >nul 2>nul
if %errorlevel%==0 (
    start "" http://localhost:8765/music-firmware-flasher.html
    python -m http.server 8765
    goto :end
)

where py >nul 2>nul
if %errorlevel%==0 (
    start "" http://localhost:8765/music-firmware-flasher.html
    py -m http.server 8765
    goto :end
)

echo [错误] 未找到 Python，请先安装 Python 3。
echo 也可以手动在本目录运行：python -m http.server 8765
pause

:end
