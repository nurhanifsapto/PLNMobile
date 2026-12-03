@echo off
cd /d "%~dp0"
set "PLN_PYTHON=%USERPROFILE%\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe"
if not exist "%PLN_PYTHON%" set "PLN_PYTHON=python.exe"
"%PLN_PYTHON%" "%~dp0tools\import_session.py"
pause
