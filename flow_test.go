package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// One test per bug fixed in the setup's flow, named after what must hold now.

// hookUI is a fakeUI that runs a function on every Progress call, before the fake answers.
type hookUI struct {
	*fakeUI
	on func(title string)
}

func (h hookUI) Progress(title, line string, done, total int64) bool {
	h.on(title)
	return h.fakeUI.Progress(title, line, done, total)
}

func shortcutsHave(t *testing.T, cfg, text string) bool {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
	return strings.Contains(string(b), text)
}

// TestUninstallCancelWhileSteamClosesDeletesNothing: Cancel while Steam closes for an uninstall keeps the copy and its entry, and
// Steam, already sent its exit link, is started again.
func TestUninstallCancelWhileSteamClosesDeletesNothing(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	if _, err := AddSteamShortcut(cfg, gameExe(copyRoot)); err != nil {
		t.Fatal(err)
	}
	u := &fakeUI{cancel: "Closing Steam", answer: pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 2)}
	d := setupFor(t, l, u, true, cfg, t.TempDir(), "")
	var pages []string
	d.steam = func(p string) error { pages = append(pages, p); return nil }
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	if !isLegacyBuild(copyRoot) || !shortcutsHave(t, cfg, "The Isle Legacy") {
		t.Fatal("the copy or its Steam entry went although the player cancelled")
	}
	if got := u.titles(); strings.Contains(got, "Uninstalled") || strings.Contains(got, "Couldn't Delete") {
		t.Fatalf("a delete ran: %s", got)
	}
	if got := strings.Join(pages, " "); got != "exit nav/games/details/"+steamAppID {
		t.Fatalf("Steam should get its exit link, then be started again after the cancel, got: %s", got)
	}
}

// TestStoppedCopyToAnotherFolderPicksUp: a copy into the player's folder that was stopped is offered that folder again, so the
// next run picks up where it stopped ("Stopped" says so). The copy's progress starts under the bar's own title.
func TestStoppedCopyToAnotherFolderPicksUp(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(stagingDir(l))
	base := filepath.Join(t.TempDir(), "TheIsle")
	picked := t.TempDir()
	want := filepath.Join(picked, copyName)
	writeFiles(t, want, map[string]string{copyMarker: "x"}) // a folder of ours being filled: no rename into it, a copy
	changed := false
	u := &fakeUI{folder: picked, cancel: "Copying Legacy"}
	u.answer = func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" && !changed {
			changed = true
			return 1 // Change; then Start
		}
		return pick(map[string]int{"Legacy and Evrima Side by Side": 0})(c)
	}
	if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), base)) || asked(u, "Stopped").Title == "" {
		t.Fatalf("the copy was not stopped: %s", u.titles())
	}
	if u.waits["Setting Up Legacy"] != 0 {
		t.Fatalf("the copy starts under another title than its bar: %v", u.waits)
	}
	u = &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	if !Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), base)) {
		t.Fatal(u.titles())
	}
	if first := u.asked[0].Text; !strings.Contains(first, "Legacy goes to:\n  "+want) {
		t.Fatalf("the next run does not offer the folder of the stopped copy:\n%s", first)
	}
	if !isLegacyBuild(want) || fileExists(filepath.Join(want, copyMarker)) {
		t.Fatal("the stopped copy was not finished in its folder")
	}
}

// TestMoveFromSteamRestartsSteamWhenSwitchFails: Steam's record cannot be set to evrima, and Steam is started again anyway.
func TestMoveFromSteamRestartsSteamWhenSwitchFails(t *testing.T) {
	l, _ := lib(t, "public", false)
	odd := "\"AppState\"\n{\n\t\"appid\"\t\t\"376210\"\n\t\"StateFlags\"\t\t\"4\"\n\t\"installdir\"\t\t\"The Isle\"\n}\n" // no UserConfig block
	writeFile(t, manifestPath(filepath.Join(l, "steamapps")), []byte(odd))
	u := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	var pages []string
	d.steam = func(p string) error { pages = append(pages, p); return nil }
	if !Setup(d) {
		t.Fatal(u.titles())
	}
	if got := strings.Join(pages, " "); got != "nav/games/details/"+steamAppID {
		t.Fatalf("Steam should be started once, got: %q", got)
	}
	if r := asked(u, "Legacy Is Installed").Text; strings.Contains(r, "begin downloading Evrima") {
		t.Fatalf("the ready screen claims the switch:\n%s", r)
	}
}

