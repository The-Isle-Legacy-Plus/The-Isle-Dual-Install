//go:build windows

package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A real window on the desktop: only when asked (DUALINSTALL_WINDOW_TEST=1), because it needs a desktop session and takes a
// moment of the screen. DUALINSTALL_WINDOW_SHOTS=<folder> also saves a picture of each view: only the rectangle of our own
// window, and only while it is the window in front (otherwise nothing is saved), never the rest of the screen.

// A process can register the window class once, so every window test shows its questions in this one window.
var testWin *winUI

func sharedWinUI() *winUI {
	if testWin == nil {
		testWin = newWinUI()
	}
	return testWin
}

func holdFor() time.Duration {
	n, _ := strconv.Atoi(os.Getenv("DUALINSTALL_WINDOW_HOLD"))
	return time.Duration(n) * time.Millisecond
}

// shot saves a picture of the window to <DUALINSTALL_WINDOW_SHOTS>/<name>.png (nothing when the variable is not set).
func shot(t *testing.T, u *winUI, name string) { shotWindow(t, u.hwnd, name) }

func shotWindow(t *testing.T, hwnd uintptr, name string) {
	dir := os.Getenv("DUALINSTALL_WINDOW_SHOTS")
	if dir == "" {
		return
	}
	var r winRect
	user32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w <= 0 || h <= 0 {
		t.Errorf("shot %s: the window has no size", name)
		return
	}
	var buf []byte
	for try := 0; try < 4; try++ { // a frame that comes out all black (the window was not composed yet) is taken again
		hdc, _, _ := pGetDC.Call(0)
		mem, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(hdc)
		bmp, _, _ := gdi32.NewProc("CreateCompatibleBitmap").Call(hdc, uintptr(w), uintptr(h))
		pSelectObject.Call(mem, bmp)
		// the window paints itself into the picture (PW_RENDERFULLCONTENT): only our window, whatever is in front of it
		if try < 3 {
			user32.NewProc("PrintWindow").Call(hwnd, mem, 2)
		} else { // a window that never paints itself into a picture (Windows' file picker): what the screen shows in its place
			gdi32.NewProc("BitBlt").Call(mem, 0, 0, uintptr(w), uintptr(h), hdc, uintptr(r.Left), uintptr(r.Top), 0x00CC0020|0x40000000 /* SRCCOPY|CAPTUREBLT */)
		}
		hdr := struct {
			Size                   uint32
			Width, Height          int32
			Planes, BitCount       uint16
			Compression, SizeImage uint32
			XPels, YPels           int32
			ClrUsed, ClrImportant  uint32
		}{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
		buf = make([]byte, w*h*4)
		gdi32.NewProc("GetDIBits").Call(mem, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&hdr)), 0)
		pDeleteObject.Call(bmp)
		gdi32.NewProc("DeleteDC").Call(mem)
		pReleaseDC.Call(0, hdc)
		lit := false
		for i := 0; i < len(buf) && !lit; i += 4 {
			lit = buf[i]|buf[i+1]|buf[i+2] != 0
		}
		if lit {
			break
		}
		time.Sleep(700 * time.Millisecond)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Set(i%w, i/w, color.RGBA{buf[i*4+2], buf[i*4+1], buf[i*4], 255})
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Error(err)
		return
	}
	defer f.Close()
	png.Encode(f, img)
}

func afterShot(t *testing.T, u *winUI, name string, then func()) {
	time.Sleep(900*time.Millisecond + holdFor())
	shot(t, u, name)
	then()
}

// Steam clears its pid in the registry before its process is gone: until then Steam still counts as running (a Steam link opened in
// that gap is lost, and Steam never starts again: seen on a test PC).
func TestSteamCountsAsRunningUntilItsProcessIsGone(t *testing.T) {
	var last uint32
	alive := map[uint32]bool{700: true}
	live := func(pid uint32) bool { return alive[pid] }
	if !stillRunning(700, &last, live) {
		t.Fatal("a running Steam is not seen")
	}
	if !stillRunning(0, &last, live) {
		t.Fatal("Steam counts as closed while its process is still there")
	}
	alive[700] = false
	if stillRunning(0, &last, live) || last != 0 {
		t.Fatalf("Steam still counts as running after its process is gone (last %d)", last)
	}
	if stillRunning(0, &last, live) {
		t.Fatal("no Steam at all counts as running")
	}
}

