@echo off
rem Builds Dealz with your local Go and runs it. Settings come from .env next to this file.
cd /d "%~dp0"
where go >nul 2>nul || (echo Go is not installed. Get it from https://go.dev/dl/ & pause & exit /b 1)
if not exist .env if exist .env.example (copy .env.example .env >nul & echo Created .env from .env.example. Add your Telegram values to it.)
echo Building...
go build -o dealz.exe ./cmd/dealz || (echo Build failed. & pause & exit /b 1)
echo Starting Dealz. Open http://127.0.0.1:8080 unless LISTEN in .env says otherwise. Press Ctrl+C to stop.
"%~dp0dealz.exe"
pause
