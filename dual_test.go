package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"go/parser"
	"go/token"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every test works in made-up folders under the test's temp folder: nothing reaches the real Steam, game or %LOCALAPPDATA%\TheIsle.
// The made-up game programs are a few bytes of text; no test starts a program.

func acf(installdir, branch string) string {
	beta := ""
	if branch != "public" {
		beta = "\t\t\"BetaKey\"\t\t\"" + branch + "\"\n"
	}
	return "\"AppState\"\n{\n\t\"appid\"\t\t\"376210\"\n\t\"StateFlags\"\t\t\"4\"\n\t\"installdir\"\t\t\"" + installdir + "\"\n\t\"buildid\"\t\t\"26990233\"\n" +
		"\t\"UserConfig\"\n\t{\n\t\t\"language\"\t\t\"english\"\n" + beta + "\t}\n}\n"
}

// writeFile writes one fixture file; a fixture that cannot be written fails the test instead of testing something else.
func writeFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The made-up game's main file and .sig stand in for the real ones.
var (
	fakePak = strings.Repeat("g", 3000-len(pakBytes(9))) + pakBytes(9)
	fakeSig = useMainPak([]byte(fakePak))
)

// useMainPak makes pak the main game file the program knows, and returns its .sig: a head and a checksum for each 64 KB.
func useMainPak(pak []byte) string {
	sig := []byte("head")
	for i := 0; i < len(pak); i += 64 << 10 {
		sig = binary.LittleEndian.AppendUint32(sig, crc32.ChecksumIEEE(pak[i:min(i+64<<10, len(pak))]))
	}
	h := sha256.Sum256(sig)
	mainPakBytes, mainSigSHA = int64(len(pak)), hex.EncodeToString(h[:])
	return string(sig)
}

// legacyTree writes a small Legacy game: the launcher, the game program, the main pak with its .sig and a mod in ~mods.
func legacyTree(t *testing.T, root string) {
	writeFiles(t, root, map[string]string{
		"TheIsle.exe": "launcher",
		"TheIsle/Binaries/Win64/TheIsleClient-Win64-Shipping.exe": "game program",
		"TheIsle/Content/Paks/TheIsle-WindowsClient.pak":          fakePak,
		"TheIsle/Content/Paks/TheIsle-WindowsClient.sig":          fakeSig,
		"TheIsle/Content/Paks/~mods/Quick_Connect_P.pak":          "a player's mod",
		"Engine/Binaries/ThirdParty/x.dll":                        "dll",
	})
}

// evrimaTree writes an Evrima-like game: anti-cheat folder and IoStore containers, and an Evrima mod in ~mods.
func evrimaTree(t *testing.T, root string) {
	writeFiles(t, root, map[string]string{
		"TheIsle.exe":                             "launcher",
		"EasyAntiCheat/settings.json":             "eac",
		"TheIsle/Content/Paks/global.utoc":        "io",
		"TheIsle/Content/Paks/global.pak":         "io",
		"TheIsle/Content/Paks/~mods/Sounds_P.pak": "an Evrima mod",
	})
}

// lib makes a Steam library with an install of the game on branch (Evrima files when evrima).
func lib(t *testing.T, branch string, evrima bool) (libDir, steamRoot string) {
	t.Helper()
	libDir = t.TempDir()
	steamapps := filepath.Join(libDir, "steamapps")
	steamRoot = filepath.Join(steamapps, "common", "The Isle")
	if evrima {
		evrimaTree(t, steamRoot)
	} else {
		legacyTree(t, steamRoot)
	}
	if err := os.WriteFile(manifestPath(steamapps), []byte(acf("The Isle", branch)), 0o644); err != nil {
		t.Fatal(err)
	}
	return libDir, steamRoot
}

func TestSurveyTellsEvrimaFromLegacyByTheFiles(t *testing.T) {
	l, root := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	s := surveyLibs([]string{l})
	if s.Steam == nil || s.Steam.Legacy || s.Steam.version() != "Evrima" || s.Steam.Branch != "evrima" || s.Steam.Build != "26990233" {
		t.Fatalf("Steam install: %+v", s.Steam)
	}
	if len(s.Copies) != 1 || !sameFolder(s.Copies[0], copyRoot) || s.tooManyCopies() != "" {
		t.Fatalf("copies: %v", s.Copies)
	}
	// Steam's record says the default branch, the files say Evrima: the files win.
	writeFile(t, manifestPath(filepath.Join(l, "steamapps")), []byte(acf("The Isle", "public")))
	if s := surveyLibs([]string{l}); s.Steam.Legacy {
		t.Fatal("Evrima files counted as Legacy because of the branch name")
	}
	// Steam back on Legacy next to the copy: two copies, said so.
	os.RemoveAll(root)
	legacyTree(t, root)
	if m := surveyLibs([]string{l}).tooManyCopies(); !strings.Contains(m, "2 copies") {
		t.Fatalf("two Legacy copies not reported: %q", m)
	}
	// a copy still being filled is not a copy yet (the setup resumes it)
	writeFile(t, filepath.Join(copyRoot, copyMarker), nil)
	if c := surveyLibs([]string{l}).Copies; len(c) != 0 {
		t.Fatalf("a half copy counted as a copy: %v", c)
	}
}

func TestCopyFromSteamLeavesModsAndSteamAlone(t *testing.T) {
	l, root := lib(t, "public", false)
	dest := filepath.Join(l, "steamapps", "common", copyName)
	res, err := InstallCopy(context.Background(), InstallPlan{Source: root, Dest: dest})
	if err != nil || !sameFolder(res.Dest, dest) {
		t.Fatalf("InstallCopy: %v %+v", err, res)
	}
	if !isLegacyBuild(dest) || fileExists(filepath.Join(dest, copyMarker)) {
		t.Fatal("the copy is not a finished Legacy game")
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "TheIsle", "Binaries", "Win64", appIDFile)); string(b) != "376210" {
		t.Fatalf("steam_appid.txt = %q", b)
	}
	if fileExists(filepath.Join(dest, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")) {
		t.Fatal("mods travelled with the game copy; only a move takes them along (MoveFromSteam)")
	}
	if fileExists(filepath.Join(root, "TheIsle", "Binaries", "Win64", appIDFile)) {
		t.Fatal("wrote into Steam's own folder")
	}
	// never into Steam's own folder, never into a folder holding something else
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: dest, Dest: filepath.Join(root, "x")}); err == nil {
		t.Fatal("a copy into Steam's own folder was allowed")
	}
	other := filepath.Join(t.TempDir(), "full")
	writeFiles(t, other, map[string]string{"photo.jpg": "x"})
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: root, Dest: other}); err == nil {
		t.Fatal("a copy into a folder with other files was allowed")
	}
}

func TestDepotDownloadIsMovedNotCopied(t *testing.T) {
	l := t.TempDir()
	stage := stagingDir(l)
	legacyTree(t, stage)
	n, _ := treeBytes(stage)
	dest := filepath.Join(l, "steamapps", "common", copyName)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: stage, Dest: dest, FromStaging: true, Bytes: n + 1}); err == nil {
		t.Fatal("a download of the wrong size was taken")
	}
	res, err := InstallCopy(context.Background(), InstallPlan{Source: stage, Dest: dest, FromStaging: true, Bytes: n})
	if err != nil || !res.Moved || res.Leftover != "" {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("the download folder is still there: two copies")
	}
}

func TestSetupUsesAWaitingDownloadInALibraryWithNoGames(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	empty := t.TempDir() // Steam's own folder: no game installed there, so no steamapps/common
	legacyTree(t, stagingDir(empty))
	n, _ := treeBytes(stagingDir(empty))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes = n
	u := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.survey = func(extra ...string) Survey { return surveyLibs([]string{empty, l}, extra...) }
	d.libs = func() []string { return []string{empty, l} }
	d.steam = func(page string) error {
		t.Fatalf("Steam was opened (%s): the download is already there", page)
		return nil
	}
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	// one install screen for an Evrima PC, and it names the waiting download
	if first := u.asked[0]; strings.Join(first.Options, ", ") != "Start, Change, I Already Have Legacy, Cancel" || !strings.Contains(first.Text, stagingDir(empty)) {
		t.Fatalf("the Evrima install screen: %v\n%s", first.Options, first.Text)
	}
	if !isLegacyBuild(filepath.Join(empty, "steamapps", "common", copyName)) {
		t.Fatal("the download was not moved into a Legacy copy")
	}
}