// TestDownloadDoneNotEarly: the download counts as done only when Steam's own staging folder has the whole size for a few polls;
// other libraries' folders and a half download do not end the wait.
func TestDownloadDoneNotEarly(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	other := t.TempDir()
	sample := t.TempDir()
	legacyTree(t, sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	writeFiles(t, stagingDir(other), map[string]string{"junk.bin": strings.Repeat("j", int(legacyBytes))})
	fu := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	pak := filepath.Join(stagingDir(l), filepath.FromSlash("TheIsle/Content/Paks/TheIsle-WindowsClient.pak"))
	u := hookUI{fu, func(title string) {
		if title != "Downloading Legacy" {
			return
		}
		switch fu.waits[title] {
		case 5: // the whole size, but only for fewer looks than doneLooks
			legacyTree(t, stagingDir(l))
		case 5 + doneLooks - 1: // then Steam rewrites a file
			os.Remove(pak)
		case 12: // Steam finishes after a while
			legacyTree(t, stagingDir(l))
		}
	}}
	d := setupFor(t, l, fu, false, steamCfg(t, "1"), t.TempDir(), "")
	d.ui = u
	d.libs = func() []string { return []string{l, other} }
	d.survey = func(extra ...string) Survey { return surveyLibs([]string{l, other}, extra...) }
	d.depot = func() error { // the half download: no pak yet
		legacyTree(t, stagingDir(l))
		os.Remove(pak)
		return nil
	}
	if !Setup(d) || strings.Contains(fu.titles(), "Download Not Finished") || fu.waits["Downloading Legacy"] < 12 {
		t.Fatalf("the wait ended early: %s (%v)", fu.titles(), fu.waits)
	}
	if !isLegacyBuild(filepath.Join(l, "steamapps", "common", copyName)) {
		t.Fatal("no Legacy folder from the download")
	}
}

// TestSameDriveByVolume: two folders on one volume are on one drive, a folder not made yet included.
func TestSameDriveByVolume(t *testing.T) {
	a, b := t.TempDir(), filepath.Join(t.TempDir(), "not", "made yet")
	if volumeID(a) == "" || !sameDrive(a, b) {
		t.Fatalf("volumeID %q and %q", volumeID(a), volumeID(b))
	}
}

// TestSurveyCountsOnlyAWholeDownload: a depot download that looks like Legacy but is not the whole size is not a finished download.
func TestSurveyCountsOnlyAWholeDownload(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	n, _ := treeBytes(stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes = n + 1
	if s := surveyLibs([]string{l}); s.Staging != "" {
		t.Fatal("a download short of the whole size counted as finished")
	}
	legacyBytes = n
	if s := surveyLibs([]string{l}); s.Staging == "" {
		t.Fatal("the whole download was not counted")
	}
}

// TestInstallScreenChecksTheDefaultFolder: the folder offered first is checked like a picked one; Start with it does nothing.
func TestInstallScreenChecksTheDefaultFolder(t *testing.T) {
	l, root := lib(t, "public", false)
	next := filepath.Join(l, "steamapps", "common", copyName)
	writeFiles(t, next, map[string]string{"photo.jpg": "x"})
	clicks := []int{0, 2} // Start, Cancel
	u := &fakeUI{answer: func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" {
			i := clicks[0]
			clicks = clicks[1:]
			return i
		}
		return len(c.Options) - 1
	}}
	if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) || !isLegacyBuild(root) || !fileExists(filepath.Join(next, "photo.jpg")) {
		t.Fatalf("the setup went on into a folder with other files: %s", u.titles())
	}
	if got := u.titles(); got != "Legacy and Evrima Side by Side | Legacy and Evrima Side by Side" || !strings.Contains(u.asked[0].Text, "That folder can't be used") {
		t.Fatalf("the screen should refuse the folder and come back: %s\n%s", got, u.asked[0].Text)
	}
}

// TestFailedDeleteEndsOnTheError: a delete that stopped half way does not show "Legacy Is Installed" again.
func TestFailedDeleteEndsOnTheError(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	f, err := os.Open(filepath.Join(copyRoot, filepath.FromSlash("TheIsle/Content/Paks/TheIsle-WindowsClient.pak"))) // a file in use
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u := &fakeUI{answer: pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 2)}
	ok := Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), ""))
	if isLegacyBuild(copyRoot) {
		t.Skip("this system deleted around the open file; nothing half deleted to test")
	}
	if got := u.titles(); ok || got != "Legacy Is Installed | Uninstall The Isle Legacy? | Couldn't Delete Legacy" {
		t.Fatalf("finished %v after a half delete: %s", ok, got)
	}
}

// TestReplacedText: the Repair screen's line after ReplaceCopy is true for each way it ends.
func TestReplacedText(t *testing.T) {
	for _, c := range []struct {
		res       InstallResult
		err       error
		want, not string
	}{
		{InstallResult{}, context.Canceled, "You cancelled, so Legacy wasn't replaced.", "context"},
		{InstallResult{Moved: true, Arrived: true}, errors.New("the fresh Legacy is in place, but your mods couldn't be moved"), "The fresh Legacy is in place", "wasn't replaced"},
		// copied, not moved: the fresh game is in place all the same, and the download is still on the disk
		{InstallResult{Arrived: true, Leftover: `D:\depot`}, errors.New("the fresh Legacy is in place, but your mods couldn't be moved"), "moved. The Legacy download (about 22 GB) is still in:\n  D:\\depot", "wasn't replaced"},
		{InstallResult{}, errors.New("disk full"), "Legacy wasn't replaced: disk full.", "fresh copy"},
		{InstallResult{OldCopy: `D:\L.old`}, fmt.Errorf("%w; your old Legacy is in D:\\L.old", context.Canceled), "You cancelled, but your old Legacy couldn't be put back. It's in D:\\L.old.", "context"},
		{InstallResult{Moved: true, Arrived: true}, nil, "replaced with a fresh copy", "wasn't"},
	} {
		if got := replacedText(c.res, c.err); !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%v: %q", c.err, got)
		}
	}
}

// TestModsCountInSizes: the uninstall question counts the mods folder, and a move to another drive needs room for the mods only
// while the tick box takes them along.
func TestModsCountInSizes(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	writeFiles(t, copyRoot, map[string]string{modsRel + "/Big_P.pak": strings.Repeat("m", 20000)})
	game, _ := treeBytes(copyRoot)
	mods, _ := treeBytes(filepath.Join(copyRoot, filepath.FromSlash(modsRel)))
	u := &fakeUI{answer: pick(map[string]int{"Uninstall The Isle Legacy?": 1}, 2)}
	Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), ""))
	if q := asked(u, "Uninstall The Isle Legacy?").Text; !strings.Contains(q, "("+humanSize(game+mods)+")") {
		t.Fatalf("the uninstall size leaves the mods out (%s with them):\n%s", humanSize(game+mods), q)
	}

	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	l, root := lib(t, "public", false)
	writeFiles(t, root, map[string]string{modsRel + "/Big_P.pak": strings.Repeat("m", 20000)})
	size, _ := treeBytes(root)
	picked := t.TempDir()
	sameDrive = func(a, b string) bool { return inside(picked, a) == inside(picked, b) }
	clicks := 0
	u = &fakeUI{folder: picked}
	u.answer = func(c choice) int {
		if c.Title != "Legacy and Evrima Side by Side" {
			return pick(nil)(c)
		}
		switch clicks++; clicks {
		case 1:
			return 1 // Change to the other drive
		case 2:
			if !strings.Contains(c.Text, "Not enough room") {
				t.Fatalf("the mods that go along are not counted:\n%s", c.Text)
			}
			*c.Ticked = false
			return 0 // Start, the mods left behind: it fits now
		}
		return 2
	}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.free = func(string) (int64, error) { return size + roomMargin + 10000, nil }
	if !Setup(d) || clicks != 2 {
		t.Fatalf("Start with the mods unticked did not go on: %d clicks, %s", clicks, u.titles())
	}
}

