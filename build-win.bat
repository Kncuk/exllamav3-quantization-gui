@echo off
setlocal
cd /d "%~dp0"

if not exist dist mkdir dist

echo Building EXL3 Quantizer for Windows 11 (amd64)...
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
go build -trimpath -tags desktop,production -ldflags "-s -w -H=windowsgui" -o dist\exl3-quantizer.exe .
if %ERRORLEVEL% NEQ 0 (
    echo Build failed! Make sure Go 1.26+ is installed and on PATH.
    pause
    exit /b 1
)

echo.
echo Build succeeded: %~dp0dist\exl3-quantizer.exe
pause