func TestMoveFromSteamTakesOnlySteamsLegacyFolder(t *testing.T) {
	l, root := lib(t, "public", false)
	dest := filepath.Join(l, "steamapps", "common", copyName)
	mod := filepath.FromSlash(modsRel + "/Quick_Connect_P.pak")
	if names, _ := ModFiles(root); len(names) != 1 || names[0] != "Quick_Connect_P.pak" {
		t.Fatalf("ModFiles = %v", names)
	}
	// refused, nothing changed: a folder inside Steam's own, a folder that holds something, an Evrima folder
	if err := MoveFromSteam(root, filepath.Join(root, copyName)); err == nil || !isLegacyBuild(root) {
		t.Fatalf("a move into Steam's own folder: %v", err)
	}
	writeFiles(t, dest, map[string]string{"photo.jpg": "x"})
	if err := MoveFromSteam(root, dest); err == nil || !isLegacyBuild(root) {
		t.Fatalf("a move into a folder with other files: %v", err)
	}
	os.RemoveAll(dest)
	l2, evr := lib(t, "evrima", true)
	if err := MoveFromSteam(evr, filepath.Join(l2, "steamapps", "common", copyName)); err == nil || antiCheat(evr) == "" {
		t.Fatal("an Evrima folder was moved")
	}
	if err := RemoveMods(evr); err == nil || !fileExists(filepath.Join(evr, filepath.FromSlash(modsRel), "Sounds_P.pak")) {
		t.Fatal("Evrima's mods were deleted")
	}
	// the move: Steam's folder is gone, the Legacy folder has the game and the mods; it is no longer Steam's install
	if err := MoveFromSteam(root, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) || !isLegacyBuild(dest) || !fileExists(filepath.Join(dest, mod)) {
		t.Fatal("not moved whole")
	}
	if s := surveyLibs([]string{l}); s.Steam != nil || len(s.Copies) != 1 {
		t.Fatalf("after the move: %+v", s)
	}
	if err := RemoveMods(dest); err != nil || fileExists(filepath.Join(dest, mod)) || !isLegacyBuild(dest) {
		t.Fatalf("RemoveMods: %v", err)
	}
	// a folder the player picked outside the library is the same one rename
	_, root = lib(t, "public", false)
	if picked := filepath.Join(t.TempDir(), copyName); MoveFromSteam(root, picked) != nil || !isLegacyBuild(picked) {
		t.Fatal("no move to a folder outside the library")
	}
}

// pakBytes is a made-up pak file: some content and a footer of the given version, laid out as that version's footer is.
func pakBytes(version uint32) string {
	after := map[uint32]int{5: 0, 9: 161, 11: 160}[version] // what follows the hash: nothing, or the frozen-index byte and the compression names
	b := binary.LittleEndian.AppendUint32([]byte("pak content"), 0x5A6F12E1)
	b = binary.LittleEndian.AppendUint32(b, version)
	return string(append(b, make([]byte, 36+after)...)) // index offset, index size, index hash
}

// TestEvrimaModsStayWithSteam: a player who had Steam on Evrima has Evrima mods in the folder Steam now calls Legacy. Legacy cannot
// load them, so they stay in Steam's folder for Evrima: never moved into Legacy, never deleted by the unticked box.
func TestEvrimaModsStayWithSteam(t *testing.T) {
	for v, want := range map[uint32]uint32{5: 5, 9: 9, 11: 11} {
		p := filepath.Join(t.TempDir(), "x.pak")
		writeFile(t, p, []byte(pakBytes(v)))
		if got := pakVersion(p); got != want {
			t.Fatalf("pakVersion of a version %d pak = %d", v, got)
		}
	}
	for _, keepMods := range []bool{true, false} {
		l, root := lib(t, "public", false)
		writeFiles(t, root, map[string]string{
			modsRel + "/Legacy_P.pak":     pakBytes(9),
			modsRel + "/Legacy_P.sig":     "sig",
			modsRel + "/EvrimaSkin_P.pak": pakBytes(11),
			modsRel + "/EvrimaSkin_P.sig": "sig",
			modsRel + "/sub/Io_P.utoc":    "io",
			modsRel + "/sub/Io_P.ucas":    "io",
			modsRel + "/sub/Io_P.pak":     "not a readable pak, but it belongs to the .utoc",
			modsRel + "/notes.txt":        "anything else is the player's, and goes with Legacy",
		})
		if names, _ := ModFiles(root); len(names) != 4 { // Quick_Connect_P.pak (legacyTree), Legacy_P.pak, Legacy_P.sig, notes.txt
			t.Fatalf("Legacy mods = %v", names)
		}
		if names, _ := evrimaMods(root); len(names) != 5 {
			t.Fatalf("Evrima mods = %v", names)
		}
		u := &fakeUI{}
		answer := pick(map[string]int{"Legacy and Evrima Side by Side": 0})
		u.answer = func(c choice) int {
			if c.Tick != "" {
				if !strings.Contains(c.Text, "Legacy mods found: 4 files") || strings.Count(c.Text, "mods found") != 1 {
					t.Fatalf("the install screen counts only the Legacy mods (Evrima's stay unmentioned):\n%s", c.Text)
				}
				*c.Ticked = keepMods
			}
			return answer(c)
		}
		if !Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) {
			t.Fatal(u.titles())
		}
		dest := filepath.Join(l, "steamapps", "common", copyName)
		for _, rel := range []string{"EvrimaSkin_P.pak", "EvrimaSkin_P.sig", "sub/Io_P.utoc", "sub/Io_P.ucas", "sub/Io_P.pak"} {
			if !fileExists(filepath.Join(root, filepath.FromSlash(modsRel+"/"+rel))) || fileExists(filepath.Join(dest, filepath.FromSlash(modsRel+"/"+rel))) {
				t.Fatalf("keepMods %v: the Evrima mod %s is not in Steam's folder only", keepMods, rel)
			}
		}
		for _, rel := range []string{"Legacy_P.pak", "Legacy_P.sig", "notes.txt", "Quick_Connect_P.pak"} {
			if got := fileExists(filepath.Join(dest, filepath.FromSlash(modsRel+"/"+rel))); got != keepMods {
				t.Fatalf("keepMods %v: the Legacy mod %s is there: %v", keepMods, rel, got)
			}
		}
		// Steam's folder holds only those mods now: that is not an install, so the ready screen does not call Evrima ready
		if s := surveyLibs([]string{l}); s.Steam != nil || len(s.Copies) != 1 {
			t.Fatalf("after the move: %+v", s)
		}
		if last := u.asked[len(u.asked)-1].Text; !strings.Contains(last, "Evrima isn't installed yet") {
			t.Fatalf("the ready screen calls Evrima installed:\n%s", last)
		}
	}
}

func TestCopySavedKeepsSettingsAndFavouritesNotLogs(t *testing.T) {
	base := filepath.Join(t.TempDir(), "TheIsle")
	shared, own := savedPaths(base)
	writeFiles(t, shared, map[string]string{
		"Config/WindowsClient/GameUserSettings.ini": "res",
		"SaveGames/PlayerSettings.sav":              "keys",
		"Favourites/servers.sav":                    "fav",
		"Logs/TheIsle.log":                          "log",
		"Crashes/x/y.dmp":                           "crash",
	})
	res, err := CopySaved(context.Background(), base)
	if err != nil || res.Existing || res.NoSource {
		t.Fatalf("%v %+v", err, res)
	}
	for _, want := range []string{"Config/WindowsClient/GameUserSettings.ini", "SaveGames/PlayerSettings.sav", "Favourites/servers.sav"} {
		if !fileExists(filepath.Join(own, filepath.FromSlash(want))) {
			t.Errorf("%s not copied", want)
		}
	}
	for _, not := range []string{"Logs", "Crashes"} {
		if _, err := os.Stat(filepath.Join(own, not)); err == nil {
			t.Errorf("%s copied", not)
		}
	}
	if !fileExists(filepath.Join(shared, "Logs", "TheIsle.log")) {
		t.Fatal("Saved was changed")
	}
	writeFile(t, filepath.Join(own, "SaveGames", "PlayerSettings.sav"), []byte("legacy's own"))
	if res, err := CopySaved(context.Background(), base); err != nil || !res.Existing {
		t.Fatalf("second run: %v %+v", err, res)
	}
	if b, _ := os.ReadFile(filepath.Join(own, "SaveGames", "PlayerSettings.sav")); string(b) != "legacy's own" {
		t.Fatal("an existing Saved_Legacy was overwritten")
	}
	if _, err := CopySaved(context.Background(), t.TempDir()); err == nil {
		t.Fatal("a folder that is not ...\\TheIsle was taken")
	}
}

