//go:build !windows

package main

import "errors"

func makeShortcut(lnk, target, args, workDir, icon, desc string) error {
	return errors.New("shortcuts are only made on Windows")
}

func desktopDir() string { return "" }
