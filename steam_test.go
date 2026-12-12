//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestSteamPidReusedByAnotherProgram: the pid Steam left in the registry now belongs to another program, so Steam is not running.
func TestSteamPidReusedByAnotherProgram(t *testing.T) {
	steam := `C:\Program Files (x86)\Steam`
	self := processAlive(uint32(os.Getpid())) // this test program stands in for whatever got the old id
	if !self.alive || self.image == "" {
		t.Fatalf("this process: %+v", self)
	}
	last := uint32(0)
	if stillRunning(uint32(os.Getpid()), &last, func(uint32) bool { return isSteamProcess(self) }) || last != 0 {
		t.Fatal("another program with Steam's old id counted as Steam")
	}
	for image, want := range map[string]bool{steam + `\steam.exe`: true, steam + `\STEAM.EXE`: true, `D:\Steam\steam.exe`: true, // Steam behind a junction or subst drive reports its real folder
		steam + `\bin\steamwebhelper.exe`: false} {
		if got := isSteamProcess(procInfo{alive: true, image: image}); got != want {
			t.Errorf("%s: %v, want %v", image, got, want)
		}
	}
	if isSteamProcess(procInfo{}) {
		t.Error("an ended process counted as Steam")
	}
}

// TestOnlySteamsOwnWindowsAreCovered: the program puts its window over Steam's, never over a game or another program.
func TestOnlySteamsOwnWindowsAreCovered(t *testing.T) {
	steam := `C:\Program Files (x86)\Steam`
	for image, want := range map[string]bool{steam + `\Steam.exe`: true, steam + `\bin\cef\cef.win64\steamwebhelper.exe`: true,
		steam + `\steamapps\common\Portal\portal.exe`: false, `C:\Windows\explorer.exe`: false, "": false} {
		if got := drawsSteam(image); got != want {
			t.Errorf("%q: %v, want %v", image, got, want)
		}
	}
}

// TestProcessAliveCantTell: when Windows will not say (access denied, no program name), Steam counts as running; only "no such
// process" counts as gone.
func TestProcessAliveCantTell(t *testing.T) {
	if openSaysGone(syscall.ERROR_ACCESS_DENIED) || !openSaysGone(syscall.Errno(87)) {
		t.Fatal("OpenProcess errors read the wrong way")
	}
	if !isSteamProcess(procInfo{alive: true}) {
		t.Fatal("a live process Windows does not name counted as not Steam")
	}
	if p := processAlive(0xFFFFFFF0); p.alive { // no process has this id
		t.Fatalf("a missing process counted as alive: %+v", p)
	}
}

// TestPruneKeepsEntriesOnAMissingDrive: an entry on an unplugged drive stays; one whose folder is gone on a present drive goes.
func TestPruneKeepsEntriesOnAMissingDrive(t *testing.T) {
	missing := ""
	for c := 'Z'; c >= 'D' && missing == ""; c-- {
		if _, err := os.Stat(string(c) + `:\`); err != nil {
			missing = string(c) + ":"
		}
	}
	if missing == "" {
		t.Skip("every drive letter is in use")
	}
	s := func(k, v string) vdfKV { return vdfKV{key: k, kind: 1, str: v} }
	entry := func(key, exe string) vdfKV {
		return vdfKV{key: key, kind: 0, kids: []vdfKV{s("AppName", steamAppName), s("Exe", `"`+exe+`"`)}}
	}
	exeName := filepath.Base(gameExeRel)
	onMissing := filepath.Join(missing+`\`, "Games", copyName, exeName)
	gone := filepath.Join(t.TempDir(), "deleted", exeName)
	cfg := steamCfg(t, "123")
	os.WriteFile(filepath.Join(cfg, shortcutsFile), writeVDF([]vdfKV{{key: "shortcuts", kind: 0,
		kids: []vdfKV{entry("0", onMissing), entry("1", gone)}}}), 0o644)
	r, err := PruneSteamShortcuts(cfg)
	if err != nil || r.Removed != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	root, _ := parseVDF(b)
	if _, list := shortcutList(root); len(list) != 1 || entryExe(list[0]) != onMissing {
		t.Fatalf("after prune: %d entries", len(list))
	}
}