// TestReadyTextPlayLineOnlyWithEntry: "Play it from" only when the entry is in Steam's list; the launch option on its own line.
func TestReadyTextPlayLineOnlyWithEntry(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	d := setupFor(t, l, &fakeUI{}, false, "", t.TempDir(), "")
	d.steamDirs = func() []string { return nil }
	note, listed, closed := d.addToSteamLibrary(root)
	if listed || closed || !strings.HasSuffix(note, "\n  "+savedFlag) {
		t.Fatalf("listed %v closed %v note %q", listed, closed, note)
	}
	if text := d.readyText(root, readyNote{entry: note}); strings.Contains(text, "Play it from") || !strings.Contains(text, savedFlag+"\nLegacy is in") {
		t.Fatalf("the ready screen:\n%s", text)
	}
	if text := d.readyText(root, readyNote{entry: "added.", listed: true}); !strings.Contains(text, "added. Play it from The Isle Legacy") ||
		!strings.Contains(text, `its own folder: AppData\Local\TheIsle\Saved_Legacy.`) || !strings.Contains(text, "keep -saveddirsuffix=Legacy in") {
		t.Fatalf("the ready screen:\n%s", text)
	}
}

// TestNothingChangedOnlyWhenTrue: "Nothing in Steam was changed" only when no old entry was taken out first.
func TestNothingChangedOnlyWhenTrue(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	broken, second := steamCfg(t, "111"), steamCfg(t, "222")
	writeFile(t, filepath.Join(broken, shortcutsFile), []byte("\x00shortcuts\x00\x00x")) // a list this program cannot read
	d := setupFor(t, l, &fakeUI{}, false, broken, t.TempDir(), "")
	d.steamDirs = func() []string { return []string{broken, second} }
	if note, _, _ := d.addToSteamLibrary(root); !strings.Contains(note, "Nothing in Steam was changed.") {
		t.Fatalf("nothing was changed: %q", note)
	}
	gone := filepath.Join(t.TempDir(), copyName)
	legacyTree(t, gone)
	if _, err := AddSteamShortcut(second, gameExe(gone)); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(gone) // an old entry the prune takes out
	note, listed, _ := d.addToSteamLibrary(root)
	if listed || !strings.Contains(note, "Couldn't add") || strings.Contains(note, "Nothing in Steam was changed") || shortcutsHave(t, second, "The Isle Legacy") {
		t.Fatalf("listed %v, note %q", listed, note)
	}
}

// TestRepairLabelsAFolderThatIsNotLegacy: a copy that is no longer the Legacy build is not reported as a file that couldn't be written.
func TestRepairLabelsAFolderThatIsNotLegacy(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	os.Remove(filepath.Join(root, filepath.FromSlash("TheIsle/Content/Paks/TheIsle-WindowsClient.pak")))
	u := &fakeUI{answer: pick(nil)}
	setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "").repair(root)
	if r := asked(u, "Repair The Isle Legacy").Text; !strings.Contains(r, "Game files: couldn't be checked") || strings.Contains(r, "couldn't be written") {
		t.Fatalf("the repair screen:\n%s", r)
	}
}

// TestRepairChecksTheMainGameFile: the game stops with "Failed to open descriptor file" when its main pak or that pak's .sig is not
// the real one. Repair names the file, puts the .sig back from a mod's copy, and touches nothing else.
func TestRepairChecksTheMainGameFile(t *testing.T) {
	const paks, modSig = "TheIsle/Content/Paks/", modsRel + "/sub/Mod_P.sig"
	whole := strings.Repeat("g", 3000)
	for name, c := range map[string]struct {
		files map[string]string // written over the game; "" = deleted
		want  string            // on the Repair screen
		sig   string            // the main .sig afterwards
	}{
		"all fine":                 {nil, "Nothing needed fixing.", fakeSig},
		"sig gone, a mod has it":   {map[string]string{paks + mainSig: "", modSig: fakeSig}, "It's fixed now.", fakeSig},
		"sig wrong, a mod has it":  {map[string]string{paks + mainSig: "other", modSig: fakeSig}, "It's fixed now.", fakeSig},
		"sig gone, no copy":        {map[string]string{paks + mainSig: "", modSig: "other"}, mainSig + " is missing or damaged", ""},
		"pak gone":                 {map[string]string{paks + mainPak: "", paks + "Mod_P.pak": pakBytes(9)}, mainPak + " is missing", fakeSig},
		"pak cut off":              {map[string]string{paks + mainPak: whole[:100]}, mainPak + " is damaged or incomplete", fakeSig},
		"pak whole size, not done": {map[string]string{paks + mainPak: whole}, mainPak + " is damaged or incomplete", fakeSig},
		"another game file's pak":  {map[string]string{paks + mainPak: pakBytes(9)}, mainPak + " is damaged or incomplete", fakeSig},
		"pak damaged inside":       {map[string]string{paks + mainPak: "x" + fakePak[1:]}, mainPak + " is damaged. Reinstall", fakeSig},
		"damaged, sig from a mod":  {map[string]string{paks + mainPak: "x" + fakePak[1:], paks + mainSig: "", modSig: fakeSig}, "It's fixed now.\n" + mainPak + " is damaged. Reinstall", fakeSig},
		"Evrima mods, the pak":     {map[string]string{paks + "New_P.pak": pakBytes(11), paks + "New_P.sig": "s"}, "Evrima mods in it: New_P.pak, New_P.sig. Take them out", fakeSig},
		"Evrima mods, containers":  {map[string]string{paks + "Io_P.utoc": "io", paks + "Io_P.ucas": "io", modsRel + "/Old_P.pak": pakBytes(11), modsRel + "/b_P.pak": pakBytes(11)}, "and 1 more", fakeSig},
		"pak bad, sig stays as is": {map[string]string{paks + mainPak: whole, paks + mainSig: "other", modSig: fakeSig}, mainPak + " is damaged", "other"},
	} {
		t.Run(name, func(t *testing.T) {
			l, _ := lib(t, "evrima", true)
			root, cfg := filepath.Join(l, "steamapps", "common", copyName), steamCfg(t, "1")
			legacyTree(t, root)
			setupFor(t, l, &fakeUI{answer: pick(nil)}, true, cfg, t.TempDir(), "").repair(root) // the entry and steam_appid.txt are in
			for rel, body := range c.files {
				if body == "" {
					os.Remove(filepath.Join(root, filepath.FromSlash(rel)))
				} else {
					writeFiles(t, root, map[string]string{rel: body})
				}
			}
			u := &fakeUI{answer: pick(nil)}
			setupFor(t, l, u, true, cfg, t.TempDir(), "").repair(root)
			r := asked(u, "Repair The Isle Legacy").Text
			if !strings.Contains(r, c.want) || (c.files != nil && strings.Contains(r, "Nothing needed fixing.")) {
				t.Errorf("the repair screen does not say %q:\n%s", c.want, r)
			}
			if b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(paks+mainSig))); string(b) != c.sig {
				t.Errorf("the main .sig is %q, want %q", b, c.sig)
			}
		})
	}
}