func steamCfg(t *testing.T, account string) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "Steam", "userdata", account, "config")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestSteamEntryStartsTheCopyWithItsOwnSaved(t *testing.T) {
	l, root := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	s := func(k, v string) vdfKV { return vdfKV{key: k, kind: 1, str: v} }
	players := vdfKV{key: "0", kind: 0, kids: []vdfKV{s("AppName", "Some Game"), s("Exe", `"C:\Games\x.exe"`), s("LaunchOptions", "-windowed")}}
	before := writeVDF([]vdfKV{{key: "shortcuts", kind: 0, kids: []vdfKV{players}}})
	writeFile(t, filepath.Join(cfg, shortcutsFile), before)

	exe := gameExe(copyRoot)
	res, err := AddSteamShortcut(cfg, exe)
	if err != nil || !res.Added || res.Backup == "" {
		t.Fatalf("%v %+v", err, res)
	}
	if b, _ := os.ReadFile(res.Backup); string(b) != string(before) {
		t.Fatal("the backup is not the old file")
	}
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	kids, err := parseVDF(b)
	if err != nil {
		t.Fatal(err)
	}
	_, list := shortcutList(kids)
	if len(list) != 2 || string(writeVDF([]vdfKV{list[0]})) != string(writeVDF([]vdfKV{players})) {
		t.Fatalf("the player's entry changed or the list is wrong: %d entries", len(list))
	}
	e := list[1]
	if entryExe(e) != exe || entryField(e, "AppName") != "The Isle Legacy" || entryField(e, "LaunchOptions") != savedFlag ||
		entryField(e, "StartDir") != filepath.Dir(exe)+string(filepath.Separator) || e.key != "1" {
		t.Fatalf("entry: exe %q name %q options %q start %q key %s", entryExe(e), entryField(e, "AppName"), entryField(e, "LaunchOptions"), entryField(e, "StartDir"), e.key)
	}
	if res, err := AddSteamShortcut(cfg, exe); err != nil || !res.Existing {
		t.Fatalf("second add: %v %+v", err, res)
	}
	// refused: Steam's own install, a folder that is not an account's config
	if _, err := AddSteamShortcut(cfg, gameExe(root)); err == nil {
		t.Fatal("an entry for Steam's own folder was allowed")
	}
	if _, err := AddSteamShortcut(t.TempDir(), exe); err == nil {
		t.Fatal("a folder that is not a Steam config folder was allowed")
	}
	if r, err := PruneSteamShortcuts(cfg); err != nil || r.Removed != 0 {
		t.Fatalf("prune with the program there: %v %+v", err, r)
	}
	os.RemoveAll(copyRoot) // deleted by hand: only our entry goes, the player's stays
	if r, err := PruneSteamShortcuts(cfg); err != nil || r.Removed != 1 {
		t.Fatalf("prune: %v %+v", err, r)
	}
	b, _ = os.ReadFile(filepath.Join(cfg, shortcutsFile))
	kids, _ = parseVDF(b)
	if _, list = shortcutList(kids); len(list) != 1 || entryField(list[0], "AppName") != "Some Game" {
		t.Fatalf("after prune: %d entries", len(list))
	}
}

func entryField(e vdfKV, key string) string {
	for _, f := range e.kids {
		if f.kind == 1 && f.is(key) {
			return f.str
		}
	}
	return ""
}

func TestDesktopShortcutCarriesTheFlag(t *testing.T) {
	root := filepath.Join(t.TempDir(), copyName)
	legacyTree(t, root)
	desk := t.TempDir()
	var got []string
	lnk, err := MakeShortcut(root, desk, func(lnk, target, args, workDir, icon, desc string) error {
		got = []string{lnk, target, args, workDir, icon}
		return nil
	})
	if err != nil || got[1] != gameExe(root) || got[2] != savedFlag || got[3] != filepath.Dir(gameExe(root)) || got[4] != filepath.Join(root, "TheIsle.exe") ||
		filepath.Base(lnk) != "The Isle Legacy.lnk" {
		t.Fatalf("%v %v", err, got)
	}
}

// ---- the whole setup, scripted ----

type fakeUI struct {
	asked  []choice
	answer func(choice) int
	waits  map[string]int // Progress calls by title
	cancel string         // the title of a wait the player cancels
	folder string         // what the folder picker returns
}

func (u *fakeUI) PickFolder(title, start string) string { return u.folder }

func (u *fakeUI) Choose(c choice) int {
	c.Text = c.plain() // a screen as the console prints it: the text box's folder is a line of the text
	u.asked = append(u.asked, c)
	return u.answer(c)
}

// Progress cancels only the wait named in cancel, and a wait that never ends (a broken test must fail, not hang).
func (u *fakeUI) Progress(title, line string, done, total int64) bool {
	if u.waits == nil {
		u.waits = map[string]int{}
	}
	u.waits[title]++
	return (u.cancel != "" && title == u.cancel) || u.waits[title] > 1000
}
func (u *fakeUI) Close() {}

func (u *fakeUI) titles() string {
	var t []string
	for _, c := range u.asked {
		t = append(t, c.Title)
	}
	return strings.Join(t, " | ")
}

// pick answers by title; a "ready" screen clicks the given buttons in turn, then Done.
func pick(byTitle map[string]int, ready ...int) func(choice) int {
	return func(c choice) int {
		if c.Title == "Legacy Is Installed" {
			if len(ready) > 0 {
				i := ready[0]
				ready = ready[1:]
				return i
			}
			return len(c.Options) - 1
		}
		if i, ok := byTitle[c.Title]; ok {
			return i
		}
		return len(c.Options) - 1
	}
}

func setupFor(t *testing.T, l string, u *fakeUI, steamRunning bool, cfg, desk, base string) setupDeps {
	return setupDeps{
		ui: u, survey: func(extra ...string) Survey { return surveyLibs([]string{l}, extra...) }, libs: func() []string { return []string{l} },
		clip: func(string) error { return nil }, steam: func(string) error { return nil }, depot: func() error { return nil },
		steamRunning: func() bool { return steamRunning }, steamDirs: func() []string { return []string{cfg} },
		free: func(string) (int64, error) { return 1 << 40, nil }, desktop: func() string { return desk },
		shortcut: func(lnk, target, args, workDir, icon, desc string) error {
			return os.WriteFile(lnk, []byte(target+" "+args), 0o644)
		},
		savedBase: func() string { return base }, poll: time.Millisecond, ctx: context.Background(),
	}
}

