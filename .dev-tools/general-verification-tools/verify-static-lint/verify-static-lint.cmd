@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-static-lint -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
