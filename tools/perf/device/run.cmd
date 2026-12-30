@echo off
setlocal
cd /d "%~dp0"
device-test.exe %*
set "rc=%errorlevel%"
pause
exit /b %rc%