func TestSetupFromSteamLegacyMovesItWithOrWithoutMods(t *testing.T) {
	for _, keepMods := range []bool{true, false} {
		l, root := lib(t, "public", false)
		cfg, desk := steamCfg(t, "123"), t.TempDir()
		base := filepath.Join(t.TempDir(), "TheIsle")
		writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": "res"})
		answer := pick(map[string]int{"Legacy and Evrima Side by Side": 0}, 1) // ready: desktop shortcut, then Done
		u := &fakeUI{}
		u.answer = func(c choice) int {
			if c.Tick != "" {
				if c.Tick != "Move Legacy Mods Over Too!" || !*c.Ticked {
					t.Fatalf("the tick box: %q, ticked %v (on by default)", c.Tick, *c.Ticked)
				}
				*c.Ticked = keepMods
			}
			return answer(c)
		}
		if !Setup(setupFor(t, l, u, false, cfg, desk, base)) {
			t.Fatalf("setup did not finish: %s", u.titles())
		}
		copyRoot := filepath.Join(l, "steamapps", "common", copyName)
		if _, err := os.Stat(root); !os.IsNotExist(err) || !isLegacyBuild(copyRoot) {
			t.Fatal("Steam's Legacy folder was not moved into the Legacy folder")
		}
		if got := fileExists(filepath.Join(copyRoot, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")); got != keepMods {
			t.Fatalf("Move Legacy Mods Over Too! %v, the mod is there: %v", keepMods, got)
		}
		if b, _ := os.ReadFile(filepath.Join(gameExe(copyRoot), "..", appIDFile)); string(b) != steamAppID {
			t.Fatal("no steam_appid.txt")
		}
		if !fileExists(filepath.Join(base, "Saved_Legacy", "Config", "WindowsClient", "GameUserSettings.ini")) {
			t.Fatal("no Saved_Legacy")
		}
		if b, _ := os.ReadFile(filepath.Join(desk, "The Isle Legacy.lnk")); !strings.HasSuffix(string(b), " "+savedFlag) {
			t.Fatalf("desktop shortcut: %q", b)
		}
		b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
		if !strings.Contains(string(b), "The Isle Legacy") || !strings.Contains(string(b), savedFlag) {
			t.Fatal("the Steam entry was not added by itself")
		}
		// Steam was closed, so it is set to Evrima and started: no pick for the player
		if m, _ := readManifest(root); m.Branch != "evrima" || strings.Contains(u.titles(), "Switch Steam to Evrima") {
			t.Fatalf("Steam's record says %q; asked: %s", m.Branch, u.titles())
		}
		first, last := u.asked[len(u.asked)-2].Text, u.asked[len(u.asked)-1].Text // the ready screen, before and after the shortcut button
		if !strings.Contains(first, "when Steam starts again") || !strings.Contains(first, "begin downloading Evrima") || !strings.Contains(last, "Shortcut added to your desktop") {
			t.Fatalf("the ready screen should name the Steam entry and the Evrima download, then the shortcut:\n%s\n---\n%s", first, last)
		}
	}
}

// TestCancelWhileSteamClosesChangesNothing: on a Legacy PC Steam is closed before anything is changed.
// Steam will not close, the player cancels the ask and is back on the install screen, with everything as it was.
func TestCancelWhileSteamClosesChangesNothing(t *testing.T) {
	l, root := lib(t, "public", false)
	cfg := steamCfg(t, "123")
	starts := 0
	u := &fakeUI{cancel: "Close Steam To Continue"}
	u.answer = func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" && starts == 0 {
			starts++
			return 0 // Start; the second time, Cancel
		}
		return len(c.Options) - 1
	}
	if Setup(setupFor(t, l, u, true, cfg, t.TempDir(), "")) {
		t.Fatal("cancelled, yet the setup says it finished")
	}
	if u.waits["Closing Steam"] != closeWait {
		t.Fatalf("Steam should get %d looks to close by itself before the player is asked: %v", closeWait, u.waits)
	}
	if got := u.titles(); got != "Legacy and Evrima Side by Side | Legacy and Evrima Side by Side" {
		t.Fatalf("Cancel while Steam closes should lead back to the install screen and nowhere else: %s", got)
	}
	if !isLegacyBuild(root) || fileExists(filepath.Join(l, "steamapps", "common", copyName)) {
		t.Fatal("Legacy was moved although the player cancelled")
	}
	if m, _ := readManifest(root); m.Branch != "public" {
		t.Fatalf("Steam's record was changed: %q", m.Branch)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile)); strings.Contains(string(b), "The Isle Legacy") {
		t.Fatal("a Steam entry was written although the player cancelled")
	}
}

// TestSteamClosesBeforeLegacyIsMoved: with Steam open, Start first closes Steam (its exit link), then moves Legacy, writes the
// entry, sets Steam to Evrima and starts it again.
func TestSteamClosesBeforeLegacyIsMoved(t *testing.T) {
	l, root := lib(t, "public", false)
	cfg := steamCfg(t, "123")
	u := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, u, true, cfg, t.TempDir(), "")
	var pages []string
	d.steam = func(p string) error { pages = append(pages, p); return nil }
	open := true
	d.steamRunning = func() bool {
		if open && len(pages) > 0 && pages[0] == "exit" { // Steam takes its exit link
			if !isLegacyBuild(root) {
				t.Fatal("Legacy was moved while Steam was still open")
			}
			open = false
		}
		return open
	}
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	if got := strings.Join(pages, " "); got != "exit nav/games/details/"+steamAppID {
		t.Fatalf("Steam should get its exit link, then be started again once, got: %s", got)
	}
	if m, _ := readManifest(root); m.Branch != "evrima" || !isLegacyBuild(filepath.Join(l, "steamapps", "common", copyName)) {
		t.Fatalf("Legacy not moved, or Steam's record not set to evrima (%q)", m.Branch)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile)); !strings.Contains(string(b), "The Isle Legacy") {
		t.Fatal("no Steam entry")
	}
	if r := asked(u, "Legacy Is Installed"); !strings.Contains(r.Text, "when Steam starts again") || !strings.Contains(r.Text, "begin downloading Evrima") {
		t.Fatalf("the ready screen:\n%s", r.Text)
	}
}

// TestSteamLinksAreAnAllowList: the pages the setup opens and Steam's exit link, nothing else.
func TestSteamLinksAreAnAllowList(t *testing.T) {
	for page, want := range map[string]bool{"exit": true, "open/console": true, "install/" + steamAppID: true,
		"nav/games/details/" + steamAppID: true, "ExitSteam": false, "exit/x": false, "install/730": false, "run/" + steamAppID: false} {
		if _, ok := steamURL(page); ok != want {
			t.Errorf("%q allowed: %v, want %v", page, ok, want)
		}
	}
}

func TestSetSteamToEvrimaChangesOnlyTheBranchLine(t *testing.T) {
	steamapps := t.TempDir()
	path := manifestPath(steamapps)
	for _, branch := range []string{"public", "somebeta"} { // no BetaKey line yet, and one to replace
		old := acf("The Isle", branch)
		writeFile(t, path, []byte(old))
		backup, err := SetSteamToEvrima(steamapps)
		if err != nil || backup == "" {
			t.Fatalf("%s: %v %q", branch, err, backup)
		}
		b, _ := os.ReadFile(path)
		want := strings.Replace(old, `"language"`, "\"BetaKey\"\t\t\"evrima\"\n\t\t\"language\"", 1)
		if branch != "public" {
			want = strings.Replace(old, branch, "evrima", 1)
		}
		if string(b) != want {
			t.Fatalf("%s: the record is\n%s\nwant\n%s", branch, b, want)
		}
		if k, _ := os.ReadFile(backup); string(k) != old {
			t.Fatal("the backup is not the old record")
		}
		if again, err := SetSteamToEvrima(steamapps); err != nil || again != "" {
			t.Fatalf("a second time wrote again: %v %q", err, again)
		}
	}
	// a record without the block, or of another game: refused and untouched
	for _, odd := range []string{"\"AppState\"\n{\n\t\"appid\"\t\t\"376210\"\n\t\"installdir\"\t\t\"The Isle\"\n}\n", strings.Replace(acf("X", "public"), "376210", "440", 1)} {
		writeFile(t, path, []byte(odd))
		if _, err := SetSteamToEvrima(steamapps); err == nil {
			t.Fatal("a record it does not know was taken")
		}
		if b, _ := os.ReadFile(path); string(b) != odd {
			t.Fatal("a refused record was changed")
		}
	}
}