// TestScanMainPak: a wrong byte anywhere in the main game file is found, a whole one is not accused, and Cancel goes back.
func TestScanMainPak(t *testing.T) {
	defer func(n int64, h string) { mainPakBytes, mainSigSHA = n, h }(mainPakBytes, mainSigSHA)
	pak := []byte(strings.Repeat("The Isle", 300_000)) // 2.4 MB: two whole reads and a part, the last piece cut short
	sig, root := useMainPak(pak), t.TempDir()
	scan := func(at int) error {
		b := slices.Clone(pak)
		if at >= 0 {
			b[at]++
		}
		writeFiles(t, root, map[string]string{paksRel + "/" + mainPak: string(b), paksRel + "/" + mainSig: sig})
		return scanMainPak(context.Background(), root, func(int64, int64, string) {})
	}
	if err := scan(-1); err != nil {
		t.Errorf("a whole file: %v", err)
	}
	for _, at := range []int{0, 65535, 65536, 1<<20 - 1, 1 << 20, 2_000_000, len(pak) - 1} {
		if err := scan(at); err != errPakDamaged {
			t.Errorf("byte %d is wrong, the scan said: %v", at, err)
		}
	}
}

// TestRepairCancelledWhileChecking: Cancel on the long check still leads to the Repair screen and its two bigger fixes; nothing is
// called fine.
func TestRepairCancelledWhileChecking(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	u := &fakeUI{answer: pick(nil), cancel: "Checking Legacy"}
	if r := setupFor(t, l, u, true, steamCfg(t, "1"), t.TempDir(), "").repair(root); r != "" || strings.Contains(asked(u, "Repair The Isle Legacy").Text, "Nothing needed") {
		t.Fatalf("after Cancel: %q, screens %s", r, u.titles())
	}
}

// TestLeftoverLegacyIsNotCalledInstalled: a Legacy folder without its main game file (its programs and a mod are left) is not put into
// Steam, which would only restart Steam. The program says what is wrong; Reinstall downloads the game, mods kept, and goes on as usual.
func TestLeftoverLegacyIsNotCalledInstalled(t *testing.T) {
	for _, reinstall := range []bool{false, true} {
		l, _ := lib(t, "evrima", true)
		root, sample := filepath.Join(l, "steamapps", "common", copyName), t.TempDir()
		legacyTree(t, sample)
		os.RemoveAll(filepath.Join(sample, filepath.FromSlash(modsRel)))
		defer func(b int64) { legacyBytes = b }(legacyBytes)
		legacyBytes, _ = treeBytes(sample)
		legacyTree(t, root)
		os.Remove(filepath.Join(root, filepath.FromSlash(paksRel+"/"+mainPak)))
		writeFiles(t, root, map[string]string{paksRel + "/Skin_P.pak": "a skin"})
		answers, downloads := map[string]int{"Legacy Can't Start": 2, "Reinstall Legacy": 0}, 0
		if reinstall {
			answers["Legacy Can't Start"] = 0
		}
		cfg, u := steamCfg(t, "1"), &fakeUI{answer: pick(answers)}
		d := setupFor(t, l, u, false, cfg, t.TempDir(), "")
		d.depot = func() error {
			downloads++
			stage := stagingDir(l)
			legacyTree(t, stage)
			return os.RemoveAll(filepath.Join(stage, filepath.FromSlash(modsRel)))
		}
		done := Setup(d)
		if text := asked(u, "Legacy Can't Start").Text; !strings.Contains(text, mainPak+" is missing") {
			t.Fatalf("the screen does not say what is wrong: %q (%s)", text, u.titles())
		}
		_, broken := checkMainPak(root)
		if done != reinstall || broken == reinstall || (downloads == 1) != reinstall || inSteamLibrary(cfg, gameExe(root)) != reinstall {
			t.Errorf("reinstall %v: done %v, still broken %v, downloads %d, in Steam %v; %s", reinstall, done, broken, downloads, inSteamLibrary(cfg, gameExe(root)), u.titles())
		}
		if said := strings.Contains(u.asked[len(u.asked)-1].Text, "replaced with a fresh copy"); said != reinstall {
			t.Errorf("reinstall %v, and the last screen says so: %v", reinstall, said)
		}
		if !fileExists(filepath.Join(root, filepath.FromSlash(paksRel+"/Skin_P.pak"))) {
			t.Errorf("reinstall %v: the mod is gone", reinstall)
		}
	}
}

// TestMissingSigIsFixedAndSaid: opening the program puts the main .sig back from a mod's copy, and the ready screen says so.
func TestMissingSigIsFixedAndSaid(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	sig := filepath.Join(root, filepath.FromSlash(paksRel+"/"+mainSig))
	os.Remove(sig)
	writeFiles(t, root, map[string]string{paksRel + "/Skin_P.sig": fakeSig})
	u := &fakeUI{answer: pick(nil)}
	Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), ""))
	if text := asked(u, "Legacy Is Installed").Text; !fileExists(sig) || !strings.Contains(text, "It's fixed now.") {
		t.Fatalf("fixed %v, said:\n%s", fileExists(sig), text)
	}
}

