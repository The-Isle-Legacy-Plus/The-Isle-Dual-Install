package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMoveCopyKeepsThePlayersFolder: a move into a folder that was already there and stops leaves that folder; Cancel while the
// mods are copied keeps the game in from and takes away the folder the move made.
func TestMoveCopyKeepsThePlayersFolder(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	from := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, from)
	s := surveyLibs([]string{l})
	to := filepath.Join(t.TempDir(), copyName)
	if err := os.Mkdir(to, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if arrived, err := MoveCopy(ctx, s, from, to, "", InstallPlan{}); arrived || err == nil {
		t.Fatalf("a stopped move: arrived %v, %v", arrived, err)
	}
	if _, err := os.Stat(to); err != nil || !isLegacyBuild(from) {
		t.Fatal("the player's folder was deleted, or the game left from")
	}

	to2 := filepath.Join(t.TempDir(), copyName)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	p := InstallPlan{Progress: func(done, total int64, file string) {
		if strings.HasSuffix(file, "Quick_Connect_P.pak") { // the mods copy
			cancel()
		}
	}}
	if arrived, err := MoveCopy(ctx, s, from, to2, "", p); arrived || !errors.Is(err, context.Canceled) {
		t.Fatalf("Cancel during the mods: arrived %v, %v", arrived, err)
	}
	if _, err := os.Stat(to2); !os.IsNotExist(err) || !isLegacyBuild(from) || !fileExists(filepath.Join(from, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")) {
		t.Fatal("Cancel during the mods deleted from, or left the half move")
	}
}

// folderLink puts a link to a temp folder into dir (listTree refuses links); a junction where Windows allows no symbolic link.
func folderLink(t *testing.T, dir string) {
	t.Helper()
	target, link := t.TempDir(), filepath.Join(dir, "link")
	if os.Symlink(target, link) == nil {
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no link could be made: %v %s", err, out)
	}
}

// TestRemoveModsRefusesWhenTheListFails: a mods folder that cannot be listed is never deleted, and Steam's folder is not moved.
func TestRemoveModsRefusesWhenTheListFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), copyName)
	legacyTree(t, root)
	mods := filepath.Join(root, filepath.FromSlash(modsRel))
	folderLink(t, mods)
	if err := RemoveMods(root); err == nil || !fileExists(filepath.Join(mods, "Quick_Connect_P.pak")) {
		t.Fatalf("a mods folder that could not be listed was deleted: %v", err)
	}

	l, steamRoot := lib(t, "public", false)
	folderLink(t, filepath.Join(steamRoot, filepath.FromSlash(modsRel)))
	if err := MoveFromSteam(steamRoot, filepath.Join(l, "steamapps", "common", copyName)); err == nil || !isLegacyBuild(steamRoot) {
		t.Fatalf("Steam's folder was moved without its mods list: %v", err)
	}
}

