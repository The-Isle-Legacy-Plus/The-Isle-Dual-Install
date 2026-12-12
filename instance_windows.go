//go:build windows

package main

import "syscall"

// alreadyOpenText is what a second start of the setup says before it closes.
const alreadyOpenText = "The Isle Dual Install is already open in another window."

var instanceLock uintptr // held until the program ends; Windows lets go of it then

// oneInstance takes this session's lock of the setup and reports false when another copy of the program already holds it.
func oneInstance() bool {
	var err error
	withStr(`Local\TheIsleDualInstall`, func(name uintptr) {
		instanceLock, _, err = kernel32.NewProc("CreateMutexW").Call(0, 0, name)
	})
	return firstInstance(instanceLock, err)
}

// firstInstance reads CreateMutexW's answer. A lock that exists, or one Windows will not give (no handle, access denied: another
// user's copy), counts as already open: two setups at once would write the same files.
func firstInstance(h uintptr, err error) bool {
	return h != 0 && err != syscall.Errno(183) /* ERROR_ALREADY_EXISTS */ && err != syscall.Errno(5) /* ERROR_ACCESS_DENIED */
}

// alreadyOpen tells the player the setup is already open: in the terminal, or in a small Windows message box.
func alreadyOpen(console bool) {
	if console {
		attachConsole()
		say(alreadyOpenText)
		return
	}
	withStr(alreadyOpenText, func(text uintptr) {
		withStr(appName, func(title uintptr) {
			user32.NewProc("MessageBoxW").Call(0, text, title, 0x40 /* MB_ICONINFORMATION */)
		})
	})
}