// TestCheckRemovable: what may be deleted, and why not.
func TestCheckRemovable(t *testing.T) {
	l, steamRoot := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	notLegacy := filepath.Join(t.TempDir(), copyName)
	writeFiles(t, notLegacy, map[string]string{"photo.jpg": "x"})
	_, recorded := lib(t, "public", false) // a Legacy folder with Steam's install record, in another library
	// folders the player named
	steamFiles, mixed := filepath.Join(t.TempDir(), "Old Isle"), filepath.Join(t.TempDir(), "Old Isle")
	legacyTree(t, steamFiles)
	writeFiles(t, steamFiles, map[string]string{"runasadmin.vdf": "x", "installscript.vdf": "x"})
	legacyTree(t, mixed)
	writeFiles(t, mixed, map[string]string{"runasadmin.vdf": "x", "photo.jpg": "x"})
	s := surveyLibs([]string{l})
	s.Copies = append(s.Copies, notLegacy, recorded, steamFiles, mixed)
	for _, c := range []struct {
		name, root, self, want string
	}{
		{"a separate copy", copyRoot, "", ""},
		{"this program inside it", copyRoot, filepath.Join(copyRoot, "x.exe"), "running from inside"},
		{"Steam's own install", steamRoot, "", "not one of the Legacy copies"},
		{"not the Legacy build", notLegacy, "", "not the Legacy build"},
		{"Steam's record", recorded, "", "Steam has an install record"},
		{"the player's folder, with Steam's own files", steamFiles, "", ""},
		{"the player's folder, with a file of theirs", mixed, "", "other things in it too (photo.jpg)"},
		{"not in the survey", filepath.Join(t.TempDir(), copyName), "", "not one of the Legacy copies"},
	} {
		err := checkRemovable(s, c.root, c.self)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	s.Copies = append(s.Copies, steamRoot) // even when a survey lists it, Steam's own folder is refused
	if err := checkRemovable(s, steamRoot, ""); err == nil || !strings.Contains(err.Error(), "Steam's own install") {
		t.Errorf("Steam's own install listed as a copy: %v", err)
	}
}

// TestFixSettingsViaRepair: Repair > Fix Settings > Reset to default sets Legacy's settings aside and says where.
func TestFixSettingsViaRepair(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	base := filepath.Join(t.TempDir(), "TheIsle")
	ini := "Config/WindowsClient/GameUserSettings.ini"
	writeFiles(t, base, map[string]string{"Saved/" + ini: "current", "Saved_Legacy/" + ini: "broken"})
	repairs := 0
	u := &fakeUI{}
	u.answer = func(c choice) int {
		switch c.Title {
		case "Repair The Isle Legacy":
			if repairs++; repairs == 1 {
				return 0 // Fix Settings
			}
		case "Fix Settings":
			return 1 // Reset to default
		}
		return len(c.Options) - 1
	}
	setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), base).repair(root)
	r := asked(u, "Repair The Isle Legacy").Text
	if !strings.Contains(r, "Legacy starts with default settings next time.") || !strings.Contains(r, filepath.Join(base, "Saved_Legacy.old")) {
		t.Fatalf("the repair screen after Fix Settings:\n%s", r)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "Saved_Legacy.old", filepath.FromSlash(ini))); string(b) != "broken" {
		t.Fatal("the old settings were not kept as a backup")
	}
}

// clicks answers the install screen with the given buttons in turn (then Cancel), and any other screen with its last button.
func clicks(order ...int) func(choice) int {
	return func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" && len(order) > 0 {
			i := order[0]
			order = order[1:]
			return i
		}
		return len(c.Options) - 1
	}
}

// TestResumeRoomCountsWhatIsLeft: a stopped copy on another drive needs room only for what it still lacks, so a nearly full drive
// still lets Start pick it up.
func TestResumeRoomCountsWhatIsLeft(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(stagingDir(l))
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	sameDrive = func(a, b string) bool { return false }
	dest := filepath.Join(l, "steamapps", "common", copyName)
	if err := copyTree(context.Background(), stagingDir(l), dest, nil); err != nil { // the stopped copy had written everything
		t.Fatal(err)
	}
	writeFiles(t, dest, map[string]string{copyMarker: "x"})
	u := &fakeUI{answer: clicks(0)}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.free = func(string) (int64, error) { return roomMargin + 100, nil } // less than the whole game, more than what is left
	if !Setup(d) || strings.Contains(u.asked[0].Text, "Not enough room") || !isLegacyBuild(dest) || fileExists(filepath.Join(dest, copyMarker)) {
		t.Fatalf("the stopped copy was not picked up: %s\n%s", u.titles(), u.asked[0].Text)
	}
}

// TestDownloadRoomCountsWhatIsThere: a stopped download needs room only for the rest, on the install screen and when it starts.
func TestDownloadRoomCountsWhatIsThere(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	have, _ := treeBytes(stagingDir(l))
	legacyBytes = have + 50 // 50 bytes still to come
	u := &fakeUI{answer: clicks(0), cancel: "Downloading Legacy"}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.free = func(string) (int64, error) { return roomMargin + 100, nil }
	Setup(d)
	if got := u.titles(); strings.Contains(got, "Not Enough Room") || strings.Contains(u.asked[0].Text, "Not enough room") || u.waits["Downloading Legacy"] == 0 {
		t.Fatalf("the download was refused for room it already has: %s\n%s", got, u.asked[0].Text)
	}
}

// TestDownloadWithExtraFilesStops: a download folder that holds still above Legacy's size says so and names the folder.
func TestDownloadWithExtraFilesStops(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(stagingDir(l))
	writeFiles(t, stagingDir(l), map[string]string{"old.bin": "left from another download"})
	u := &fakeUI{answer: clicks(0)}
	if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) {
		t.Fatal("finished with a download that is not Legacy's")
	}
	if c := asked(u, "Download Has Extra Files"); !strings.Contains(c.Text, stagingDir(l)) {
		t.Fatalf("no word about the extra files: %s", u.titles())
	}
}

