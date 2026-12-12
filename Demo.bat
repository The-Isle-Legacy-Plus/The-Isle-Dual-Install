@echo off
rem The program's real windows on made-up folders and a pretend Steam: nothing on this PC is changed (demo_windows_test.go).
rem Needs dist\dualinstall.test.exe: in this folder, go test -c -o dist/dualinstall.test.exe .
cd /d "%~dp0"
set DUALINSTALL_DEMO=1
start "Dual Install demo" /min "%~dp0dist\dualinstall.test.exe" -test.run "^TestDemo$" -test.timeout 0
