//go:build !windows

package main

// newWindowUI: there is no window on other systems; the console front end is used.
func newWindowUI() ui { return nil }
