@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-provider-plugins -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
