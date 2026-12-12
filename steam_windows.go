//go:build windows

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// steamPath reads Steam's install folder from the registry (read only: HKEY_CURRENT_USER\Software\Valve\Steam,
// value SteamPath). It returns "" when Steam is not found.
func steamPath() string {
	key, err := syscall.UTF16PtrFromString(`Software\Valve\Steam`)
	if err != nil {
		return ""
	}
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, key, 0, syscall.KEY_READ, &h) != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString("SteamPath")
	var typ, n uint32
	if syscall.RegQueryValueEx(h, name, nil, &typ, nil, &n) != nil || typ != syscall.REG_SZ || n == 0 || n > 4096 {
		return ""
	}
	buf := make([]uint16, n/2+1)
	n = uint32(len(buf)) * 2
	if syscall.RegQueryValueEx(h, name, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	return filepath.FromSlash(syscall.UTF16ToString(buf))
}

// steamRunning says whether Steam is running now: Steam writes the id of its running process to HKEY_CURRENT_USER\Software\Valve\
// Steam\ActiveProcess (value pid, read only here); the id counts only while that process is alive and is a steam.exe
// (Windows gives the id of an ended process to new ones).
func steamRunning() bool {
	return stillRunning(steamRegPid(), &lastSteamPid, func(pid uint32) bool { return isSteamProcess(processAlive(pid)) })
}

// lastSteamPid is the Steam process this program last saw running. Steam sets its pid in the registry to 0 when it starts to close,
// seconds before its process is gone (about 6 s), and a Steam link opened in that gap goes to the closing Steam
// and is lost: Steam then never starts again. So Steam counts as running until the process last seen is gone.
var lastSteamPid uint32

func stillRunning(regPid uint32, last *uint32, alive func(pid uint32) bool) bool {
	pid := regPid
	if pid == 0 {
		pid = *last
	}
	if pid == 0 || !alive(pid) {
		*last = 0
		return false
	}
	*last = pid
	return true
}

func steamRegPid() uint32 {
	key, err := syscall.UTF16PtrFromString(`Software\Valve\Steam\ActiveProcess`)
	if err != nil {
		return 0
	}
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, key, 0, syscall.KEY_READ, &h) != nil {
		return 0
	}
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString("pid")
	var typ, n, pid uint32 = 0, 4, 0
	if syscall.RegQueryValueEx(h, name, nil, &typ, (*byte)(unsafe.Pointer(&pid)), &n) != nil || typ != syscall.REG_DWORD {
		return 0
	}
	return pid
}

var (
	pOpenProcess        = kernel32.NewProc("OpenProcess")
	pQueryImageName     = kernel32.NewProc("QueryFullProcessImageNameW")
	pCloseHandle        = kernel32.NewProc("CloseHandle")
	pGetExitCodeProcess = kernel32.NewProc("GetExitCodeProcess")

	pGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	pGetWindowThreadPID  = user32.NewProc("GetWindowThreadProcessId")
)

// procInfo is what Windows tells of a process: whether it may be alive, and its program ("" when Windows does not say).
type procInfo struct {
	alive bool
	image string
}

// processAlive asks Windows about the process pid. What Windows cannot tell counts as alive, so nothing of Steam's is touched.
func processAlive(pid uint32) procInfo {
	p, _, e := pOpenProcess.Call(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, 0, uintptr(pid))
	if p == 0 {
		return procInfo{alive: !openSaysGone(e)}
	}
	defer pCloseHandle.Call(p)
	var code uint32
	if r, _, _ := pGetExitCodeProcess.Call(p, uintptr(unsafe.Pointer(&code))); r == 0 {
		return procInfo{alive: true}
	}
	if code != 259 /* STILL_ACTIVE */ {
		return procInfo{}
	}
	var image [1024]uint16
	n := uint32(len(image))
	if r, _, _ := pQueryImageName.Call(p, 0, uintptr(unsafe.Pointer(&image[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return procInfo{alive: true}
	}
	return procInfo{alive: true, image: syscall.UTF16ToString(image[:n])}
}

// openSaysGone: OpenProcess fails with ERROR_INVALID_PARAMETER when no process has that id; any other failure (such as access
// denied) says nothing about it.
func openSaysGone(err error) bool { return err == syscall.Errno(87) }

// isSteamProcess: the process may be alive and, when Windows names its program, it is steam.exe. Only the name is compared: Steam
// behind a junction or a subst drive reports a different folder than the one in the registry.
func isSteamProcess(p procInfo) bool {
	if !p.alive || p.image == "" {
		return p.alive
	}
	return strings.EqualFold(filepath.Base(p.image), "steam.exe")
}

// steamInFront says whether the window in front is one of Steam's.
func steamInFront() bool {
	hwnd, _, _ := pGetForegroundWindow.Call()
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != 0 && drawsSteam(processAlive(pid).image)
}

// drawsSteam: Steam's windows belong to steam.exe or to steamwebhelper.exe; a game in Steam's folder is neither.
func drawsSteam(image string) bool {
	name := strings.ToLower(filepath.Base(image))
	return name == "steam.exe" || name == "steamwebhelper.exe"
}