// shotUI runs a scripted setup, as the unit tests do, and shows each screen it reaches in the real window to take its picture: the
// pictures are the program's own screens, not text copied into a test. The made-up folders are shown under the names a real PC has,
// and a screen that was already photographed is not shown again.
type shotUI struct {
	t      *testing.T
	win    *winUI
	answer func(choice) int
	cancel map[string]bool // the waits the player cancels
	names  *strings.Replacer
	waits  map[string]int
	folder string // what the folder picker returns (Windows' own picker has its picture from TestFolderPickerOpens)
	run    int    // which Setup of the test this is (flow.txt)
	last   string // the last line written to flow.txt
}

func (s *shotUI) PickFolder(title, start string) string { return s.folder }

var (
	shotSeen = map[string]bool{}
	shotN    int
	shotNum  = map[string]int{} // a screen's key -> its number in screens.txt
	shotRuns int
)

// flow notes, in flow.txt beside screens.txt, every screen a run shows, in order: the run, the screen's number in screens.txt and
// the button the test pressed ("" = a wait that goes on by itself)..
func (s *shotUI) flow(key, clicked string) {
	dir, line := os.Getenv("DUALINSTALL_WINDOW_SHOTS"), fmt.Sprintf("%d\t%02d\t%s", s.run, shotNum[key], clicked)
	if dir == "" || line == s.last {
		return
	}
	s.last = line
	if f, err := os.OpenFile(filepath.Join(dir, "flow.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.WriteString(line + "\r\n")
		f.Close()
	}
}

// snap takes the picture of the screen now showing and adds its words to screens.txt beside the pictures, under the same number:
// the file a person edits to change the wording of any screen.
func (s *shotUI) snap(title, text string, more ...string) {
	shotN++
	if dir := os.Getenv("DUALINSTALL_WINDOW_SHOTS"); dir != "" {
		if f, err := os.OpenFile(filepath.Join(dir, "screens.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			block := fmt.Sprintf("==== SCREEN %02d ====\nTITLE: %s\nTEXT:\n%s\n%s\n\n", shotN, title, text, strings.Join(more, "\n"))
			f.WriteString(strings.ReplaceAll(block, "\n", "\r\n")) // Notepad's line ends
			f.Close()
		}
	}
	time.Sleep(700*time.Millisecond + holdFor())
	name := strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '_'
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			return r
		}
		return -1
	}, title)
	shot(s.t, s.win, fmt.Sprintf("%02d_%s", shotN, name))
}