// TestEvrimaPCDownloadsLegacyThroughSteam: Steam is given the download command once, and no page of Steam's and no clipboard is
// touched; the finished download becomes the Legacy folder and Evrima is not touched.
func TestEvrimaPCDownloadsLegacyThroughSteam(t *testing.T) {
	l, root := lib(t, "evrima", true)
	sample := t.TempDir()
	legacyTree(t, sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	u := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	asked := 0
	d.clip = func(s string) error { t.Errorf("the clipboard got %q", s); return nil }
	d.steam = func(page string) error { t.Errorf("Steam's page %s was opened", page); return nil }
	d.depot = func() error { // Steam takes the command and downloads the depot
		asked++
		legacyTree(t, stagingDir(l))
		return nil
	}
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	if asked != 1 {
		t.Fatalf("Steam was asked %d times", asked)
	}
	if !isLegacyBuild(filepath.Join(l, "steamapps", "common", copyName)) {
		t.Fatal("no Legacy folder from the download")
	}
	if m, _ := readManifest(root); antiCheat(root) == "" || m.Branch != "evrima" || strings.Contains(u.titles(), "Download Legacy next to Evrima") {
		t.Fatalf("Evrima was touched, or a second question was asked: %s", u.titles())
	}
}

// TestDownloadThatDoesNotBeginIsPastedByHand: Steam did not take the command (an error) or took it and began nothing: the command
// goes on the clipboard, Steam's console opens, once, and the window says what to do until the download begins.
func TestDownloadThatDoesNotBeginIsPastedByHand(t *testing.T) {
	for _, refused := range []bool{true, false} {
		l, _ := lib(t, "evrima", true)
		sample := t.TempDir()
		legacyTree(t, sample)
		defer func(b int64) { legacyBytes = b }(legacyBytes)
		legacyBytes, _ = treeBytes(sample)
		fu := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
		d := setupFor(t, l, fu, false, steamCfg(t, "1"), t.TempDir(), "")
		var line string
		var opened []string
		d.clip = func(s string) error { line = s; return nil }
		d.steam = func(page string) error { opened = append(opened, page); return nil }
		d.depot = func() error {
			if refused {
				return errors.New("no Steam")
			}
			return nil
		}
		d.ui = hookUI{fu, func(title string) {
			if title == "Downloading Legacy" && line != "" && fu.waits[title] == startLooks+8 { // the player pasted it
				legacyTree(t, stagingDir(l))
			}
		}}
		if !Setup(d) {
			t.Fatalf("refused %v: %s", refused, fu.titles())
		}
		if line != "download_depot 376210 376212 923669276770277096" || len(opened) != 1 || opened[0] != "open/console" {
			t.Fatalf("refused %v: clipboard %q, opened %v", refused, line, opened)
		}
	}
}

// TestLostCommandIsGivenAgain: a Steam that is still starting may drop the download command. The program gives it once more after a
// minute, and only then; the player is not asked for anything. A download that began is not started twice.
func TestLostCommandIsGivenAgain(t *testing.T) {
	for _, lost := range []int{0, 1} {
		l, _ := lib(t, "evrima", true)
		sample := t.TempDir()
		legacyTree(t, sample)
		defer func(b int64) { legacyBytes = b }(legacyBytes)
		legacyBytes, _ = treeBytes(sample)
		fu := &fakeUI{answer: pick(nil)}
		d := setupFor(t, l, fu, false, steamCfg(t, "1"), t.TempDir(), "")
		d.clip = func(string) error { t.Error("the player was asked to paste"); return nil }
		note := filepath.Join(filepath.Dir(stagingDir(l)), "state_376210_376212.patch")
		told := 0
		d.depot = func() error {
			if told++; told > lost { // Steam's note is there from the start of a download until it is done
				writeFiles(t, filepath.Dir(note), map[string]string{filepath.Base(note): "x"})
			}
			return nil
		}
		d.ui = hookUI{fu, func(title string) {
			if title == "Downloading Legacy" && fu.waits[title] == againLooks+10 && fileExists(note) {
				legacyTree(t, stagingDir(l))
				os.Remove(note)
			}
		}}
		if _, ok := d.downloadLegacy(); !ok || told != lost+1 {
			t.Fatalf("%d commands lost: downloaded %v, Steam was told %d times; screens %s", lost, ok, told, fu.titles())
		}
	}
}

// TestCutOffDownloadCountsAsBegun: Steam picks up a download that was cut off; for a while only its own note beside the folder
// changes, and the player must not be told to start it by hand. At the end the files have their whole size before Steam is done
// with them: the download counts as finished once Steam deletes the note.
func TestCutOffDownloadCountsAsBegun(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	sample := t.TempDir()
	legacyTree(t, sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	stage := stagingDir(l)
	note := filepath.Join(filepath.Dir(stage), "state_376210_376212.patch")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, note, []byte("old"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(note, old, old); err != nil {
		t.Fatal(err)
	}
	fu := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, fu, false, steamCfg(t, "1"), t.TempDir(), "")
	d.clip = func(s string) error { t.Errorf("the clipboard got %q", s); return nil }
	d.steam = func(page string) error { t.Errorf("Steam's page %s was opened", page); return nil }
	d.depot = func() error { writeFile(t, note, []byte("new")); return nil }
	complete := false
	d.ui = hookUI{fu, func(title string) {
		if title == "Downloading Legacy" && fu.waits[title] == startLooks+8 {
			legacyTree(t, stage) // every file has its size, but Steam is still writing
		}
		if title == "Downloading Legacy" && fu.waits[title] == startLooks+20 {
			os.Remove(note) // Steam: "Depot download complete"
			complete = true
		}
		if title == "Copying Legacy" && !complete {
			t.Error("the folder was taken while Steam was still writing in it")
		}
	}}
	if !Setup(d) || !complete {
		t.Fatal(fu.titles())
	}
}

// TestSteamCrashesWhileDownloading: Steam goes away half-way; the program has it go on, once, and does
// not send the player to Steam's console.
func TestSteamCrashesWhileDownloading(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	sample := t.TempDir()
	legacyTree(t, sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	stage := stagingDir(l)
	fu := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, fu, false, steamCfg(t, "1"), t.TempDir(), "")
	up, told := false, 0
	d.clip = func(s string) error { t.Errorf("the clipboard got %q", s); return nil }
	d.steamRunning = func() bool { return up }
	d.depot = func() error {
		if up = true; told == 0 {
			writeFiles(t, stage, map[string]string{"half": "x"})
		} else {
			os.Remove(filepath.Join(stage, "half"))
			legacyTree(t, stage)
		}
		told++
		return nil
	}
	d.ui = hookUI{fu, func(title string) {
		if title == "Downloading Legacy" && fu.waits[title] == 5 {
			up = false
		}
	}}
	if !Setup(d) {
		t.Fatal(fu.titles())
	}
	if told != 2 {
		t.Fatalf("Steam was told %d times", told)
	}
}

// TestSizeOfAFileStillBeingWritten: Steam holds the game's one big file open for the whole download; its size must be the size now, not
// the old one a folder listing keeps until the file is closed (the bar stood still).
func TestSizeOfAFileStillBeingWritten(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "big.pak"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for want := int64(1 << 20); want <= 3<<20; want += 1 << 20 {
		if _, err := f.Write(make([]byte, 1<<20)); err != nil {
			t.Fatal(err)
		}
		if n, err := treeBytes(dir); err != nil || n != want {
			t.Fatalf("%d bytes (%v), want %d", n, err, want)
		}
	}
}

// TestSteamRunningWritesTheEntryThenWaitsForSteamToClose: the entry goes in while Steam runs; Steam then closes and writes its old
// list back (what it may do), and the entry is put back before the player starts Steam again.
func TestSteamRunningWritesTheEntryThenWaitsForSteamToClose(t *testing.T) {
	for _, add := range []int{0, 1} { // Add, or Not Now and then Repair Legacy on the ready screen
		l, _ := lib(t, "evrima", true)
		copyRoot := filepath.Join(l, "steamapps", "common", copyName)
		legacyTree(t, copyRoot)
		cfg := steamCfg(t, "123")
		file := filepath.Join(cfg, shortcutsFile)
		var repair []int
		if add == 1 {
			repair = []int{0}
		}
		u := &fakeUI{answer: pick(map[string]int{"Add The Isle Legacy to Steam": add}, repair...)}
		d := setupFor(t, l, u, true, cfg, t.TempDir(), "")
		var pages []string // the Steam links the setup opens
		d.steam = func(p string) error { pages = append(pages, p); return nil }
		calls := 0
		d.steamRunning = func() bool {
			calls++
			if calls == 1 && fileExists(file) {
				t.Fatal("Steam's list was written before the player was asked")
			}
			if calls < 4 {
				return true
			}
			if calls == 4 { // Steam closes, writing back the list it read when it started (without the entry)
				if b, _ := os.ReadFile(file); !strings.Contains(string(b), "The Isle Legacy") {
					t.Fatal("the entry was not written while Steam ran")
				}
				os.Remove(file)
			}
			return false
		}
		if !Setup(d) {
			t.Fatal(u.titles())
		}
		if b, _ := os.ReadFile(file); !strings.Contains(string(b), "The Isle Legacy") {
			t.Fatal("the entry Steam dropped as it closed was not put back")
		}
		if u.waits["Closing Steam"] == 0 || u.waits["Close Steam To Continue"] != 0 {
			t.Fatalf("Steam should be closed by the program, without asking the player: %v", u.waits)
		}
		if got := strings.Join(pages, " "); got != "exit nav/games/details/"+steamAppID {
			t.Fatalf("Steam should get its exit link and then be started again, got: %s", got)
		}
		says := asked(u, "Legacy Is Installed").Text
		if add == 1 {
			if first := u.asked[1].Text; !strings.Contains(first, "isn't in your Steam library yet") || strings.Contains(first, "Play it from") {
				t.Fatalf("after Not Now the ready screen says:\n%s", first)
			}
			says = asked(u, "Repair The Isle Legacy").Text
		}
		if !strings.Contains(says, "when Steam starts again") {
			t.Fatalf("no word about starting Steam again:\n%s", says)
		}
	}
}

// TestLegacyMissingFromTheLibraryIsAddedOnOpening: with Steam closed there is nothing to ask, and the next run has nothing to add.
func TestLegacyMissingFromTheLibraryIsAddedOnOpening(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	for run, says := range []string{"was added to your Steam library", "Play it from The Isle Legacy"} {
		u := &fakeUI{answer: pick(nil)}
		if !Setup(setupFor(t, l, u, false, cfg, t.TempDir(), "")) || len(u.asked) != 1 || !strings.Contains(u.asked[0].Text, says) {
			t.Fatalf("run %d: %s\n%s", run+1, u.titles(), u.asked[0].Text)
		}
		if !inSteamLibrary(cfg, gameExe(copyRoot)) {
			t.Fatalf("run %d: Legacy is not in the library", run+1)
		}
	}
}

// TestThePlayersOwnLegacyStaysWhereItIs: an Evrima PC with a Legacy in some other folder. Wrong folders are named as wrong, the right
// one goes into the Steam library with nothing moved or downloaded, the next run finds it, and it is never deleted with the other
// things that are in its folder.
func TestThePlayersOwnLegacyStaysWhereItIs(t *testing.T) {
	l, steams := lib(t, "evrima", true)
	games := t.TempDir()
	own := filepath.Join(games, "My Legacy")
	legacyTree(t, own)
	evrima := filepath.Join(games, "Evrima Backup")
	evrimaTree(t, evrima)
	if err := os.MkdirAll(stagingDir(l), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, base := steamCfg(t, "123"), filepath.Join(t.TempDir(), "TheIsle")
	writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": "res"})
	picks := []struct{ folder, wrong string }{
		{"", ""},
		{t.TempDir(), "no Legacy in it"},
		{steams, "Steam's own The Isle folder"},
		{stagingDir(l), "Steam's download folder"},
		{evrima, "Evrima in it"},
		{filepath.Join(own, "TheIsle"), ""}, // one folder too deep
	}
	for _, steamOpen := range []bool{false, true} {
		os.Remove(filepath.Join(cfg, shortcutsFile))
		os.Remove(filepath.Join(base, placeFile))
		u, n, running := &fakeUI{}, 0, steamOpen
		u.answer = func(c choice) int {
			if c.Title != "Legacy and Evrima Side by Side" {
				return len(c.Options) - 1
			}
			if n > 0 && picks[n-1].wrong != "" && !strings.Contains(c.Text, picks[n-1].wrong) || n == 1 && strings.Contains(c.Text, "can't be used") {
				t.Errorf("after picking %q the screen says:\n%s", picks[n-1].folder, c.Text)
			}
			u.folder = picks[n].folder
			n++
			return slices.Index(c.Options, "I Already Have Legacy")
		}
		d := setupFor(t, l, u, false, cfg, t.TempDir(), base)
		d.steamRunning = func() bool { return running }
		d.steam = func(page string) error { running = page != "exit"; return nil }
		d.depot = func() error { t.Error("Legacy was downloaded"); return nil }
		if !Setup(d) || n != len(picks) || running != steamOpen {
			t.Fatalf("after %d picks, Steam running %v: %s", n, running, u.titles())
		}
		if r := asked(u, "Legacy Is Installed").Text; !strings.Contains(r, "added to your Steam library") || !strings.Contains(r, own) {
			t.Fatalf("the ready screen:\n%s", r)
		}
		if !isLegacyBuild(own) || !inSteamLibrary(cfg, gameExe(own)) || isLegacyBuild(filepath.Join(filepath.Dir(steams), copyName)) {
			t.Fatal("the player's Legacy moved, or is not in the library")
		}
	}

	u := &fakeUI{answer: pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 2)}
	writeFiles(t, own, map[string]string{"Photos/me.jpg": "x"})
	d := setupFor(t, l, u, false, cfg, t.TempDir(), base)
	if !Setup(d) || u.asked[0].Title != "Legacy Is Installed" {
		t.Fatalf("the next run does not find it: %s", u.titles())
	}
	if got := asked(u, "Nothing Was Deleted").Text; !strings.Contains(got, "Photos") || !fileExists(filepath.Join(own, "Photos", "me.jpg")) || !isLegacyBuild(own) {
		t.Fatalf("a folder with more than Legacy in it: %s\n%s", u.titles(), got)
	}
	d.survey = func(...string) Survey { return surveyLibs([]string{l}, own) } // Setup does this from the folder it wrote down
	d.depot = func() error { t.Error("Legacy was downloaded for a folder it cannot be replaced in"); return nil }
	if got, _ := d.downloadAgain(own); !strings.Contains(got, "Photos") {
		t.Fatalf("Reinstall on it: %q", got)
	}
	os.Rename(filepath.Join(own, "Photos", "me.jpg"), filepath.Join(own, "me.jpg")) // a loose file counts too
	os.Remove(filepath.Join(own, "Photos"))
	if err := checkRemovable(d.survey(own), own, ""); err == nil || !strings.Contains(err.Error(), "me.jpg") {
		t.Fatalf("a loose file of the player's in the folder: %v", err)
	}
	os.Remove(filepath.Join(own, "me.jpg"))
	if err := checkRemovable(d.survey(own), own, ""); err != nil {
		t.Fatalf("only Legacy in the folder: %v", err)
	}
}

// asked is the last screen with that title the player saw (an empty one when there was none).
func asked(u *fakeUI, title string) (c choice) {
	for _, a := range u.asked {
		if a.Title == title {
			c = a
		}
	}
	return c
}

// TestRepairPutsBackWhatIsMissing: the Repair Legacy button rewrites the Steam file, makes the settings folder and adds the Steam
// entry, says so, and has a mouse-over.
func TestRepairPutsBackWhatIsMissing(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	base := filepath.Join(t.TempDir(), "TheIsle")
	writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": "res"})
	u := &fakeUI{answer: pick(nil)}
	d := setupFor(t, l, u, false, cfg, t.TempDir(), base)
	if note := d.repair(copyRoot); note != "" {
		t.Fatalf("note %q", note)
	}
	r := asked(u, "Repair The Isle Legacy")
	for _, want := range []string{"was missing, put back", "made from your current settings", "was added to your Steam library", "Steam isn't running"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("the repair screen does not say %q:\n%s", want, r.Text)
		}
	}
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	if !fileExists(filepath.Join(filepath.Dir(gameExe(copyRoot)), appIDFile)) || !strings.Contains(string(b), savedFlag) ||
		!fileExists(filepath.Join(base, "Saved_Legacy", "Config", "WindowsClient", "GameUserSettings.ini")) {
		t.Fatal("the Steam file, the entry or the settings folder is missing after the repair")
	}
	u = &fakeUI{answer: pick(nil, 0)} // a second time nothing is missing; and the ready screen's button has its mouse-over
	if !Setup(setupFor(t, l, u, true, cfg, t.TempDir(), base)) {
		t.Fatal(u.titles())
	}
	if r := asked(u, "Repair The Isle Legacy"); strings.Contains(r.Text, "missing") || !strings.Contains(r.Text, "already in your Steam library") {
		t.Fatalf("a second repair found something to fix:\n%s", r.Text)
	}
	if c := asked(u, "Legacy Is Installed"); len(c.Options) != 4 || c.Options[0] != "Repair The Isle Legacy" || len(c.Hints) < 1 || c.Hints[0] == "" {
		t.Fatalf("the ready screen: %v, hints %q", c.Options, c.Hints)
	}
}

// TestDownloadAgainFromTheRepairScreen: Repair Legacy > Download Legacy again > Start has Steam download it, and
// the finished download takes the place of the broken game files, mods kept; Steam's Evrima is not touched.
func TestDownloadAgainFromTheRepairScreen(t *testing.T) {
	l, steamRoot := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	pak := filepath.Join(copyRoot, filepath.FromSlash("TheIsle/Content/Paks/TheIsle-WindowsClient.pak"))
	writeFile(t, pak, []byte("broken"))
	fresh := func(dir string) { // Steam's download: the game without a mods folder
		legacyTree(t, dir)
		os.RemoveAll(filepath.Join(dir, filepath.FromSlash(modsRel)))
	}
	sample := t.TempDir()
	fresh(sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	repairs := 0
	u := &fakeUI{}
	u.answer = func(c choice) int {
		switch c.Title {
		case "Repair The Isle Legacy":
			if repairs++; repairs == 1 {
				return 1 // Download Legacy again
			}
		case "Reinstall Legacy":
			return 0 // Start
		}
		return len(c.Options) - 1
	}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.depot = func() error { fresh(stagingDir(l)); return nil }
	d.repair(copyRoot)
	b, _ := os.ReadFile(pak)
	mod, _ := os.ReadFile(filepath.Join(copyRoot, filepath.FromSlash(modsRel+"/Quick_Connect_P.pak")))
	if r := asked(u, "Repair The Isle Legacy"); !strings.Contains(r.Text, "replaced with a fresh copy") || len(b) != 3000 || string(mod) != "a player's mod" {
		t.Fatalf("pak %d bytes, mod %q, screen:\n%s", len(b), mod, r.Text)
	}
	if antiCheat(steamRoot) == "" {
		t.Fatal("Steam's Evrima was touched")
	}
}

// TestSteamEntryGetsItsSettingsOptionBack: an entry whose launch options lost the flag would let Legacy and Evrima share settings
// again, so it is put back in front of the player's own options; nothing else of the entry changes.
func TestSteamEntryGetsItsSettingsOptionBack(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	file := filepath.Join(cfg, shortcutsFile)
	if _, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	writeFile(t, file, []byte(strings.Replace(string(b), savedFlag, "-windowed", 1))) // the player's edit in Steam
	res, err := AddSteamShortcut(cfg, gameExe(copyRoot))
	if err != nil || !res.Existing || !res.Fixed {
		t.Fatalf("%v %+v", err, res)
	}
	b, _ = os.ReadFile(file)
	root, _ := parseVDF(b)
	if _, list := shortcutList(root); len(list) != 1 || entryField(list[0], "LaunchOptions") != savedFlag+" -windowed" {
		t.Fatalf("the entry after the fix: %d entries, options %q", len(list), entryField(list[0], "LaunchOptions"))
	}
	if res, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err != nil || res.Fixed || res.Backup != "" {
		t.Fatalf("a third add wrote again: %v %+v", err, res)
	}
}

// TestResetSavedSetsTheOldFolderAside: Fix settings never deletes; the old folder gets a new name, the copy comes from the current
// settings, and "start fresh" leaves an empty folder that a later CopySaved does not fill.
func TestResetSavedSetsTheOldFolderAside(t *testing.T) {
	base := filepath.Join(t.TempDir(), "TheIsle")
	ini := "Config/WindowsClient/GameUserSettings.ini"
	writeFiles(t, base, map[string]string{"Saved/" + ini: "current", "Saved_Legacy/" + ini: "old"})
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel)))
		return string(b)
	}
	aside, copied, err := ResetSaved(context.Background(), base, false)
	if err != nil || !copied || aside != filepath.Join(base, "Saved_Legacy.old") {
		t.Fatalf("%v copied %v aside %q", err, copied, aside)
	}
	if read("Saved_Legacy/"+ini) != "current" || read("Saved_Legacy.old/"+ini) != "old" || read("Saved/"+ini) != "current" {
		t.Fatal("the copy, the old folder or the shared folder is wrong")
	}
	aside, copied, err = ResetSaved(context.Background(), base, true)
	if err != nil || copied || aside != filepath.Join(base, "Saved_Legacy.old-2") {
		t.Fatalf("fresh: %v copied %v aside %q", err, copied, aside)
	}
	if ents, err := os.ReadDir(filepath.Join(base, "Saved_Legacy")); err != nil || len(ents) != 0 || read("Saved_Legacy.old/"+ini) != "old" {
		t.Fatalf("fresh did not leave an empty folder, or an earlier old folder was touched: %v %d", err, len(ents))
	}
	if res, err := CopySaved(context.Background(), base); err != nil || !res.Existing {
		t.Fatalf("the fresh folder was filled again: %v %+v", err, res)
	}
	if _, _, err := ResetSaved(context.Background(), filepath.Join(base, "Saved"), true); err == nil {
		t.Fatal("a folder that is not the game's settings folder was accepted")
	}
}

