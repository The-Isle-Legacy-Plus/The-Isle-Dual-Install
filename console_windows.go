//go:build windows

package main

import (
	"os"
	"syscall"
)

// The shipped program is a Windows GUI program (no console window flashes up when a player starts it). A player who runs it
// from a terminal with --help, --survey or --console still wants text, so those commands use the
// terminal that started it (or the file or pipe their output is redirected to). This reads nothing from the PC and starts nothing.

// hasConsole reports whether this program has a console window of its own (a developer build, or a terminal attached).
func hasConsole() bool {
	h, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	return h != 0
}

// validHandle reports whether a standard handle points at something (a console, a file or a pipe).
func validHandle(h syscall.Handle) bool {
	if h == 0 || h == syscall.InvalidHandle {
		return false
	}
	t, err := syscall.GetFileType(h)
	return err == nil && t != 0 // 0 = FILE_TYPE_UNKNOWN
}

// attachConsole joins the terminal that started this program, if there is one, and points the standard streams at it. Output
// that was redirected to a file or a pipe stays where it was sent.
func attachConsole() {
	if hasConsole() || validHandle(syscall.Stdout) {
		return
	}
	if r, _, _ := kernel32.NewProc("AttachConsole").Call(^uintptr(0)); r == 0 { // ATTACH_PARENT_PROCESS
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
	if f, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
		os.Stdin = f
	}
}
