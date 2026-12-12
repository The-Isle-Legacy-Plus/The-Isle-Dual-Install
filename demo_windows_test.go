package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The demo: the program's real windows, played on
// made-up folders in a temporary folder and a pretend Steam. Nothing on the PC is read or changed: no Steam link is opened, nothing
// is typed or put on the clipboard, and the folders are deleted when the demo closes. Change opens Windows' real folder window, but the
// folder picked there is only shown: Legacy goes to its stand-in in the temporary folder. The test program plays it, and only it, when its own file name ends in "Demo.exe" (go test -c -ldflags -H=windowsgui -o "dist/The Isle Dual Install Demo.exe" .); a plain
// `go test` skips it.

func isDemo() bool { return strings.HasSuffix(strings.ToLower(filepath.Base(os.Args[0])), "demo.exe") }

func TestMain(m *testing.M) {
	if isDemo() {
		os.Args = []string{os.Args[0], "-test.run=^TestDemo$", "-test.timeout=0"}
	}
	os.Exit(m.Run())
}

// demoUI is the real window, with the made-up folders shown as a player's would be. places are the made-up folders, each with the
// place it is shown as, the more exact one first; the last is the one other drive, shown as the drive the player picks.
type demoUI struct {
	win    ui
	places [][2]string
	legacy func(dir string) // makes a pretend Legacy
}

func (u *demoUI) shown(s string) string {
	var pairs []string
	for _, p := range u.places {
		pairs = append(pairs, p[0], p[1])
	}
	other := u.places[len(u.places)-1][1]
	return strings.NewReplacer(append(pairs, "Drive C: has 512.0 GB free", "Drive "+other+" has 512.0 GB free",
		"needs about 1 GB", "needs about 22 GB")...).Replace(s)
}

func (u *demoUI) Choose(c choice) int {
	c.Title, c.Text, c.Box, c.After = u.shown(c.Title), u.shown(c.Text), u.shown(c.Box), u.shown(c.After)
	return u.win.Choose(c)
}

func (u *demoUI) Progress(title, line string, done, total int64) bool {
	return u.win.Progress(u.shown(title), u.shown(line), done, total)
}

// PickFolder opens the real folder window and returns the made-up folder that stands in for the one picked, so nothing is ever
// written to the folder itself.
func (u *demoUI) PickFolder(title, start string) string {
	picked := u.win.PickFolder(title, u.shown(start))
	if picked == "" {
		return ""
	}
	if vol := strings.ToUpper(filepath.VolumeName(picked)); vol != "C:" {
		u.places[len(u.places)-1][1] = vol
	}
	for _, p := range u.places {
		if at := p[1] + string(filepath.Separator); inside(strings.ToLower(at), strings.ToLower(picked)) {
			stand := filepath.Join(p[0], picked[min(len(at), len(picked)):])
			os.MkdirAll(filepath.Dir(stand), 0o755)
			if !strings.EqualFold(filepath.Base(stand), copyName) { // picked folders exist; Legacy's own is made by the setup
				os.MkdirAll(stand, 0o755)
			}
			if ents, _ := os.ReadDir(stand); title == pickHave && len(ents) == 0 { // the demo says so: any folder has a Legacy in it
				u.legacy(stand)
			}
			return stand
		}
	}
	return ""
}

func (u *demoUI) Close() {}

func TestDemo(t *testing.T) {
	if !isDemo() {
		t.Skip(`build the demo to try the program's windows on made-up folders: go test -c -ldflags -H=windowsgui -o "dist/The Isle Dual Install Demo.exe" .`)
	}
	win := sharedWinUI()
	defer win.Close()
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	for {
		start := win.Choose(choice{Title: "Dual Install Demo",
			Text: "This is a demo. It shows the program's real windows, but everything happens in made-up folders with a " +
				"pretend Steam. Nothing on this PC is changed, and your real Steam is never touched.\n\n" +
				"With I Already Have Legacy, the demo acts as if Legacy is in whatever folder you pick.\n\n" +
				"What should the pretend PC have?",
			Options: append(slices.Clone(demoPCs), "Close the demo")})
		if start < 0 || start == len(demoPCs) {
			return
		}
		steam := 1 // closed
		if start != 2 {
			if steam = win.Choose(choice{Title: "Dual Install Demo",
				Text: "Is Steam open on the pretend PC?\n\nSlow to close: Steam is busy (a game running), so the program asks you to " +
					"close it. The pretend Steam closes by itself about 10 seconds later, or you can press Cancel.",
				Options: []string{"Steam is open", "Steam is closed", "Slow to close"}}); steam < 0 {
				return
			}
		}
		Setup(demoWorld(t, win, start, steam, time.Second))
	}
}

