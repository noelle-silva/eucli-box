@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-release-preflight -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