// TestReplaceCopyKeepsModsAndNeverTakesSteamsFolder: Download Legacy again swaps the fresh download in, keeps the player's mods,
// leaves no second copy, and refuses Steam's own folder and a download of the wrong size (then the old copy is untouched).
func TestReplaceCopyKeepsModsAndNeverTakesSteamsFolder(t *testing.T) {
	l, steamRoot := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	kept := map[string]string{"~mods/Mine_P.pak": "my mod", "Skin_P.pak": "a skin", "Skin_P.sig": "its sig", "Skins/Deep_P.pak": "a skin in a folder",
		"../../Binaries/Win64/dxgi.dll": "ReShade", "../../../DisabledPaks/Off_P.pak": "put aside", "../../../notes.txt": "a note"}
	writeFiles(t, copyRoot, map[string]string{paksRel + "/" + mainPak: "broken", paksRel + "/" + mainSig: "wrong"})
	for rel, text := range kept {
		writeFiles(t, copyRoot, map[string]string{paksRel + "/" + rel: text})
	}
	stage := stagingDir(l)
	legacyTree(t, stage)
	os.RemoveAll(filepath.Join(stage, filepath.FromSlash(modsRel))) // Steam's download has no mods folder
	n, _ := treeBytes(stage)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes = n // the survey counts a download only at the depot's whole size
	ctx := context.Background()
	if _, err := ReplaceCopy(ctx, surveyLibs([]string{l}), copyRoot, "", InstallPlan{Bytes: n + 1}); err == nil || !isLegacyBuild(copyRoot) {
		t.Fatalf("a download of the wrong size was taken, or the copy was touched: %v", err)
	}
	if _, err := ReplaceCopy(ctx, surveyLibs([]string{l}), steamRoot, "", InstallPlan{Bytes: n}); err == nil || antiCheat(steamRoot) == "" {
		t.Fatalf("Steam's own folder was replaced: %v", err)
	}
	res, err := ReplaceCopy(ctx, surveyLibs([]string{l}), copyRoot, "", InstallPlan{Bytes: n})
	if err != nil || !res.Moved {
		t.Fatalf("%v %+v", err, res)
	}
	pak, _ := os.ReadFile(filepath.Join(copyRoot, filepath.FromSlash("TheIsle/Content/Paks/TheIsle-WindowsClient.pak")))
	sig, _ := os.ReadFile(filepath.Join(copyRoot, filepath.FromSlash(paksRel+"/"+mainSig)))
	if len(pak) != 3000 || string(sig) != fakeSig || !fileExists(filepath.Join(filepath.Dir(gameExe(copyRoot)), appIDFile)) {
		t.Fatalf("the fresh game or the Steam file is not in place: pak %d bytes, .sig %q", len(pak), sig)
	}
	for rel, text := range kept {
		if mod, _ := os.ReadFile(filepath.Join(copyRoot, filepath.FromSlash(paksRel+"/"+rel))); string(mod) != text {
			t.Errorf("the mod %s was not kept: %q", rel, mod)
		}
	}
	for _, gone := range []string{stage, copyRoot + ".old"} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: a second copy", gone)
		}
	}
}

