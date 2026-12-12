//go:build !windows

package main

import (
	"errors"
	"os"
)

// freeBytes is only known on Windows; elsewhere the free-space check is skipped.
func freeBytes(dir string) (int64, error) { return 0, errors.New("free space is only read on Windows") }

// fileSystem is only known on Windows; elsewhere the file-system check is skipped.
func fileSystem(dir string) (string, error) {
	return "", errors.New("the file system is only read on Windows")
}

// localAppData is Windows' local app data folder; elsewhere only the variable can say.
func localAppData() string { return os.Getenv("LOCALAPPDATA") }
