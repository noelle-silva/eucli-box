@echo off
setlocal
set "SCRIPT_DIR=%~dp0"
for %%I in ("%SCRIPT_DIR%..\..\..") do set "REPO_ROOT=%%~fI"
go -C "%REPO_ROOT%\.dev-tools" run ./general-verification-tools/verify-isolation -root "%REPO_ROOT%" %*
exit /b %ERRORLEVEL%
