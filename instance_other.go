//go:build !windows

package main

// oneInstance: other systems run the setup only in a terminal, where a second copy is seen at once.
func oneInstance() bool { return true }

func alreadyOpen(bool) {}
