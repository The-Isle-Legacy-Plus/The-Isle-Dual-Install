//go:build !windows

package main

import "path/filepath"

// volumeID is the drive letter elsewhere; the program itself runs on Windows only.
func volumeID(p string) string { return filepath.VolumeName(p) }
