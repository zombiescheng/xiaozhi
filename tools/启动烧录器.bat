@echo off
cd /d "%~dp0"
echo ============================================
echo   小智音乐固件网页烧录器
echo ============================================
echo.
echo 正在启动本地服务器，浏览器随后会自动打开。
echo 烧录必须在 localhost 下进行（Web Serial 要求），直接双击 HTML 打不开串口。
echo.
echo 用完请按 Ctrl+C 结束，或直接关闭本窗口。
echo.

where python >nul 2>nul
if %errorlevel%==0 (
    start "" http://localhost:8765/music-firmware-flasher.html
    python -m http.server 8765
) else (
    where py >nul 2>nul
    if %errorlevel%==0 (
        start "" http://localhost:8765/music-firmware-flasher.html
        py -m http.server 8765
    ) else (
        echo [错误] 未找到 Python，请先安装 Python 3。
        echo 也可以手动在本目录运行：python -m http.server 8765
        pause
    )
)
