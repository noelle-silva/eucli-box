@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-background-access -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
