@echo off
rem Builds the Docker image and starts Dealz in the background with Docker Compose.
rem The Telegram values are read from .env next to this file. Data lives in the dealz-data volume.
cd /d "%~dp0"
where docker >nul 2>nul || (echo Docker is not installed. Get Docker Desktop from https://www.docker.com/products/docker-desktop/ & pause & exit /b 1)
if not exist .env if exist .env.example (copy .env.example .env >nul & echo Created .env from .env.example. Add your Telegram values to it.)
docker compose up -d --build || (echo Docker build or start failed. Is Docker Desktop running? & pause & exit /b 1)
echo.
echo Dealz is running on http://127.0.0.1:8080
echo Stop it with: docker compose down
echo Showing logs, press Ctrl+C to stop watching (Dealz keeps running).
docker compose logs -f
