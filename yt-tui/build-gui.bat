@echo off
REM Builds yt-tui.exe (terminal UI) and yt-gui.exe (window GUI)
go build -o yt-tui.exe .
go build -o yt-gui.exe .
echo.
echo Done: yt-gui.exe = GUI window,  yt-tui.exe = terminal UI
pause
