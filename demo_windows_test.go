package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The demo: the program's real windows, played on
// made-up folders in a temporary folder and a pretend Steam. Nothing on the PC is read or changed: no Steam link is opened, nothing
// is typed or put on the clipboard, Change picks a pretend folder on a pretend drive D:, and the folders are deleted when the demo
// closes. The test program plays it, and only it, when its own file name ends in "Demo.exe" (README, For developers); a plain
// `go test` skips it.

func isDemo() bool { return strings.HasSuffix(strings.ToLower(filepath.Base(os.Args[0])), "demo.exe") }

func TestMain(m *testing.M) {
	if isDemo() {
		os.Args = []string{os.Args[0], "-test.run=^TestDemo$", "-test.timeout=0"}
	}
	os.Exit(m.Run())
}

// demoUI is the real window, with the made-up folders shown as a player's would be and Change picking the pretend drive D:.
type demoUI struct {
	win    ui
	names  *strings.Replacer
	folder string
}

func (u *demoUI) Choose(c choice) int {
	c.Title, c.Text, c.Box, c.After = u.names.Replace(c.Title), u.names.Replace(c.Text), u.names.Replace(c.Box), u.names.Replace(c.After)
	return u.win.Choose(c)
}

func (u *demoUI) Progress(title, line string, done, total int64) bool {
	return u.win.Progress(u.names.Replace(title), u.names.Replace(line), done, total)
}

func (u *demoUI) PickFolder(string) string { return u.folder }
func (u *demoUI) Close()                   {}

func TestDemo(t *testing.T) {
	if !isDemo() {
		t.Skip("build the demo to try the program's windows on made-up folders (README, For developers)")
	}
	win := sharedWinUI()
	defer win.Close()
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	for {
		start := win.Choose(choice{Title: "Dual Install Demo",
			Text: "This is a demo. It shows the program's real windows, but everything happens in made-up folders with a " +
				"pretend Steam. Nothing on this PC is changed, and your real Steam is never touched.\n\n" +
				"What should the pretend PC have?",
			Options: []string{"Steam has Legacy", "Steam has Evrima", "Nothing installed", "Legacy already set up", "Close the demo"}})
		if start < 0 || start == 4 {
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

// demoWorld makes the pretend PC: a Steam library with the game as asked, an account, a desktop, the game's settings folder, and a
// drive D:, all inside one temporary folder, and the Steam that goes with it. steam: 0 open, 1 closed, 2 slow to close. pace: one
// second in the demo; the check below plays it faster.
func demoWorld(t *testing.T, win ui, start, steam int, pace time.Duration) setupDeps {
	root := t.TempDir()
	l, drive := filepath.Join(root, "Steam"), filepath.Join(root, "D")
	base, desk := filepath.Join(root, "AppData", "TheIsle"), filepath.Join(root, "Desktop")
	cfg := filepath.Join(l, "userdata", "40123456", "config")
	steamapps := filepath.Join(l, "steamapps")
	game, copyRoot := filepath.Join(steamapps, "common", "The Isle"), filepath.Join(steamapps, "common", copyName)
	for _, dir := range []string{cfg, desk, filepath.Join(drive, "Games")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": strings.Repeat("s", 40_000)})
	manifest := func(branch string) { os.WriteFile(manifestPath(steamapps), []byte(acf("The Isle", branch)), 0o644) }

	// Steam's download of Legacy (the console's, and the install of "Nothing installed"): the game plus 40 MB that arrive in steps,
	// so the bar moves. legacyBytes is that game's whole size.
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
	case 3: // set up by an earlier run: Evrima in Steam, Legacy beside it, in the Steam library
		evrimaTree(t, game)
		manifest("evrima")
		legacyTree(t, copyRoot)
		AddSteamShortcut(cfg, gameExe(copyRoot))
	}

	var mu sync.Mutex
	open := steam != 1
	set := func(v bool) { mu.Lock(); open = v; mu.Unlock() }
	d := setupFor(t, l, nil, false, cfg, desk, base)
	d.ui = &demoUI{win: win, folder: filepath.Join(drive, "Games"), names: strings.NewReplacer(
		// drive last: its folder name D is the start of Desktop, and the first match in this list wins
		base, `C:\Users\You\AppData\Local\TheIsle`, desk, `C:\Users\You\Desktop`, l, `C:\Program Files (x86)\Steam`, drive, `D:`,
		"Drive C: has 512.0 GB free", "Drive D: has 512.0 GB free", "needs about 1 GB", "needs about 22 GB")}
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
	for start, name := range []string{"Steam has Legacy", "Steam has Evrima", "Nothing installed", "Legacy already set up"} {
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
