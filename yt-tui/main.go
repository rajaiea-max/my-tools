package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// startMode can be set at build time: go build -ldflags "-X main.startMode=gui"
var startMode = "tui"

func wantGUI() bool {
	for _, a := range os.Args[1:] {
		switch strings.ToLower(a) {
		case "--gui", "-gui", "-g", "gui":
			return true
		case "--tui", "-tui", "tui":
			return false
		}
	}
	if startMode == "gui" {
		return true
	}
	// Renaming/copying the exe to something like "yt-gui.exe" opens the window directly.
	name := strings.ToLower(filepath.Base(os.Args[0]))
	return strings.Contains(name, "gui")
}

func main() {
	if wantGUI() {
		hideOwnConsole()
		if err := runGUI(); err != nil {
			fmt.Fprintf(os.Stderr, "Error running yt-tui GUI: %v\n", err)
			os.Exit(1)
		}
		return
	}

	p := tea.NewProgram(initialModel(), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error running yt-tui: %v\n", err)
		os.Exit(1)
	}
}