func TestCancelAnywhereChangesNothing(t *testing.T) {
	for _, closed := range []bool{false, true} { // Cancel, and closing the window
		l, root := lib(t, "public", false)
		u := &fakeUI{answer: func(c choice) int {
			if closed {
				return -1
			}
			return len(c.Options) - 1
		}}
		if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) {
			t.Fatalf("closed %v finished the setup", closed)
		}
		if _, err := os.Stat(filepath.Join(l, "steamapps", "common", copyName)); err == nil || !isLegacyBuild(root) {
			t.Fatalf("closed %v moved Steam's Legacy folder", closed)
		}
	}
}

// ---- the place and the room ----

// TestInstallScreenRefusesBeforeAnythingMoves: the install screen names the folder and the room. A picked folder that holds other
// files is refused on the screen, and Start without room for Evrima comes back to the screen; Steam's Legacy folder is still where it was.
func TestInstallScreenRefusesBeforeAnythingMoves(t *testing.T) {
	l, root := lib(t, "public", false)
	next := filepath.Join(l, "steamapps", "common", copyName)
	picked := t.TempDir()
	writeFiles(t, filepath.Join(picked, copyName), map[string]string{"photo.jpg": "x"})
	clicks := []int{1, 0, 2} // Change, Start, Cancel
	u := &fakeUI{folder: picked}
	u.answer = func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" {
			i := clicks[0]
			clicks = clicks[1:]
			return i
		}
		return len(c.Options) - 1
	}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.free = func(string) (int64, error) { return 4 << 30, nil }
	if Setup(d) || !isLegacyBuild(root) {
		t.Fatalf("the setup went on without room: %s", u.titles())
	}
	if first := u.asked[0].Text; !strings.Contains(first, "Legacy goes to:\n  "+next) || !strings.Contains(first, "Not enough room on drive") ||
		!strings.Contains(first, "4.0 GB free and Evrima needs about 9 GB") {
		t.Fatalf("the install screen should name the folder and the room:\n%s", first)
	}
	if second := u.asked[1].Text; !strings.Contains(second, "That folder can't be used") || !strings.Contains(second, "Legacy goes to:\n  "+next) {
		t.Fatalf("a folder with other files in it should be refused and the place kept:\n%s", second)
	}
	if len(u.asked) != 3 || !strings.Contains(u.asked[2].Text, "Free up some space, or change the location.") || !fileExists(filepath.Join(picked, copyName, "photo.jpg")) {
		t.Fatalf("Start without room should come back to the install screen, which says what to do: %s", u.titles())
	}
}

