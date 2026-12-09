//go:build !windows

package main

import "os/exec"

func hideOwnConsole()          {}
func hideWindow(cmd *exec.Cmd) {}