// TestReplaceCopyKeepsTheSetupError: when the fresh game arrives but its setup fails, the error is reported (with Repair as the
// way to finish) and the old copy does not linger as a hidden second game.
func TestReplaceCopyKeepsTheSetupError(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	stage := stagingDir(l)
	legacyTree(t, stage)
	os.RemoveAll(filepath.Join(stage, filepath.FromSlash(modsRel)))
	if err := os.Mkdir(filepath.Join(filepath.Dir(gameExe(stage)), appIDFile), 0o755); err != nil { // steam_appid.txt cannot be written
		t.Fatal(err)
	}
	n, _ := treeBytes(stage)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes = n // the survey counts a download only at the depot's whole size
	res, err := ReplaceCopy(context.Background(), surveyLibs([]string{l}), copyRoot, "", InstallPlan{Bytes: n})
	if err == nil || !res.Moved {
		t.Fatalf("the setup error was dropped: %v %+v", err, res)
	}
	if fileExists(copyRoot+".old") || !fileExists(filepath.Join(copyRoot, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")) {
		t.Fatal("the old copy was left behind, or the mods were not moved over")
	}
	if !strings.Contains(err.Error(), "Repair The Isle Legacy") {
		t.Fatalf("the error does not say how to finish: %v", err)
	}
}

// TestReplaceCopyNeverDeletesAModItCouldNotMove: a mod that can't go over (here the fresh game has a file where the player has a mods
// folder) stays in the old copy, which is not deleted, and the error names the place. The next look at Legacy says so again, and another
// Reinstall is refused before it downloads anything.
func TestReplaceCopyNeverDeletesAModItCouldNotMove(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	legacyTree(t, copyRoot)
	stage := stagingDir(l)
	legacyTree(t, stage)
	os.RemoveAll(filepath.Join(stage, filepath.FromSlash(modsRel)))
	writeFiles(t, stage, map[string]string{modsRel: "a file"})
	n, _ := treeBytes(stage)
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	legacyBytes = n
	_, err := ReplaceCopy(context.Background(), surveyLibs([]string{l}), copyRoot, "", InstallPlan{Bytes: n})
	old := copyRoot + ".old"
	if err == nil || !strings.Contains(err.Error(), "still in "+old) || !fileExists(filepath.Join(old, filepath.FromSlash(modsRel), "Quick_Connect_P.pak")) {
		t.Fatalf("the mod is gone, or the error doesn't say where it is: %v", err)
	}
	u := &fakeUI{answer: pick(nil)}
	d := setupFor(t, l, u, false, steamCfg(t, "1"), t.TempDir(), "")
	d.depot = func() error { t.Error("Legacy was downloaded for a Reinstall that can't finish"); return nil }
	Setup(d)
	if text := asked(u, "Legacy Is Installed").Text; !strings.Contains(text, "older Legacy in "+old) {
		t.Errorf("the ready screen doesn't mention the old copy:\n%s", text)
	}
	if said, _ := d.downloadAgain(copyRoot); !strings.Contains(said, old+" is in the way") {
		t.Errorf("another Reinstall: %q", said)
	}
}

// TestFreeSpaceOnResumeCountsWhatIsLeft: a resumed copy needs room only for the files still to copy.
func TestFreeSpaceOnResumeCountsWhatIsLeft(t *testing.T) {
	src := filepath.Join(t.TempDir(), "The Isle")
	legacyTree(t, src)
	dest := filepath.Join(t.TempDir(), copyName)
	free := func(string) (int64, error) { return 1<<30 + 100, nil } // less than the game, more than what is left
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: src, Dest: dest, FreeBytes: free}); !errors.Is(err, errNoRoom) {
		t.Fatalf("a fresh copy into too little room: %v", err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dest, map[string]string{copyMarker: "stopped"})
	if err := copyTree(context.Background(), src, dest, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: src, Dest: dest, FreeBytes: free}); err != nil {
		t.Fatalf("a resumed copy with nothing left was refused: %v", err)
	}
}

// TestFAT32DriveIsRefusedForBigFiles: a FAT32 drive takes a game whose files all fit; a file over 4 GB is refused there only.
func TestFAT32DriveIsRefusedForBigFiles(t *testing.T) {
	defer func(f func(string) (string, error)) { volumeFileSystem = f }(volumeFileSystem)
	volumeFileSystem = func(string) (string, error) { return "FAT32", nil }
	src := filepath.Join(t.TempDir(), "The Isle")
	legacyTree(t, src)
	if _, err := InstallCopy(context.Background(), InstallPlan{Source: src, Dest: filepath.Join(t.TempDir(), copyName)}); err != nil {
		t.Fatalf("small files on FAT32 were refused: %v", err)
	}
	for kind, want := range map[string]bool{"FAT32": true, "FAT": true, "exFAT": false, "NTFS": false} {
		if tooBigFor(kind, fat32Max+1) != want || tooBigFor(kind, fat32Max) {
			t.Errorf("%s: a file over 4 GB refused = %v, want %v", kind, !want, want)
		}
	}
}
