package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// playersShortcuts is a shortcuts file as Steam writes it, built byte by byte: text fields, number fields (appid, LastPlayTime)
// and a nested tags map.
func playersShortcuts() []byte {
	var b bytes.Buffer
	key := func(kind byte, k string) { b.WriteByte(kind); b.WriteString(k); b.WriteByte(0) }
	str := func(k, v string) { key(1, k); b.WriteString(v); b.WriteByte(0) }
	num := func(k string, v uint32) {
		key(2, k)
		b.Write([]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
	}
	key(0, "shortcuts")
	key(0, "0")
	num("appid", 0x8badf00d)
	str("AppName", "Some Game")
	str("Exe", `"C:\Games\x.exe"`)
	num("LastPlayTime", 1765400000)
	key(0, "tags")
	str("0", "favorite")
	str("1", "Racing")
	b.WriteByte(8) // tags
	b.WriteByte(8) // entry 0
	b.WriteByte(8) // shortcuts
	b.WriteByte(8) // file
	return b.Bytes()
}

func TestShortcutsFileWithNumbersAndTagsKeepsThePlayersEntry(t *testing.T) {
	fixture := playersShortcuts()
	root, err := parseVDF(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(writeVDF(root), fixture) {
		t.Fatal("parse and write did not give the same bytes back")
	}
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	os.WriteFile(filepath.Join(cfg, shortcutsFile), fixture, 0o644)
	if res, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err != nil || !res.Added {
		t.Fatalf("%v %+v", err, res)
	}
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	after, err := parseVDF(b)
	if err != nil {
		t.Fatal(err)
	}
	_, before := shortcutList(root)
	if _, list := shortcutList(after); len(list) != 2 || !bytes.Equal(writeVDF(list[:1]), writeVDF(before)) {
		t.Fatal("the player's entry with its numbers and tags changed")
	}
}

// TestShortcutsFileNotUnderstoodIsLeftAlone: a cut-off file or one with a type this program does not know is refused by every
// writer, stays byte for byte the same, and no backup or new file is left beside it.
func TestShortcutsFileNotUnderstoodIsLeftAlone(t *testing.T) {
	good := playersShortcuts()
	unknown := bytes.Replace(good, []byte("\x02LastPlayTime\x00"), []byte("\x07LastPlayTime\x00"), 1)
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	for name, bad := range map[string][]byte{"truncated": good[:len(good)-3], "cut in a number": good[:bytes.Index(good, []byte("LastPlayTime"))+14],
		"unknown type": unknown} {
		cfg := steamCfg(t, "123")
		file := filepath.Join(cfg, shortcutsFile)
		os.WriteFile(file, bad, 0o644)
		if _, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err == nil {
			t.Errorf("%s: add took the file", name)
		}
		if _, err := PruneSteamShortcuts(cfg); err == nil {
			t.Errorf("%s: prune took the file", name)
		}
		if b, _ := os.ReadFile(file); !bytes.Equal(b, bad) {
			t.Errorf("%s: the file changed", name)
		}
		if ents, _ := os.ReadDir(cfg); len(ents) != 1 {
			t.Errorf("%s: %d files left in the config folder, want only the shortcuts file", name, len(ents))
		}
	}
}

// TestSavedFlagGoesAfterCommand: with %command% in the player's options the flag must follow it, or Steam hands it to the wrapper.
func TestSavedFlagGoesAfterCommand(t *testing.T) {
	for opts, want := range map[string]string{
		"":                           savedFlag,
		"-windowed":                  savedFlag + " -windowed",
		"%command%":                  "%command% " + savedFlag,
		"WRAP=1 %command% -windowed": "WRAP=1 %command% " + savedFlag + " -windowed",
		"gamemoderun %COMMAND%":      "gamemoderun %COMMAND% " + savedFlag,
	} {
		if got := withSavedFlag(opts); got != want || !hasSavedFlag(got) {
			t.Errorf("%q -> %q, want %q", opts, got, want)
		}
	}
}
