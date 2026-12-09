@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-command-execution-limit-protection -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
