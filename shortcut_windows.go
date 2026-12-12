//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// Shortcuts (.lnk files) are made by Windows' own shell object (IShellLink), the way every installer makes them: this program
// only tells it the target, the folder and the icon, and Windows writes the file. It is called only when the player clicks
// the button for it (setup.go), and only for a folder they can see: their desktop.

var (
	ole32   = syscall.NewLazyDLL("ole32.dll")
	shell32 = syscall.NewLazyDLL("shell32.dll")
)

type comGUID struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

var (
	clsidShellLink = comGUID{0x00021401, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW  = comGUID{0x000214F9, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile = comGUID{0x0000010B, 0, 0, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	folderDesktop  = comGUID{0xB4BFCC3A, 0xDB2C, 0x424C, [8]byte{0xB0, 0x29, 0x7F, 0xE9, 0x9A, 0x87, 0xC6, 0x41}}
)

// vcall calls method idx of a COM object (its table of functions is the first word of the object).
func vcall(obj uintptr, idx int, args ...uintptr) uintptr {
	table := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&obj)))
	slot := table + uintptr(idx)*unsafe.Sizeof(uintptr(0))
	fn := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&slot)))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func wstr(s string) (uintptr, *uint16, error) {
	p, err := syscall.UTF16PtrFromString(s)
	return uintptr(unsafe.Pointer(p)), p, err
}

// makeShortcut writes lnk (a .lnk path) pointing at target.
func makeShortcut(lnk, target, args, workDir, icon, desc string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2); int32(r) < 0 { // COINIT_APARTMENTTHREADED
		return fmt.Errorf("Windows refused to start its shortcut service (%#x)", uint32(r))
	}
	defer ole32.NewProc("CoUninitialize").Call()

	var link uintptr
	r, _, _ := ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, /* CLSCTX_INPROC_SERVER */
		uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&link)))
	if int32(r) < 0 || link == 0 {
		return fmt.Errorf("Windows could not make a shortcut object (%#x)", uint32(r))
	}
	defer vcall(link, 2) // Release
	var keep []*uint16
	set := func(idx int, s string, extra ...uintptr) error {
		p, k, err := wstr(s)
		if err != nil {
			return err
		}
		keep = append(keep, k)
		if h := vcall(link, idx, append([]uintptr{p}, extra...)...); int32(h) < 0 {
			return fmt.Errorf("Windows refused part of the shortcut (%#x)", uint32(h))
		}
		return nil
	}
	if err := set(20, target); err != nil { // SetPath
		return err
	}
	if args != "" {
		if err := set(11, args); err != nil { // SetArguments
			return err
		}
	}
	if workDir != "" {
		if err := set(9, workDir); err != nil { // SetWorkingDirectory
			return err
		}
	}
	if desc != "" {
		if err := set(7, desc); err != nil { // SetDescription
			return err
		}
	}
	if icon != "" {
		if err := set(17, icon, 0); err != nil { // SetIconLocation(path, index)
			return err
		}
	}
	var file uintptr
	if h := vcall(link, 0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&file))); int32(h) < 0 || file == 0 { // QueryInterface
		return errors.New("Windows cannot save this shortcut")
	}
	defer vcall(file, 2)
	p, k, err := wstr(lnk)
	if err != nil {
		return err
	}
	keep = append(keep, k)
	if h := vcall(file, 6, p, 1); int32(h) < 0 { // IPersistFile::Save
		return fmt.Errorf("Windows could not save the shortcut (%#x)", uint32(h))
	}
	runtime.KeepAlive(keep)
	return nil
}

// desktopDir is the player's desktop folder as Windows names it ("" when it cannot be found).
func desktopDir() string {
	var path *uint16
	r, _, _ := shell32.NewProc("SHGetKnownFolderPath").Call(uintptr(unsafe.Pointer(&folderDesktop)), 0, 0, uintptr(unsafe.Pointer(&path)))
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
