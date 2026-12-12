//go:build !windows

package main

// steamPath: this program is for Windows. Elsewhere it knows no Steam folder (the tests still run).
func steamPath() string { return "" }

// steamRunning: elsewhere there is no Steam this program knows, so treat it as running: nothing of Steam's is touched.
func steamRunning() bool { return true }

// pasteIntoSteam: nothing is typed anywhere but on Windows.
func pasteIntoSteam(string) bool { return false }