// TestFat32RefusedOnTheInstallScreen: a drive that cannot hold Legacy's biggest file is refused under the folder box, before Start
// does anything.
func TestFat32RefusedOnTheInstallScreen(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	defer func(f func(string) (string, error)) { volumeFileSystem = f }(volumeFileSystem)
	volumeFileSystem = func(string) (string, error) { return "FAT32", nil }
	u := &fakeUI{answer: clicks(0)}
	if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) || u.waits["Downloading Legacy"] != 0 {
		t.Fatalf("the setup went on to a FAT32 drive: %s", u.titles())
	}
	if got := u.titles(); got != "Legacy and Evrima Side by Side | Legacy and Evrima Side by Side" || !strings.Contains(u.asked[0].Text, "can't hold files over 4 GB") {
		t.Fatalf("the screen should refuse the drive and come back: %s\n%s", got, u.asked[0].Text)
	}
}

// TestCancelWinsWhenSteamClosesMeanwhile: a Cancel clicked while Steam was closing counts, though Steam closed; Steam is started again.
func TestCancelWinsWhenSteamClosesMeanwhile(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	fu := &fakeUI{}
	d := setupFor(t, l, fu, true, steamCfg(t, "1"), t.TempDir(), "")
	d.ui = hookUI{fu, func(title string) {
		if fu.waits[title] == 1 { // the Cancel is clicked after the first look; the front end keeps answering it
			fu.cancel = title
		}
	}}
	looks := 0
	d.steamRunning = func() bool { looks++; return looks == 1 }
	var pages []string
	d.steam = func(p string) error { pages = append(pages, p); return nil }
	if d.waitSteamClosed() {
		t.Fatal("the Cancel was lost because Steam closed")
	}
	if got := strings.Join(pages, " "); got != "exit nav/games/details/"+steamAppID {
		t.Fatalf("Steam should be started again after the cancel, got: %s", got)
	}
}

// TestMoveCopyStoppedSaysWhatIsLeft: a stopped move into a folder that was already there says part of the copy is in it.
func TestMoveCopyStoppedSaysWhatIsLeft(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	from := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, from)
	for _, existed := range []bool{true, false} {
		to := filepath.Join(t.TempDir(), copyName)
		if existed {
			if err := os.MkdirAll(to, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		u := &fakeUI{cancel: "Moving Legacy"}
		root, note := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "").moveCopy(from, to)
		if root != from || !isLegacyBuild(from) {
			t.Fatalf("a stopped move: root %s", root)
		}
		if got := strings.Contains(note, "Part of the copy is still in "+to); got != existed {
			t.Errorf("folder there before %v: %q", existed, note)
		}
	}
}

// TestMoveCopyOneBar: the game and its mods fill one bar: its total never changes and it never goes back.
func TestMoveCopyOneBar(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	from := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, from)
	to := filepath.Join(t.TempDir(), copyName)
	var last, total int64
	prog := func(done, all int64, file string) {
		if total == 0 {
			total = all
		}
		if all != total || done < last {
			t.Fatalf("the bar went from %d to %d of %d (total was %d)", last, done, all, total)
		}
		last = done
	}
	if arrived, err := MoveCopy(context.Background(), surveyLibs([]string{l}), from, to, "", InstallPlan{Progress: prog}); !arrived || err != nil {
		t.Fatal(arrived, err)
	}
	if game, _ := treeBytes(to); last != total || total <= game {
		t.Fatalf("the bar ended at %d of %d; the game alone is %d", last, total, game)
	}
}

// TestCancelAtTheEndKeepsTheGame: a Cancel in the last checks is seen before anything is deleted.
func TestCancelAtTheEndKeepsTheGame(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	from := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, from)
	to := filepath.Join(t.TempDir(), copyName)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prog := func(done, total int64, file string) {
		if file == checkingLine {
			cancel()
		}
	}
	if arrived, err := MoveCopy(ctx, surveyLibs([]string{l}), from, to, "", InstallPlan{Progress: prog}); arrived || !errors.Is(err, context.Canceled) || !isLegacyBuild(from) {
		t.Fatalf("a Cancel at the end: arrived %v, %v", arrived, err)
	}
}

// TestBarLooksForCancel: the bar asks the front end at each step per mille, after a quarter second without one, and always at the end.
func TestBarLooksForCancel(t *testing.T) {
	u := &fakeUI{}
	bar := setupDeps{ui: u}.bar("Copying Legacy", func() {})
	looks := func() int { return u.waits["Copying Legacy"] }
	bar(50, 100, "a")
	bar(50, 100, "a")
	if looks() != 1 {
		t.Fatalf("same step twice: %d looks", looks())
	}
	time.Sleep(260 * time.Millisecond)
	bar(50, 100, "a")
	bar(100, 100, "b")
	bar(100, 100, checkingLine)
	if looks() != 4 {
		t.Fatalf("after a pause and at the end: %d looks, want 4", looks())
	}
}

// TestSteamEntryHasTheGameIcon: a new entry gets the game program as its icon, and an entry with an empty icon gets it too.
func TestSteamEntryHasTheGameIcon(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "1")
	exe := gameExe(copyRoot)
	icon := func() string {
		b, _ := os.ReadFile(filepath.Join(cfg, shortcutsFile))
		kids, _ := parseVDF(b)
		_, list := shortcutList(kids)
		return entryField(list[0], "icon")
	}
	if _, err := AddSteamShortcut(cfg, exe); err != nil || icon() != exe {
		t.Fatalf("new entry: %v, icon %q", err, icon())
	}
	old := newShortcutEntry(0, exe)
	for i := range old.kids {
		if old.kids[i].is("icon") {
			old.kids[i].str = ""
		}
	}
	writeFile(t, filepath.Join(cfg, shortcutsFile), writeVDF([]vdfKV{{key: "shortcuts", kind: 0, kids: []vdfKV{old}}}))
	if res, err := AddSteamShortcut(cfg, exe); err != nil || !res.Existing || res.Fixed || icon() != exe {
		t.Fatalf("an entry with no icon: %v %+v, icon %q", err, res, icon())
	}
}

