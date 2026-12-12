//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	pGetVolumePathName = kernel32.NewProc("GetVolumePathNameW")
	pGetVolumeGUIDName = kernel32.NewProc("GetVolumeNameForVolumeMountPointW")
)

// volumeID names the volume that holds p: its volume GUID path when Windows gives one, else the root it is mounted at. A
// folder under a mount point is on the mounted drive, not on the drive letter in front of it. When Windows cannot tell, it
// falls back to the drive letter; two names for one volume (a subst drive) only cost a copy instead of a rename.
func volumeID(p string) string {
	dir, err := syscall.UTF16PtrFromString(existingDir(p))
	if err != nil {
		return filepath.VolumeName(p)
	}
	root := make([]uint16, syscall.MAX_PATH+1)
	if r, _, _ := pGetVolumePathName.Call(uintptr(unsafe.Pointer(dir)), uintptr(unsafe.Pointer(&root[0])), uintptr(len(root))); r == 0 {
		return filepath.VolumeName(p)
	}
	guid := make([]uint16, 64)
	if r, _, _ := pGetVolumeGUIDName.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&guid[0])), uintptr(len(guid))); r != 0 {
		return syscall.UTF16ToString(guid)
	}
	return syscall.UTF16ToString(root)
}
