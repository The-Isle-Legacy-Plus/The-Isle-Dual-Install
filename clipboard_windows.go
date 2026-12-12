//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
)

// copyToClipboard puts text on the clipboard (Windows clipboard calls; no other program is started).
func copyToClipboard(text string) error {
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	if r, _, e := user32.NewProc("OpenClipboard").Call(0); r == 0 {
		return e
	}
	defer user32.NewProc("CloseClipboard").Call()
	user32.NewProc("EmptyClipboard").Call()
	size := uintptr(len(u) * 2)
	h, _, e := kernel32.NewProc("GlobalAlloc").Call(0x0002, size) // GMEM_MOVEABLE
	if h == 0 {
		return e
	}
	p, _, e := kernel32.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return e
	}
	kernel32.NewProc("RtlMoveMemory").Call(p, uintptr(unsafe.Pointer(&u[0])), size)
	kernel32.NewProc("GlobalUnlock").Call(h)
	if r, _, e := user32.NewProc("SetClipboardData").Call(13, h); r == 0 { // CF_UNICODETEXT
		return e
	}
	return nil
}
