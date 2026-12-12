//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

// Typing the Legacy download line into Steam's console for the player: the line is on the clipboard and
// steam://open/console has opened the console, so this presses Ctrl+V and Enter. It presses nothing unless the window in front is
// Steam's main window: its title is exactly "Steam" (the sign-in window's is not) and its program lives in Steam's own folder. So
// the line can never land in another program, or in Steam's sign-in boxes.

var (
	pGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	pGetWindowThreadPID  = user32.NewProc("GetWindowThreadProcessId")
	pSendInput           = user32.NewProc("SendInput")
	pOpenProcess         = kernel32.NewProc("OpenProcess")
	pQueryImageName      = kernel32.NewProc("QueryFullProcessImageNameW")
	pCloseHandle         = kernel32.NewProc("CloseHandle")
)

// keyInput is Windows' INPUT structure for one key (40 bytes on 64-bit Windows, the only build of this program).
type keyInput struct {
	Type  uint32
	_     uint32
	Vk    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
	_     [8]byte
}

// steamInFront says whether the window in front is Steam's main window.
func steamInFront(steam string) bool {
	hwnd, _, _ := pGetForegroundWindow.Call()
	if hwnd == 0 || steam == "" {
		return false
	}
	var title [64]uint16
	pGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	if syscall.UTF16ToString(title[:]) != "Steam" {
		return false
	}
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	h, _, _ := pOpenProcess.Call(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer pCloseHandle.Call(h)
	var image [1024]uint16
	n := uint32(len(image))
	if r, _, _ := pQueryImageName.Call(h, 0, uintptr(unsafe.Pointer(&image[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return false
	}
	return inside(steam, syscall.UTF16ToString(image[:n]))
}

// pasteIntoSteam presses Ctrl+V and Enter in Steam's main window when it is the window in front, after a moment for the console
// page to show. false = Steam is not in front (nothing was pressed); the caller tries again or the player pastes by hand.
func pasteIntoSteam(steam string) bool {
	if !steamInFront(steam) {
		return false
	}
	time.Sleep(1500 * time.Millisecond)
	if !steamInFront(steam) {
		return false
	}
	const vkControl, vkV, vkReturn, keyUp = 0x11, 0x56, 0x0D, 0x0002
	key := func(vk uint16, flags uint32) keyInput {
		return keyInput{Type: 1 /* INPUT_KEYBOARD */, Vk: vk, Flags: flags}
	}
	send := func(in ...keyInput) bool {
		r, _, _ := pSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
		return int(r) == len(in)
	}
	if !send(key(vkControl, 0), key(vkV, 0), key(vkV, keyUp), key(vkControl, keyUp)) {
		return false
	}
	time.Sleep(300 * time.Millisecond)
	send(key(vkReturn, 0), key(vkReturn, keyUp))
	return true // the line is pasted: never paste it twice (the window says to press Enter if the download does not start)
}
