@echo off
rem Runs the app on Windows against .\sandbox, standing in for the device.
rem Extra arguments are passed through, e.g.  scripts\run.cmd --pin 123456
cd /d "%~dp0.."
go run ./cmd/filetransfer --platform desktop --root sandbox %*