// demoPCs are the pretend PCs, in demoWorld's order.
var demoPCs = []string{"Steam has Legacy", "Steam has Evrima", "Nothing installed", "Legacy already set up", "Legacy not in the Steam library"}

// demoWorld makes the pretend PC: a Steam library with the game as asked, an account, a desktop, the game's settings folder, and a
// drive D:, all inside one temporary folder, and the Steam that goes with it. steam: 0 open, 1 closed, 2 slow to close. pace: one
// second in the demo; the check below plays it faster.
func demoWorld(t *testing.T, win ui, start, steam int, pace time.Duration) setupDeps {
	root := t.TempDir()
	l, driveC, drive := filepath.Join(root, "Steam"), filepath.Join(root, "this drive"), filepath.Join(root, "other drive")
	base, desk := filepath.Join(root, "AppData", "TheIsle"), filepath.Join(root, "Desktop")
	cfg := filepath.Join(l, "userdata", "40123456", "config")
	steamapps := filepath.Join(l, "steamapps")
	game, copyRoot := filepath.Join(steamapps, "common", "The Isle"), filepath.Join(steamapps, "common", copyName)
	for _, dir := range []string{cfg, desk, driveC, drive} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": strings.Repeat("s", 40_000)})
	manifest := func(branch string) { os.WriteFile(manifestPath(steamapps), []byte(acf("The Isle", branch)), 0o644) }

	// Steam's download of Legacy (the console's, and the install of "Nothing installed"): the game plus 40 MB that arrive in steps,
	// so the wait is seen. legacyBytes is that game's whole size.
	const filler = "TheIsle/Content/Paks/pakchunk1-WindowsNoEditor.pak"
	sample := t.TempDir()
	legacyTree(t, sample)
	os.RemoveAll(filepath.Join(sample, filepath.FromSlash(modsRel)))
	small, _ := treeBytes(sample)
	legacyBytes = small + 40<<20
	download := func(dir string) {
		legacyTree(t, dir)
		os.RemoveAll(filepath.Join(dir, filepath.FromSlash(modsRel)))
		go func() {
			for i := 0; i < 20; i++ {
				time.Sleep(pace * 2 / 5)
				if f, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(filler)), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					f.Write(make([]byte, 2<<20))
					f.Close()
				}
			}
		}()
	}

	switch start {
	case 0: // Legacy, with two Legacy mods and an Evrima mod left from when Steam was on Evrima
		legacyTree(t, game)
		writeFiles(t, game, map[string]string{modsRel + "/Sounds_P.pak": strings.Repeat("m", 2_800_000),
			modsRel + "/EvrimaSkin_P.pak": pakBytes(11), modsRel + "/EvrimaSkin_P.sig": "sig"})
		manifest("public")
	case 1:
		evrimaTree(t, game)
		manifest("evrima")
	case 3, 4: // Evrima in Steam, Legacy beside it: set up by an earlier run, or (4) not in the Steam library
		evrimaTree(t, game)
		manifest("evrima")
		legacyTree(t, copyRoot)
		if start == 3 {
			AddSteamShortcut(cfg, gameExe(copyRoot))
		}
	}

	var mu sync.Mutex
	open := steam != 1
	set := func(v bool) { mu.Lock(); open = v; mu.Unlock() }
	d := setupFor(t, l, nil, false, cfg, desk, base)
	d.ui = &demoUI{win: win, legacy: func(dir string) { legacyTree(t, dir) }, places: [][2]string{{base, `C:\Users\You\AppData\Local\TheIsle`}, {desk, `C:\Users\You\Desktop`},
		{l, `C:\Program Files (x86)\Steam`}, {driveC, `C:`}, {drive, `D:`}}}
	d.steamRunning = func() bool { mu.Lock(); defer mu.Unlock(); return open }
	d.steam = func(page string) error {
		switch {
		case page == "exit": // Steam closes a moment after its exit link; slow to close: about 10 seconds
			wait := 2 * pace
			if steam == 2 {
				wait = 10 * pace
			}
			time.AfterFunc(wait, func() { set(false) })
		case strings.HasPrefix(page, "install/"): // Steam installs the game (Legacy, its default) and its record says so
			set(true)
			go func() {
				time.Sleep(3 * pace)
				os.MkdirAll(filepath.Dir(game), 0o755)
				os.Rename(sample, game)
				manifest("public")
			}()
		default: // the game's page or the console: Steam starts
			set(true)
		}
		return nil
	}
	d.depot = func() error { download(stagingDir(l)); return nil }
	d.free = func(dir string) (int64, error) {
		if inside(drive, dir) {
			return 512 << 30, nil
		}
		return 131 << 30, nil
	}
	sameDrive = func(a, b string) bool { return inside(drive, a) == inside(drive, b) }
	d.poll = pace / 2
	return d
}

