//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

// freeBytes returns the free space of the drive that holds dir (a read only question to Windows).
func freeBytes(dir string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(withSlash(dir))
	if err != nil {
		return 0, err
	}
	var avail, total, free uint64
	r, _, e := kernel32.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
	if r == 0 {
		return 0, e
	}
	return int64(avail), nil
}

// withSlash ends a folder path with a backslash: a network share (\\server\share\) is only understood with one.
func withSlash(dir string) string {
	if strings.HasSuffix(dir, `\`) {
		return dir
	}
	return dir + `\`
}

// fileSystem names the file system of the volume that holds dir ("NTFS", "FAT32", "exFAT", ...; a read only question to Windows).
func fileSystem(dir string) (string, error) {
	p, err := syscall.UTF16PtrFromString(withSlash(dir))
	if err != nil {
		return "", err
	}
	var root [syscall.MAX_PATH + 1]uint16
	if r, _, e := kernel32.NewProc("GetVolumePathNameW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&root[0])), uintptr(len(root))); r == 0 {
		return "", e
	}
	var name [syscall.MAX_PATH + 1]uint16
	if r, _, e := kernel32.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(&root[0])), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name))); r == 0 {
		return "", e
	}
	return syscall.UTF16ToString(name[:]), nil
}

// folderLocalAppData is Windows' known folder for programs' local data (...\AppData\Local).
var folderLocalAppData = comGUID{0xF1B32785, 0x6FBA, 0x4FCF, [8]byte{0x9D, 0x55, 0x7B, 0x8E, 0x7F, 0x15, 0x70, 0x91}}

// localAppData is the player's local app data folder as Windows names it ("" when it cannot be found). Windows' own answer, not
// the LOCALAPPDATA variable, which a program started from elsewhere may have changed.
func localAppData() string {
	var path *uint16
	r, _, _ := shell32.NewProc("SHGetKnownFolderPath").Call(uintptr(unsafe.Pointer(&folderLocalAppData)), 0, 0, uintptr(unsafe.Pointer(&path)))
	if int32(r) < 0 || path == nil {
		return ""
	}
	defer ole32.NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(path)))
	n := 0
	for n < 32768 && *(*uint16)(unsafe.Add(unsafe.Pointer(path), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(path, n))
}
