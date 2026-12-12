//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

// openLink hands a link to Windows, which passes it to the program registered for it (Steam), or opens Steam's own program with
// args. It only ever gets links built by steamURL and the command of startDepot.
func openLink(u, args string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	link, err := syscall.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	params, err := syscall.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(params)), 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows could not open Steam (is it installed?)")
	}
	return nil
}