// TestDemoWorldsFinish plays every pretend PC of the demo with Start on each screen, fast, so the demo never hangs on a world the
// program cannot finish.
func TestDemoWorldsFinish(t *testing.T) {
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	for start, name := range demoPCs {
		for steam, how := range []string{"open", "closed", "slow to close"} {
			if start == 2 && steam != 1 {
				continue
			}
			u := &fakeUI{}
			u.answer = func(c choice) int {
				if c.Title == "Legacy Is Installed" || len(u.asked) > 20 {
					return len(c.Options) - 1 // Done / Close
				}
				return 0
			}
			done := Setup(demoWorld(t, u, start, steam, 20*time.Millisecond))
			if last := u.asked[len(u.asked)-1].Title; !done || last != "Legacy Is Installed" {
				t.Errorf("%s, Steam %s: finished %v on %q: %s", name, how, done, last, u.titles())
			}
		}
	}
}

// TestDemoHaveLegacy: I Already Have Legacy takes the folder picked as the player's Legacy, but not the pretend Steam's own game.
func TestDemoHaveLegacy(t *testing.T) {
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	picks := []string{`C:\Program Files (x86)\Steam\steamapps\common\The Isle`, `Q:\Old Games\My Legacy`}
	u, n := &fakeUI{}, 0
	u.answer = func(c choice) int {
		if c.Title == "Legacy and Evrima Side by Side" && n < len(picks) {
			if n == 1 && !strings.Contains(c.Text, "Steam's own The Isle folder") {
				t.Errorf("the pretend Steam's game was picked:\n%s", c.Text)
			}
			u.folder = picks[n]
			n++
			return slices.Index(c.Options, "I Already Have Legacy")
		}
		return len(c.Options) - 1
	}
	Setup(demoWorld(t, u, 1, 1, 20*time.Millisecond))
	if r := asked(u, "Legacy Is Installed").Text; !strings.Contains(r, `Legacy is in Q:\Old Games\My Legacy`) {
		t.Errorf("%s\n%s", u.titles(), r)
	}
}

// TestDemoChange: the folder picked after Change is the one shown, on this drive, another one or inside the pretend Steam, and only
// its stand-in is written to.
func TestDemoChange(t *testing.T) {
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	for _, c := range []struct{ picked, shown, says string }{
		{`Q:\Games`, `Q:\Games\The Isle Legacy`, "Drive Q: has 512.0 GB free"},
		{`Q:\`, `Q:\The Isle Legacy`, "Drive Q: has 512.0 GB free"},
		{`C:\No Such Folder\the isle legacy`, `C:\No Such Folder\the isle legacy`, "Drive C: has 131.0 GB free"},
		{`c:\program files (x86)\steam\steamapps\common\The Isle`, `C:\Program Files (x86)\Steam\steamapps\common\The Isle Legacy`, "can't be used"},
		{"", `C:\Program Files (x86)\Steam\steamapps\common\The Isle Legacy`, "Drive C: has 131.0 GB free"},
	} {
		u, installs := &fakeUI{folder: c.picked}, 0
		u.answer = func(q choice) int {
			switch {
			case q.Title == "Legacy and Evrima Side by Side":
				if installs++; installs == 1 {
					return 1 // Change
				}
				if q.Box != c.shown || !strings.Contains(q.After, c.says) {
					t.Errorf("picked %q: the screen shows %q and %q", c.picked, q.Box, q.After)
				}
			case q.Title == "Legacy Is Installed" || len(u.asked) > 20:
				return len(q.Options) - 1
			}
			return 0
		}
		Setup(demoWorld(t, u, 0, 1, 20*time.Millisecond))
		if last := u.asked[len(u.asked)-1].Title; last != "Legacy Is Installed" {
			t.Errorf("picked %q: ended on %q: %s", c.picked, last, u.titles())
		}
		if c.picked != "" && !inside(`C:\Program Files (x86)`, c.shown) && fileExists(c.shown) {
			t.Errorf("picked %q: the real folder was written to", c.picked)
		}
	}
}
