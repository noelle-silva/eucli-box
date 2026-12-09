@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-tool-plugin-update -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