// TestLegacyGoesToTheFolderThePlayerPicks: on the same drive it is still one rename; on another drive (stood in here) the game and
// its mods are copied there and the folder next to Steam's is deleted. The place is written down, so a later run finds Legacy
// outside Steam's libraries and can remove it.
func TestLegacyGoesToTheFolderThePlayerPicks(t *testing.T) {
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	for _, otherDrive := range []bool{false, true} {
		l, root := lib(t, "public", false)
		picked := t.TempDir()
		want := filepath.Join(picked, copyName)
		sameDrive = func(a, b string) bool { return !otherDrive || inside(picked, a) == inside(picked, b) }
		cfg, base := steamCfg(t, "123"), filepath.Join(t.TempDir(), "TheIsle")
		changed := false
		u := &fakeUI{folder: picked}
		u.answer = func(c choice) int {
			if c.Title == "Legacy and Evrima Side by Side" && !changed {
				changed = true
				return 1 // Change; the next click is Start
			}
			return pick(map[string]int{"Legacy and Evrima Side by Side": 0})(c)
		}
		if !Setup(setupFor(t, l, u, false, cfg, t.TempDir(), base)) {
			t.Fatalf("other drive %v: %s", otherDrive, u.titles())
		}
		if !isLegacyBuild(want) || !fileExists(filepath.Join(want, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")) {
			t.Fatalf("other drive %v: Legacy and its mods are not in the picked folder", otherDrive)
		}
		for _, gone := range []string{root, filepath.Join(l, "steamapps", "common", copyName)} {
			if _, err := os.Stat(gone); !os.IsNotExist(err) {
				t.Fatalf("other drive %v: %s is still there", otherDrive, gone)
			}
		}
		if (u.waits["Moving Legacy"] > 0) != otherDrive {
			t.Fatalf("other drive %v: the copy ran %d times", otherDrive, u.waits["Moving Legacy"])
		}
		if screen := u.asked[1].Text; !strings.Contains(screen, "Legacy goes to:\n  "+want) || strings.Contains(screen, "Legacy needs about") != otherDrive {
			t.Fatalf("other drive %v: the install screen after the pick:\n%s", otherDrive, screen)
		}
		if b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile)); !strings.Contains(string(b), gameExe(want)) {
			t.Fatal("the Steam entry does not start the game in the picked folder")
		}
		if b, _ := os.ReadFile(filepath.Join(base, placeFile)); strings.TrimSpace(string(b)) != want {
			t.Fatalf("the place was written down as %q", b)
		}
		// a later run: the copy is outside Steam's libraries, found by the place written down; Remove Legacy takes it and the note
		u = &fakeUI{answer: pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 2)}
		if !Setup(setupFor(t, l, u, false, cfg, t.TempDir(), base)) || !strings.Contains(u.titles(), "Legacy Is Installed") {
			t.Fatalf("the later run did not find Legacy: %s", u.titles())
		}
		if _, err := os.Stat(want); !os.IsNotExist(err) || fileExists(filepath.Join(base, placeFile)) {
			t.Fatal("Remove Legacy left the folder or the note of its place")
		}
	}
}

// TestEvrimaPCPutsTheDownloadWhereThePlayerPicks: the finished download goes to the picked folder, and Evrima is not touched.
func TestEvrimaPCPutsTheDownloadWhereThePlayerPicks(t *testing.T) {
	l, root := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(stagingDir(l))
	picked := t.TempDir()
	changed := false
	u := &fakeUI{folder: picked}
	u.answer = func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" && !changed {
			changed = true
			return 1
		}
		return pick(map[string]int{"Legacy and Evrima Side by Side": 0})(c)
	}
	if !Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) {
		t.Fatal(u.titles())
	}
	if !isLegacyBuild(filepath.Join(picked, copyName)) || antiCheat(root) == "" {
		t.Fatal("the download is not in the picked folder, or Evrima was touched")
	}
	if _, err := os.Stat(filepath.Join(l, "steamapps", "common", copyName)); !os.IsNotExist(err) {
		t.Fatal("a Legacy folder was made in the library as well")
	}
}

// TestMoveCopyLeavesTheGameWholeWhenItStops: Steam's own folder is never moved this way, and a move that stops takes its half copy
// away again and leaves the game where it was.
func TestMoveCopyLeavesTheGameWholeWhenItStops(t *testing.T) {
	l, root := lib(t, "evrima", true)
	from := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, from)
	to := filepath.Join(t.TempDir(), copyName)
	s := surveyLibs([]string{l})
	if _, err := MoveCopy(context.Background(), s, root, to, "", InstallPlan{}); err == nil || antiCheat(root) == "" {
		t.Fatal("Steam's own folder was moved")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if arrived, err := MoveCopy(ctx, s, from, to, "", InstallPlan{}); arrived || err == nil || !isLegacyBuild(from) {
		t.Fatalf("a stopped move: arrived %v, %v", arrived, err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatal("a stopped move left a folder behind")
	}
}

func TestRemoveCopyTakesTheEntryOutAndKeepsSteam(t *testing.T) {
	l, root := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg, desk := steamCfg(t, "123"), t.TempDir()
	if _, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(desk, "The Isle Legacy.lnk"), []byte("x"))
	u := &fakeUI{answer: pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 2)}
	if !Setup(setupFor(t, l, u, false, cfg, desk, "")) {
		t.Fatal(u.titles())
	}
	if _, err := os.Stat(copyRoot); !os.IsNotExist(err) {
		t.Fatal("the copy is still there")
	}
	if antiCheat(root) == "" {
		t.Fatal("Steam's folder was touched")
	}
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	if strings.Contains(string(b), "The Isle Legacy") || fileExists(filepath.Join(desk, "The Isle Legacy.lnk")) {
		t.Fatal("the Steam entry or the desktop shortcut is left")
	}
	if err := checkRemovable(surveyLibs([]string{l}), root, ""); err == nil {
		t.Fatal("Steam's own folder counted as removable")
	}
}

// ---- the promise ----

// TestNoNetworkCode: the program cannot download anything, because nothing in it can open a connection.
func TestNoNetworkCode(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == "net" || strings.HasPrefix(p, "net/") || p == "crypto/tls" || p == "os/exec" || p == "plugin" {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}

// TestDeletesOnlyInOnePlace: folders are deleted only in install.go (the removal after the player's yes, and the mods on an untick).
func TestDeletesOnlyInOnePlace(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if !strings.HasSuffix(f, "_test.go") && f != "install.go" && strings.Contains(string(b), "os.RemoveAll(") {
			t.Errorf("%s deletes folders", f)
		}
	}
}

// TestSeveralSteamAccountsTheLastUsedGetsTheEntry: no question on a PC with several Steam accounts; the first of steamDirs (the
// account used last) gets the entry.
func TestSeveralSteamAccountsTheLastUsedGetsTheEntry(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, filepath.Join(l, "steamapps", "common", copyName))
	first, second := steamCfg(t, "111"), steamCfg(t, "222")
	u := &fakeUI{answer: pick(nil, 0)} // ready: Repair Legacy (it adds the entry), Back, then Done
	d := setupFor(t, l, u, false, first, t.TempDir(), "")
	d.steamDirs = func() []string { return []string{first, second} }
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	a, _ := os.ReadFile(filepath.Join(first, shortcutsFile))
	b, _ := os.ReadFile(filepath.Join(second, shortcutsFile))
	if !strings.Contains(string(a), "The Isle Legacy") || strings.Contains(string(b), "The Isle Legacy") || strings.Contains(u.titles(), "Which Steam account?") {
		t.Fatalf("the account used last should get the entry, without a question: first %v, second %v, asked %s",
			strings.Contains(string(a), "The Isle Legacy"), strings.Contains(string(b), "The Isle Legacy"), u.titles())
	}
}

func TestHasSavedFlag(t *testing.T) {
	for opts, want := range map[string]bool{savedFlag: true, "-windowed " + savedFlag: true, savedFlag + "X": false, "": false, "-windowed": false} {
		if hasSavedFlag(opts) != want {
			t.Fatalf("hasSavedFlag(%q) = %v", opts, !want)
		}
	}
}

func TestSentence(t *testing.T) {
	for in, want := range map[string]string{"steam did not answer": "Steam did not answer.", "Done.": "Done.", "ünder way?": "Ünder way?", " ": ""} {
		if got := sentence(errors.New(in)); got != want {
			t.Errorf("sentence(%q) = %q, want %q", in, got, want)
		}
	}
}