// TestBrowseLocalFilesFindsTheFolder: Steam opens the entry's folder text as it stands, so an entry with quotes around it (up to 0.1.3)
// loses them in Repair, also when Steam writes its old list back as it closes. A folder the player set stays.
func TestBrowseLocalFilesFindsTheFolder(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	cfg, exe := steamCfg(t, "1"), gameExe(root)
	file, dir := filepath.Join(cfg, shortcutsFile), filepath.Dir(exe)
	put := func(start string) []byte {
		e := newShortcutEntry(0, exe)
		for i := range e.kids {
			if e.kids[i].is("StartDir") {
				e.kids[i].str = start
			}
		}
		b := writeVDF([]vdfKV{{key: "shortcuts", kind: 0, kids: []vdfKV{e}}})
		writeFile(t, file, b)
		return b
	}
	start := func() string {
		b, _ := os.ReadFile(file)
		kids, _ := parseVDF(b)
		_, list := shortcutList(kids)
		return entryField(list[0], "StartDir")
	}
	old := put(`"` + dir + `"`)
	d := setupFor(t, l, &fakeUI{}, true, cfg, t.TempDir(), "")
	open := true
	d.steamRunning = func() bool {
		if open {
			open = false
			return true
		}
		writeFile(t, file, old) // Steam's own list, as it closes
		return false
	}
	note, listed, closed := d.addToSteamLibrary(root)
	if start() != dir+string(filepath.Separator) || !listed || !closed || note != "Steam's Browse local files now works for The Isle Legacy." {
		t.Fatalf("folder %q, listed %v, closed %v, said %q", start(), listed, closed, note)
	}
	if note, _, _ := d.addToSteamLibrary(root); note != entryThere {
		t.Fatalf("the second time: %q", note)
	}
	for _, own := range []string{dir, `"C:\Games"`, "", dir + string(filepath.Separator)} {
		put(own)
		if res, err := AddSteamShortcut(cfg, exe); err != nil || res.FolderFixed || start() != own {
			t.Fatalf("%q became %q: %+v %v", own, start(), res, err)
		}
	}
}

// TestDamagedLegacyIsNotAllSet: after Repair's full check found damage, the ready screen says so on every round instead of "all set",
// and a Reinstall ends that.
func TestDamagedLegacyIsNotAllSet(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root, sample := filepath.Join(l, "steamapps", "common", copyName), t.TempDir()
	legacyTree(t, sample)
	os.RemoveAll(filepath.Join(sample, filepath.FromSlash(modsRel)))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	legacyTree(t, root)
	writeFiles(t, root, map[string]string{paksRel + "/" + mainPak: "x" + fakePak[1:]})
	repairs, answer := 0, pick(map[string]int{"Reinstall Legacy": 0}, 0, 1, 0) // Repair, the shortcut, Repair with a Reinstall
	u := &fakeUI{}
	u.answer = func(c choice) int {
		if c.Title == "Repair The Isle Legacy" {
			if repairs++; repairs == 2 {
				return 1
			}
		}
		return answer(c)
	}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.depot = func() error {
		legacyTree(t, stagingDir(l))
		return os.RemoveAll(filepath.Join(stagingDir(l), filepath.FromSlash(modsRel)))
	}
	Setup(d)
	var ends []string
	for _, c := range u.asked {
		if c.Title == "Legacy Is Installed" {
			ends = append(ends, c.Text[strings.LastIndex(c.Text, "\n")+1:])
		}
	}
	const all, bad = "You're all set. It's now safe to press Done.", mainPak + " is damaged. Reinstall Legacy replaces it. It's under Repair The Isle Legacy."
	if want := []string{all, bad, bad, all}; !slices.Equal(ends, want) {
		t.Fatalf("the ready screens end with\n%s", strings.Join(ends, "\n"))
	}
}

// TestEvrimaModsDoNotHideLegacy: Evrima's containers among the mods leave Legacy recognised; Evrima itself, and a folder without
// Legacy's main file, are not Legacy.
func TestEvrimaModsDoNotHideLegacy(t *testing.T) {
	root := t.TempDir()
	legacyTree(t, root)
	writeFiles(t, root, map[string]string{paksRel + "/Io_P.utoc": "io", paksRel + "/Io_P.ucas": "io"})
	if !isLegacyBuild(root) {
		t.Error("an Evrima mod in Paks hides Legacy")
	}
	writeFiles(t, root, map[string]string{paksRel + "/global.utoc": "io"})
	if isLegacyBuild(root) {
		t.Error("Evrima's own containers count as Legacy")
	}
	os.Remove(filepath.Join(root, filepath.FromSlash(paksRel+"/global.utoc")))
	os.Rename(filepath.Join(root, filepath.FromSlash(paksRel+"/"+mainPak)), filepath.Join(root, filepath.FromSlash(paksRel+"/pakchunk0-WindowsClient.pak")))
	if isLegacyBuild(root) {
		t.Error("Evrima's paks count as Legacy")
	}
}

// TestNewerLegacyIsNotCalledDamaged: a Legacy newer than this program has another main file with its own .sig, both whole.
func TestNewerLegacyIsNotCalledDamaged(t *testing.T) {
	root := t.TempDir()
	legacyTree(t, root)
	writeFiles(t, root, map[string]string{paksRel + "/" + mainPak: "newer" + fakePak, paksRel + "/" + mainSig: "newer"})
	if line, broken := checkMainPak(root); line != "" || broken {
		t.Errorf("a newer Legacy: %q", line)
	}
	writeFiles(t, root, map[string]string{paksRel + "/" + mainPak: "newer" + fakePak[:100]})
	if _, broken := checkMainPak(root); !broken {
		t.Error("a newer Legacy that is cut off counts as whole")
	}
}