// hover puts the mouse pointer on button i for a moment and checks that its mouse-over shows (and takes its picture), then puts
// the pointer back. With another window over the button there is nothing to check.
func (s *shotUI) hover(i int, name string) {
	btn := s.win.btnW[i]
	var r winRect
	var old struct{ X, Y int32 }
	user32.NewProc("GetWindowRect").Call(btn, uintptr(unsafe.Pointer(&r)))
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&old)))
	x, y := (r.Left+r.Right)/2, (r.Top+r.Bottom)/2
	const noMoveSizeActivate = 0x0001 | 0x0002 | 0x0010
	pSetWindowPos.Call(s.win.hwnd, ^uintptr(0) /* HWND_TOPMOST: nothing else is under the pointer */, 0, 0, 0, 0, noMoveSizeActivate)
	defer pSetWindowPos.Call(s.win.hwnd, ^uintptr(1) /* HWND_NOTOPMOST */, 0, 0, 0, 0, noMoveSizeActivate)
	setPos := user32.NewProc("SetCursorPos")
	defer setPos.Call(uintptr(old.X), uintptr(old.Y))
	for step := int32(5); step >= 0; step-- { // a pointer that moves onto the button, as a hand does: one jump shows no mouse-over
		setPos.Call(uintptr(x-2*step), uintptr(y))
		time.Sleep(60 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	if at, _, _ := user32.NewProc("WindowFromPoint").Call(uintptr(uint32(x)) | uintptr(uint32(y))<<32); at != btn {
		s.t.Logf("mouse-over of %s: another window is over the button, not checked", name)
		return
	}
	if vis, _, _ := user32.NewProc("IsWindowVisible").Call(s.win.tipW); vis == 0 {
		s.t.Errorf("no mouse-over showed on %s", name)
		return
	}
	shotWindow(s.t, s.win.tipW, name)
}

func (s *shotUI) Choose(c choice) int {
	shown := c
	shown.Text, shown.Box, shown.After = s.names.Replace(c.Text), s.names.Replace(c.Box), s.names.Replace(c.After)
	if c.Ticked != nil {
		ticked := *c.Ticked
		shown.Ticked = &ticked
	}
	ans := s.answer(c)
	key := c.Title + "|" + shown.plain()
	if !shotSeen[key] {
		shotSeen[key] = true
		shotNum[key] = shotN + 1 // snap gives it this number
		text, row := shown.Text, c.Options
		if c.Box != "" { // the text box's own lines; its button is not in the button row
			text += "\nTEXT BOX: " + shown.Box + "\nBUTTON BESIDE THE TEXT BOX: " + c.Options[c.BoxOption]
			if shown.After != "" {
				text += "\nUNDER THE TEXT BOX:\n" + shown.After
			}
			row = append(append([]string{}, c.Options[:c.BoxOption]...), c.Options[c.BoxOption+1:]...)
		}
		more := []string{"BUTTONS: " + strings.Join(row, " | ")}
		if c.Tick != "" {
			more = append([]string{"TICK BOX: " + c.Tick}, more...)
		}
		for i, h := range c.Hints {
			if h != "" {
				more = append(more, "MOUSE-OVER ("+c.Options[i]+"): "+h)
			}
		}
		go func() {
			s.snap(c.Title, text, more...)
			for i, h := range c.Hints {
				if h != "" && !shotSeen["hover|"+h] { // each mouse-over once: it takes the pointer for a moment
					shotSeen["hover|"+h] = true
					s.hover(i, fmt.Sprintf("%02d_mouse_over_%d", shotN, i+1))
				}
			}
			pSendMessage.Call(s.win.btnW[0], 0x00F5 /* BM_CLICK */, 0, 0)
		}()
		s.win.Choose(shown)
	}
	pressed := len(c.Options) - 1 // closing the window is the last button
	if ans >= 0 && ans < len(c.Options) {
		pressed = ans
	}
	s.flow(key, c.Options[pressed])
	return ans
}

func (s *shotUI) Progress(title, line string, done, total int64) bool {
	s.waits[title]++
	key := fmt.Sprint(title, "|", total > 0)
	if !shotSeen[key] {
		shotSeen[key] = true
		shotNum[key] = shotN + 1
		s.win.Progress(title, s.names.Replace(line), done, total)
		s.snap(title, s.names.Replace(line), "BUTTONS: Cancel")
	}
	if s.cancel[title] || s.waits[title] > 5000 {
		s.flow(key, "Cancel")
		return true
	}
	s.flow(key, "")
	return false
}

func (s *shotUI) Close() {}

// TestWindowScreens walks the setups a player can meet and saves a picture of every screen (DUALINSTALL_WINDOW_SHOTS).
func TestWindowScreens(t *testing.T) {
	if os.Getenv("DUALINSTALL_WINDOW_TEST") == "" {
		t.Skip("set DUALINSTALL_WINDOW_TEST=1 to open a real window")
	}
	win := sharedWinUI()
	defer win.Close()
	defer func(b int64) { legacyBytes = b }(legacyBytes)
	defer func(f func(a, b string) bool) { sameDrive = f }(sameDrive)
	script := func(byTitle map[string][]int) func(choice) int { // the buttons a title gets, in turn; then its last one
		return func(c choice) int {
			if q := byTitle[c.Title]; len(q) > 0 {
				byTitle[c.Title] = q[1:]
				return q[0]
			}
			return len(c.Options) - 1
		}
	}
	deps := func(l string, steamOpen, saved bool, answer func(choice) int, cancel ...string) setupDeps {
		base := ""
		if saved {
			base = filepath.Join(t.TempDir(), "TheIsle")
			writeFiles(t, base, map[string]string{"Saved/Config/WindowsClient/GameUserSettings.ini": strings.Repeat("s", 40_000)})
		}
		d := setupFor(t, l, &fakeUI{}, steamOpen, steamCfg(t, "40123456"), t.TempDir(), base)
		d.free = func(string) (int64, error) { return 131 << 30, nil }
		stop := map[string]bool{}
		for _, c := range cancel {
			stop[c] = true
		}
		names := []string{l, `C:\Program Files (x86)\Steam`, "the Legacy download needs about 1 GB", "the Legacy download needs about 22 GB"} // a real game's size
		if base != "" {
			names = append(names, base, `C:\Users\You\AppData\Local\TheIsle`)
		}
		shotRuns++
		d.ui = &shotUI{t: t, win: win, answer: answer, cancel: stop, waits: map[string]int{}, names: strings.NewReplacer(names...), run: shotRuns}
		return d
	}
	start := map[string]int{"Legacy and Evrima Side by Side": 0}
	copyOf := func(l string) string { return filepath.Join(l, "steamapps", "common", copyName) }

	// Steam has Legacy, with Legacy mods and Evrima mods; Steam is open, so the program closes it first and starts it again
	l, root := lib(t, "public", false)
	writeFiles(t, root, map[string]string{modsRel + "/Sounds_P.pak": strings.Repeat("m", 2_800_000),
		modsRel + "/EvrimaSkin_P.pak": pakBytes(11), modsRel + "/EvrimaSkin_P.sig": "sig"})
	d := deps(l, true, true, pick(start))
	asked := 0
	d.steamRunning = func() bool { asked++; return asked < 3 }
	Setup(d)

	// Steam has Legacy and no mods; Steam will not close and the player presses Cancel: nothing changed, the install screen again, then Cancel there
	l, root = lib(t, "public", false)
	os.RemoveAll(filepath.Join(root, filepath.FromSlash(modsRel)))
	Setup(deps(l, true, true, script(map[string][]int{"Legacy and Evrima Side by Side": {0}}), "Close Steam To Continue"))

	// Steam has Evrima: Legacy comes through Steam's console; Steam is open, so the program closes it and starts it again
	l, _ = lib(t, "evrima", true)
	sample := t.TempDir()
	legacyTree(t, sample)
	legacyBytes, _ = treeBytes(sample)
	d = deps(l, true, true, pick(start))
	evrimaLib := l
	d.depot = func() error { legacyTree(t, stagingDir(evrimaLib)); return nil }
	asked = 0
	d.steamRunning = func() bool { asked++; return asked < 3 }
	Setup(d)

	// Steam has Evrima and a finished Legacy download is waiting (cancelled after the picture)
	l, _ = lib(t, "evrima", true)
	legacyTree(t, stagingDir(l))
	Setup(deps(l, false, false, pick(map[string]int{"Legacy and Evrima Side by Side": 3})))

	// Steam has no copy of the game
	Setup(deps(t.TempDir(), false, false, pick(map[string]int{"The Isle Isn't Installed": 0}), "Waiting For Steam"))

	// run again with Legacy in place: the desktop shortcut, then remove it
	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	Setup(deps(l, false, false, pick(map[string]int{"Uninstall The Isle Legacy?": 0}, 1, 2)))

	// what can go wrong: no room, a folder in the way, a download that is not whole, Steam or the clipboard not answering
	l, _ = lib(t, "evrima", true)
	d = deps(l, false, false, script(map[string][]int{"Legacy and Evrima Side by Side": {0}}))
	d.free = func(string) (int64, error) { return 5 << 30, nil }
	legacyBytes = 22223594178
	Setup(d)

	l, _ = lib(t, "public", false)
	writeFiles(t, copyOf(l), map[string]string{"photo.jpg": "x"})
	Setup(deps(l, false, false, script(map[string][]int{"Legacy and Evrima Side by Side": {0}})))

	l, _ = lib(t, "evrima", true)
	legacyBytes = 1000
	d = deps(l, false, false, pick(start))
	halfLib := l
	d.depot = func() error {
		writeFiles(t, stagingDir(halfLib), map[string]string{"half.bin": strings.Repeat("x", 1000)})
		return nil
	}
	Setup(d)

	l, _ = lib(t, "evrima", true)
	d = deps(l, false, false, pick(start), "Downloading Legacy")
	d.clip = func(string) error { return errors.New("the clipboard is in use by another program") }
	d.steam = func(string) error { return errors.New("Steam did not answer") }
	d.depot = func() error { return errors.New("Steam did not answer") }
	Setup(d)

	// Repair Legacy: the quick fix, then Fix settings both ways
	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	Setup(deps(l, false, true, script(map[string][]int{"Legacy Is Installed": {0}, "Repair The Isle Legacy": {0, 0}, "Fix Settings": {0, 1}})))

	// Repair with Steam open and an entry that lost its launch option
	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	d = deps(l, true, true, script(map[string][]int{"Legacy Is Installed": {0}}))
	AddSteamShortcut(d.steamDirs()[0], gameExe(copyOf(l)))
	file := filepath.Join(d.steamDirs()[0], shortcutsFile)
	b, _ := os.ReadFile(file)
	os.WriteFile(file, []byte(strings.Replace(string(b), savedFlag, "", 1)), 0o644)
	asked = 0
	d.steamRunning = func() bool { asked++; return asked < 3 }
	Setup(d)

	// Download Legacy again: through Steam's console, and with a finished download already waiting (cancelled after the picture)
	fresh := func(dir string) { // Steam's download: the game without a mods folder
		legacyTree(t, dir)
		os.RemoveAll(filepath.Join(dir, filepath.FromSlash(modsRel)))
	}
	sample = t.TempDir()
	fresh(sample)
	legacyBytes, _ = treeBytes(sample)
	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	d = deps(l, false, true, script(map[string][]int{"Legacy Is Installed": {0}, "Repair The Isle Legacy": {1}, "Reinstall Legacy": {0}}))
	againLib := l
	d.depot = func() error { fresh(stagingDir(againLib)); return nil }
	Setup(d)

	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	fresh(stagingDir(l))
	Setup(deps(l, false, true, script(map[string][]int{"Legacy Is Installed": {0}, "Repair The Isle Legacy": {1}, "Reinstall Legacy": {1}})))

	// The place and the room. The player picks a folder on another drive (stood in: the picked folder
	// counts as another drive, and the picture gives it that drive's letter and a real game's size): the game is moved there.
	other := func(d setupDeps, picked string) setupDeps {
		u := d.ui.(*shotUI)
		u.folder = picked
		u.names = strings.NewReplacer(picked, `D:\Games`, "Drive C: has 131.0 GB free, and Legacy needs about 1 GB", "Drive D: has 512.0 GB free, and Legacy needs about 22 GB",
			l, `C:\Program Files (x86)\Steam`)
		return d
	}
	l, _ = lib(t, "public", false)
	picked := t.TempDir()
	sameDrive = func(a, b string) bool { return inside(picked, a) == inside(picked, b) }
	Setup(other(deps(l, false, false, script(map[string][]int{"Legacy and Evrima Side by Side": {1, 0}})), picked))

	// a picked folder that already holds something else, then no room for Evrima on Steam's drive
	l, _ = lib(t, "public", false)
	picked = t.TempDir()
	writeFiles(t, filepath.Join(picked, copyName), map[string]string{"photo.jpg": "x"})
	d = other(deps(l, false, false, script(map[string][]int{"Legacy and Evrima Side by Side": {1, 0}})), picked)
	d.free = func(string) (int64, error) { return 4 << 30, nil }
	Setup(d)

	// Evrima in Steam and a Legacy in another folder: a wrong folder picked first, then the right one
	l, _ = lib(t, "evrima", true)
	picked = filepath.Join(t.TempDir(), "My Legacy")
	if err := os.MkdirAll(picked, 0o755); err != nil {
		t.Fatal(err)
	}
	ownAt := picked
	d = deps(l, false, true, nil)
	s := d.ui.(*shotUI)
	s.names = strings.NewReplacer(l, `C:\Program Files (x86)\Steam`, filepath.Dir(ownAt), `D:\Games`, "the Legacy download needs about 1 GB", "the Legacy download needs about 22 GB")
	s.folder = ownAt
	tries := 0
	s.answer = func(c choice) int {
		if c.Title != "Legacy and Evrima Side by Side" {
			return len(c.Options) - 1
		}
		if tries++; tries == 2 {
			legacyTree(t, ownAt)
		}
		return 2
	}
	Setup(d)

	// a Legacy that is not in the Steam library, with Steam open: Not Now
	l, _ = lib(t, "evrima", true)
	legacyTree(t, copyOf(l))
	Setup(deps(l, true, true, script(nil)))
}

// TestFolderPickerOpens: Change's folder picker is Windows' own. It opens over the window at the folder it was given (here Steam's
// games folder when this PC has one: only looked at, as the install screen's picker would), and closing it picks nothing.
func TestFolderPickerOpens(t *testing.T) {
	if os.Getenv("DUALINSTALL_WINDOW_TEST") == "" {
		t.Skip("set DUALINSTALL_WINDOW_TEST=1 to open a real window")
	}
	win := sharedWinUI()
	defer win.Close()
	win.Progress("Change", "Windows' folder picker opens over this window.", 0, 0)
	at := filepath.Join(os.Getenv("ProgramFiles(x86)"), "Steam", "steamapps", "common")
	if fi, err := os.Stat(at); err != nil || !fi.IsDir() {
		at = os.Getenv("ProgramFiles")
	}
	got := make(chan string, 1)
	go func() { got <- win.PickFolder(pickPlace, at) }()
	var dlg uintptr
	for try := 0; try < 100 && (dlg == 0 || dlg == win.hwnd); try++ {
		time.Sleep(100 * time.Millisecond)
		dlg, _, _ = user32.NewProc("GetWindow").Call(win.hwnd, 6 /* GW_ENABLEDPOPUP: the dialog our window owns */)
	}
	if dlg == 0 || dlg == win.hwnd {
		t.Fatal("no folder picker opened")
	}
	time.Sleep(1500*time.Millisecond + holdFor())
	shotWindow(t, dlg, "folder_picker")
	pPostMessage.Call(dlg, wmClose, 0, 0)
	select {
	case folder := <-got:
		if folder != "" {
			t.Fatalf("a closed picker picked %q", folder)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the folder picker did not close")
	}
}

// TestWaitGrowsForALongerText: a wait whose text gets longer under the same title (the Legacy download) shows all of it.
func TestWaitGrowsForALongerText(t *testing.T) {
	if os.Getenv("DUALINSTALL_WINDOW_TEST") == "" {
		t.Skip("set DUALINSTALL_WINDOW_TEST=1 to open a real window")
	}
	win := sharedWinUI()
	defer win.Close()
	room := func(line string) int32 {
		win.Progress("Downloading Legacy", line, 0, 0)
		time.Sleep(500 * time.Millisecond)
		var r winRect
		user32.NewProc("GetWindowRect").Call(win.bodyW, uintptr(unsafe.Pointer(&r)))
		return r.Bottom - r.Top
	}
	one := room("Starting...")
	if three := room("one\ntwo\nthree"); three < 3*one {
		t.Errorf("three lines of text have room for %d, one line takes %d", three, one)
	}
	if short := room("Starting..."); short < 3*one {
		t.Errorf("a shorter text made the window jump back (%d)", short)
	}
}

// A Cancel holds for the whole wait, through title changes and new lines; a new line alone needs no new controls, the same line
// nothing at all; a wait after a question starts
// fresh. No window: setProgress only changes the view.
func TestCancelHoldsUntilTheNextQuestion(t *testing.T) {
	u := newWinUI()
	if msg, c := u.setProgress("Moving Legacy", "Starting..."); c || msg != wmApplyView {
		t.Fatalf("first wait: cancelled %v, message %#x", c, msg)
	}
	u.cancelled = true // the player presses Cancel
	if msg, c := u.setProgress("Copying Legacy", "a file"); !c || msg != wmApplyView {
		t.Errorf("new title on the same wait: cancelled %v (want true), message %#x", c, msg)
	}
	if msg, c := u.setProgress("Copying Legacy", "another file"); !c || msg != wmProgressNudge {
		t.Errorf("the next file: cancelled %v (want true), message %#x", c, msg)
	}
	if msg, c := u.setProgress("Copying Legacy", "another file"); !c || msg != 0 {
		t.Errorf("the same file again: cancelled %v (want true), message %#x", c, msg)
	}
	u.v = view{title: "A Question"} // a question came in between (the Cancel is still set)
	if _, c := u.setProgress("Closing Steam", ""); c {
		t.Error("a wait after a question starts cancelled")
	}
}

// Two setups at once would write the same half-copied files: the second one is told no.
func TestSecondSetupIsRefused(t *testing.T) {
	oneInstance()
	if oneInstance() {
		t.Error("a second start was let through")
	}
}

// A click on the old view's buttons while the new one is being made, or one left over from before, never answers the new
// question. No window: the view and the answer channel only.
func TestStaleAnswerIsDropped(t *testing.T) {
	u := newWinUI()
	u.answer(0) // a click on the last view as it went
	u.setQuestion(choice{Title: "Uninstall The Isle Legacy?", Options: []string{"Delete it", "Keep it"}})
	u.answer(0) // a click on the old buttons, still on screen until the window thread remakes them
	select {
	case i := <-u.result:
		t.Fatalf("a stale click answered the new question with %d", i)
	default:
	}
	u.v.rebuild = false // the window thread made the new buttons
	u.answer(1)
	if i := <-u.result; i != 1 {
		t.Errorf("the answer after the new buttons: got %d, want 1", i)
	}
}

// Enter presses the focused button: on a question that is the last (safe) option, on a progress view nothing (not Cancel).
func TestFocusIsTheSafeOption(t *testing.T) {
	if i := focusIndex(view{buttons: []string{"Delete it", "Keep it"}}); i != 1 {
		t.Errorf("question: focus %d, want 1 (Keep it)", i)
	}
	if i := focusIndex(view{progress: true, buttons: []string{"Cancel"}}); i != -1 {
		t.Errorf("progress: focus %d, want -1 (the window)", i)
	}
}

// A held Enter repeats; only its first press counts.
func TestHeldEnterIsIgnored(t *testing.T) {
	if heldEnter(winMsg{Message: wmKeyDown, WParam: vkReturn}) {
		t.Error("a first Enter press was dropped")
	}
	if !heldEnter(winMsg{Message: wmKeyDown, WParam: vkReturn, LParam: 1 << 30}) {
		t.Error("a repeated (held) Enter went through")
	}
	if heldEnter(winMsg{Message: wmKeyDown, WParam: 0x09, LParam: 1 << 30}) {
		t.Error("a held Tab was dropped")
	}
}

// A lock Windows will not give or cannot make counts as another setup already open.
func TestInstanceLockUnclearCountsAsOpen(t *testing.T) {
	for _, c := range []struct {
		h    uintptr
		err  error
		want bool
	}{{1, syscall.Errno(0), true}, {1, syscall.Errno(183), false}, {0, syscall.Errno(5), false}, {0, syscall.Errno(0), false}} {
		if got := firstInstance(c.h, c.err); got != c.want {
			t.Errorf("handle %d, error %v: first %v, want %v", c.h, c.err, got, c.want)
		}
	}
}
