@echo off
chcp 65001 >nul
cd /d "%~dp0"
echo 正在启动 M3 音源 HTTP 服务（端口 8010）...
echo 源脚本: ..\..\poc-music-source\my-source.js
node server.mjs
pause