// TestCutOffLegacyIsNotTaken: Steam's own Legacy without its whole main file is left to Steam's Verify, nothing moved, but only while
// Steam is on Legacy: set to Evrima, Verify would bring Evrima, so Legacy moves and the ready screen names Reinstall. The player's own
// one ("I Already Have Legacy") gets the screen with Reinstall, which knows the folder.
func TestCutOffLegacyIsNotTaken(t *testing.T) {
	l, steamRoot := lib(t, "public", false)
	writeFiles(t, steamRoot, map[string]string{paksRel + "/" + mainPak: fakePak[:100]})
	u := &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	if Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")) || u.titles() != "Legacy Can't Start" || !isLegacyBuild(steamRoot) ||
		!strings.Contains(u.asked[0].Text, "Verify integrity of game files") {
		t.Fatalf("Steam's Legacy, cut off: %s", u.titles())
	}

	l, steamRoot = lib(t, "evrima", false) // Legacy's files, and Steam already set to Evrima
	writeFiles(t, steamRoot, map[string]string{paksRel + "/" + mainPak: fakePak[:100]})
	u = &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 0})}
	if done := Setup(setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")); !done || strings.Contains(u.titles(), "Can't Start") ||
		!strings.HasSuffix(asked(u, "Legacy Is Installed").Text, "Reinstall Legacy replaces it. It's under Repair The Isle Legacy.") {
		t.Fatalf("a cut-off Legacy with Steam on Evrima: %s\n%s", u.titles(), u.asked[len(u.asked)-1].Text)
	}

	l, _ = lib(t, "evrima", true)
	own := filepath.Join(t.TempDir(), "My Legacy")
	legacyTree(t, own)
	writeFiles(t, own, map[string]string{paksRel + "/" + mainPak: fakePak[:100]})
	sample, cfg := t.TempDir(), steamCfg(t, "1")
	legacyTree(t, sample)
	os.RemoveAll(filepath.Join(sample, filepath.FromSlash(modsRel)))
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	u = &fakeUI{answer: pick(map[string]int{"Legacy and Evrima Side by Side": 2, "Legacy Can't Start": 0, "Reinstall Legacy": 0}), folder: own}
	d := setupFor(t, l, u, false, cfg, t.TempDir(), filepath.Join(t.TempDir(), "TheIsle"))
	d.depot = func() error {
		legacyTree(t, stagingDir(l))
		return os.RemoveAll(filepath.Join(stagingDir(l), filepath.FromSlash(modsRel)))
	}
	if _, broken := checkMainPak(own); !broken || !Setup(d) || !inSteamLibrary(cfg, gameExe(own)) || strings.Contains(u.titles(), "Add The Isle Legacy") {
		t.Fatalf("the player's own Legacy, cut off: %s\n%s", u.titles(), u.asked[len(u.asked)-1].Text)
	}
	if line, broken := checkMainPak(own); broken {
		t.Fatalf("after the Reinstall: %s", line)
	}
}

// TestUpdateWaitingInSteam: an Evrima whose update waits in Steam is installed all the same, and the setup goes on; one Steam is working
// on, and a Legacy that may be turning into Evrima, are waited for.
func TestUpdateWaitingInSteam(t *testing.T) {
	for _, c := range []struct {
		flags  string
		evrima bool
		want   bool
	}{{"4", true, true}, {"6", true, true}, {"518", true, true}, {"1030", true, false}, {"1026", true, false}, {"6", false, false}, {"4", false, true}} {
		l, _ := lib(t, "evrima", c.evrima)
		acfFile := manifestPath(filepath.Join(l, "steamapps"))
		writeFile(t, acfFile, []byte(strings.Replace(acf("The Isle", "evrima"), "\"4\"", "\""+c.flags+"\"", 1)))
		if s := surveyLibs([]string{l}); s.Steam == nil || s.Steam.Complete != c.want {
			t.Errorf("StateFlags %s, Evrima %v: %+v", c.flags, c.evrima, s.Steam)
		}
	}
}

// TestStoppedDownloadIsToldAgain: a download that has begun and then stands still, with Steam open all the time, is given to Steam
// again, and goes on.
func TestStoppedDownloadIsToldAgain(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	sample := t.TempDir()
	legacyTree(t, sample)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes, _ = treeBytes(sample)
	u, told := &fakeUI{answer: pick(nil)}, 0
	d := setupFor(t, l, u, true, steamCfg(t, "1"), t.TempDir(), "")
	d.clip = func(string) error { t.Error("the player was asked to paste"); return nil }
	d.depot = func() error {
		if told++; told == 1 {
			writeFiles(t, stagingDir(l), map[string]string{"TheIsle.exe": "launcher"})
		} else {
			legacyTree(t, stagingDir(l))
		}
		return nil
	}
	if _, ok := d.downloadLegacy(); !ok || told != 2 || u.waits["Downloading Legacy"] < stillLooks {
		t.Fatalf("downloaded %v, Steam was told %d times, %d looks", ok, told, u.waits["Downloading Legacy"])
	}
}

// TestReinstallSaysNoRoomFirst: a Reinstall that has to copy to another drive without room for a second Legacy says so before the
// download, not after it.
func TestReinstallSaysNoRoomFirst(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	sameDrive = func(a, b string) bool { return false }
	u := &fakeUI{answer: pick(map[string]int{"Reinstall Legacy": 0})}
	d := setupFor(t, l, u, true, steamCfg(t, "1"), t.TempDir(), "")
	d.free = func(string) (int64, error) { return 5 << 30, nil }
	d.depot = func() error { t.Error("Legacy was downloaded without the room for it"); return nil }
	said, replaced := d.downloadAgain(root)
	if replaced || !strings.Contains(said, "Not enough room") || strings.Contains(said, "change the location") || len(u.asked) > 0 {
		t.Fatalf("said %q; screens %s", said, u.titles())
	}
}

// TestUninstallNamesWhatElseGoes: the question for the folder this program made names what is in it besides Legacy.
func TestUninstallNamesWhatElseGoes(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	root := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, root)
	writeFiles(t, root, map[string]string{"DisabledPaks/Off_P.pak": "x", "runasadmin.vdf": "x"})
	u := &fakeUI{answer: pick(nil)}
	setupFor(t, l, u, true, steamCfg(t, "1"), t.TempDir(), "").removeCopy(root)
	if text := asked(u, "Uninstall The Isle Legacy?").Text; !strings.Contains(text, "deleted with it: DisabledPaks.") {
		t.Fatalf("the question:\n%s", text)
	}
}

// TestReadOnlyAppIDIsFine: a steam_appid.txt that is already right isn't written again, so a read-only one stops nothing.
func TestReadOnlyAppIDIsFine(t *testing.T) {
	root := t.TempDir()
	legacyTree(t, root)
	file := filepath.Join(filepath.Dir(gameExe(root)), appIDFile)
	writeFile(t, file, []byte(steamAppID+"\r\n"))
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(file, 0o644)
	if err := writeAppID(root); err != nil {
		t.Fatal(err)
	}
}
