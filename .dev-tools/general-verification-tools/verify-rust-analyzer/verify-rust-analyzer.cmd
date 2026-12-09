@echo off
setlocal EnableExtensions
go -C "%~dp0..\.." run ./general-verification-tools/verify-rust-analyzer -root "%~dp0..\..\.." %*
exit /b %ERRORLEVEL%
