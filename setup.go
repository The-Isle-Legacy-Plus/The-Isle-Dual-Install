package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The setup as a conversation (README.md): the program looks at what Steam has (read only), says in plain words what it
// will do, and the player only clicks. No username or password is ever typed here: Steam's own windows ask for those when they must,
// and this program never sees them. Game files are written only through install.go (InstallCopy, MoveFromSteam, RemoveMods); of
// Steam's own files only two are written: its list of Non-Steam games (steamshortcut.go) and the branch line of its install record
// of the game (steambranch.go).

// evrimaBytes is the room Steam needs for Evrima: 8.2 GB on disk at build 26990233, rounded up for its updates.
const evrimaBytes = 9 << 30

// roomMargin is the room kept free on top of what a copy or download needs.
const roomMargin = 1 << 30

// The waits, counted in polls.
const (
	startLooks = 45 // Steam gets three minutes to begin the download (it may have to start and sign in first)
	againLooks = 15 // after a minute without it Steam is told once more: one that is still starting may drop the command
	stillLooks = 75 // a begun download that hasn't moved for five minutes has stopped, and Steam is told once more
	goneLooks  = 3  // Steam is gone when it is not running this many polls in a row
	doneLooks  = 3  // the download is done once its folder has the whole size this many polls in a row
	closeWait  = 8  // Steam gets about half a minute to close by itself before the player is asked to close it
)

// sameDrive says whether two folders are on one volume, where a move is a rename. A var only so the tests can stand in a second drive.
var sameDrive = func(a, b string) bool { return strings.EqualFold(volumeID(a), volumeID(b)) }

// placeFile, in the game's folder in local app data, names the Legacy folder: a later run looks there too, because the player may
// have picked a place outside Steam's libraries.
const placeFile = "LegacyFolder.txt"

// choice is one question with its buttons, and at most one tick box under the text.
type choice struct {
	Title   string
	Text    string
	Options []string
	Hints   []string // a mouse-over per option, by index ("" or missing = none); the console prints it under the option
	Tick    string   // the tick box's label ("" = none)
	Ticked  *bool    // the tick box's state: read when shown, set to the player's last state when a button is clicked
	// A folder shown in a read-only text box under Text ("" = none), with option BoxOption as a small button beside it and After
	// as the text under it.
	Box       string
	BoxOption int
	After     string
}

// plain is the screen's whole text for a front end without a text box: the box's folder as a line of its own.
func (c choice) plain() string {
	if c.Box == "" {
		return c.Text
	}
	return strings.TrimRight(c.Text+"\n  "+c.Box+"\n"+c.After, "\n")
}

// ui is what the setup needs from a front end: a window (window_windows.go) or the console (ui_console.go).
type ui interface {
	// Choose shows a question with buttons and returns the index of the one clicked.
	Choose(c choice) int
	// Progress shows a title and a line with a Cancel button (the window turns a wheel; the terminal counts done of total, total
	// 0 = just "working"), and returns true
	// once the player has cancelled. It is called often; a window shows itself on the first call.
	Progress(title, line string, done, total int64) (cancelled bool)
	// PickFolder lets the player pick a folder under the given title, starting at start, and returns it ("" = no pick).
	PickFolder(title, start string) string
	// Close hides the front end.
	Close()
}

type setupDeps struct {
	ui           ui
	survey       func(extra ...string) Survey
	libs         func() []string // Steam's library folders, to look for the depot download in
	clip         func(text string) error
	steam        func(page string) error // opens an allowed Steam page (steamlink.go)
	depot        func() error            // has Steam download Legacy (startDepot)
	steamRunning func() bool             // nil = cannot tell (counts as running, never waited for)
	steamDirs    func() []string         // the Steam accounts' config folders (for the library entry)
	free         func(dir string) (int64, error)
	desktop      func() string
	shortcut     func(lnk, target, args, workDir, icon, desc string) error
	savedBase    func() string // the game's folder in local app data ("" = the settings copy is skipped)
	self         string
	poll         time.Duration // how often a wait looks at Steam's files again
	ctx          context.Context
	say          func(string)
}

func (d setupDeps) sayf(f string, a ...any) {
	if d.say != nil {
		d.say(fmt.Sprintf(f, a...))
	}
}

func (d setupDeps) ask(title, text string, options ...string) int {
	i := d.ui.Choose(choice{Title: title, Text: text, Options: options})
	if i < 0 || i >= len(options) {
		return len(options) - 1 // closing the window is the last button (Cancel / Close)
	}
	return i
}

func (d setupDeps) sleep() {
	t := time.NewTimer(d.poll)
	defer t.Stop()
	select {
	case <-t.C:
	case <-d.ctx.Done():
	}
}

// waitFor follows Steam's files until cond holds, showing the player what it is waiting for. false = cancelled.
func (d setupDeps) waitFor(title, line string, cond func(Survey) bool) bool {
	for d.ctx.Err() == nil {
		if cond(d.survey()) {
			return true
		}
		if d.ui.Progress(title, line, 0, 0) {
			return false
		}
		d.sleep()
	}
	return false
}

// Setup runs the setup (or, with a Legacy copy already there, its check and repair) and reports whether it came to its end.
// Cancelling at any question changes nothing.
func Setup(d setupDeps) bool {
	if d.ctx == nil {
		d.ctx = context.Background()
	}
	defer d.ui.Close()
	surveyLibraries := d.survey
	d.survey = func(extra ...string) Survey { // the Legacy folder an earlier run wrote down is a place to look, too
		if p := d.place(); p != "" {
			extra = append(extra, p)
		}
		return surveyLibraries(extra...)
	}
	for round := 0; round < 4; round++ { // Steam finishing an install changes the picture once
		s := d.survey()
		switch {
		case len(s.Copies) > 0:
			return d.found(s.Copies[0], false)
		case s.Steam == nil:
			if !d.installFromSteam() {
				return false
			}
		case !s.Steam.Complete:
			if !d.waitFor("Waiting For Steam", "Steam is still installing The Isle. This window continues when it's done.\n\nIf Steam isn't downloading it, open Downloads in Steam and start it there.",
				func(s Survey) bool { return s.Steam != nil && s.Steam.Complete }) {
				return false
			}
		case s.Steam.Legacy:
			return d.moveFromSteam(s)
		default:
			return d.steamOther(s)
		}
	}
	return false
}

// found is a Legacy in a folder of its own that is already on this PC. One that is not in the Steam library yet is put there first: at
// once while Steam is closed, after a yes while it is open, because it is closed and started again for that (agreed = the player has
// said that yes on the install screen).
func (d setupDeps) found(root string, agreed bool) bool {
	// a folder without its whole main game file (what is left of a Legacy) is not one to add to Steam and call installed
	said := ""
	line, broken := checkMainPak(root)
	for ; broken; line, broken = checkMainPak(root) {
		switch d.ask("Legacy Can't Start", strings.TrimSpace(said+"\n\n"+line), "Reinstall Legacy", "Uninstall The Isle Legacy", "Close") {
		case 0:
			said, _ = d.downloadAgain(root)
		case 1:
			if d.removeCopy(root) {
				return true
			}
			if !isLegacyBuild(root) {
				return false // a delete that stopped half way
			}
		default:
			return false
		}
	}
	n := readyNote{}
	if said != "" {
		n.rest = "\n\n" + said // the Reinstall
	}
	if again, _ := checkMainPak(root); line != "" && again == "" {
		n.rest += "\n\n" + line // its .sig was put back; what is still wrong, the ready screen says
	}
	if agreed {
		return d.listAndReady(root, n)
	}
	if d.steamDirs == nil {
		return d.ready(root, n)
	}
	dirs := d.steamDirs()
	if len(dirs) == 0 || inSteamLibrary(dirs[0], gameExe(root)) {
		return d.ready(root, n)
	}
	if d.steamRunning == nil || d.steamRunning() {
		if d.ask("Add The Isle Legacy to Steam", "Legacy is in "+root+"\n\nIt isn't in your Steam library yet. Press Add to put it there as The Isle Legacy. "+
			steamRestarts, "Add", "Not Now") != 0 {
			n.entry = "The Isle Legacy isn't in your Steam library yet. Repair The Isle Legacy adds it."
			return d.ready(root, n)
		}
	}
	return d.listAndReady(root, n)
}

// listAndReady puts the Legacy in root into the Steam library, then shows the ready screen.
func (d setupDeps) listAndReady(root string, n readyNote) bool {
	var closed bool
	if n.entry, n.listed, closed = d.addToSteamLibrary(root); closed {
		d.startSteam()
	}
	return d.ready(root, n)
}

// legacyIn is the Legacy game in the folder the player picked, or in the one above it (the game's own TheIsle folder was picked).
// Steam's folders are never it: not the game Steam keeps, and not a download Steam may still be writing.
func (d setupDeps) legacyIn(picked string) (string, error) {
	for _, r := range []string{picked, filepath.Dir(picked)} {
		_, managed := readManifest(r)
		switch {
		case managed:
			return "", errors.New("it's Steam's own The Isle folder")
		case slices.ContainsFunc(d.libs(), func(l string) bool { return sameFolder(r, stagingDir(l)) }):
			return "", errors.New("it's Steam's download folder. Press Start, and that download is used")
		case isLegacyBuild(r) && !fileExists(filepath.Join(r, copyMarker)):
			return filepath.Clean(r), nil
		case checkGameRoot(r) == nil && antiCheat(r) != "":
			return "", errors.New("it has Evrima in it, not Legacy")
		}
	}
	return "", errors.New("there's no Legacy in it. Pick the folder that has TheIsle.exe in it")
}

func (d setupDeps) installFromSteam() bool {
	if d.ask("The Isle Isn't Installed",
		"Steam doesn't have The Isle on this PC yet.\n\nInstall it from Steam first (about 22 GB). Steam installs Legacy by default. "+
			"When that's done, this program moves Legacy to its own folder and switches Steam to Evrima.",
		"Open Steam", "Cancel") != 0 {
		return false
	}
	if err := d.steam("install/" + steamAppID); err != nil {
		d.ask("Couldn't Open Steam", sentence(err)+"\n\nInstall The Isle from Steam yourself, then run this again.", "Close")
		return false
	}
	return d.waitFor("Waiting For Steam", "Click Install in Steam. This window continues when the download is done.",
		func(s Survey) bool { return s.Steam != nil && s.Steam.Complete })
}

// need is room an install takes on the drive of dir; what names it in the middle of a sentence. bySteam = Steam puts it there
// itself, so another place for Legacy does not move it.
type need struct {
	dir     string
	bytes   int64
	what    string
	bySteam bool
}

// room says, a line per need, what the drive has and what is needed, and, when a need does not fit, what the player can do about it.
// A drive Windows will not answer for gets no line: the copy checks again when it starts.
func (d setupDeps) room(needs []need) (text string, fits bool) {
	fits, advice := true, ""
	for _, n := range needs {
		free, err := d.free(existingDir(n.dir))
		if err != nil {
			continue
		}
		drive, about := strings.ToUpper(filepath.VolumeName(n.dir)), fmt.Sprintf("%d GB", (n.bytes+1<<29)>>30)
		if free < n.bytes {
			fits = false
			if !n.bySteam { // the Legacy download has no advice line
				advice = "\nFree up some space, or change the location."
			}
			text += fmt.Sprintf("\nNot enough room on drive %s\nIt has %s free and %s needs about %s.", drive, humanSize(free), n.what, about)
		} else {
			text += fmt.Sprintf("\nDrive %s has %s free, and %s needs about %s.", drive, humanSize(free), n.what, about)
		}
	}
	return text + advice, fits
}

// installScreen shows a case's one install screen with where Legacy goes and whether the drives have the room, before anything
// is changed. Change, beside the folder's text box, opens the folder picker in the folder that holds it. Start with too little
// room, or with a folder that can't be used, comes back to the screen, which says what to do about it. src is the folder the
// game comes from, dest the place offered first, and needs the room the install takes for a given place. It returns the folder
// Legacy goes to ("" = cancelled).
// With c.Options set, those are its buttons: the one before Cancel is for a player who has a Legacy somewhere else already. They pick
// its folder, and have = true: the folder returned is that Legacy.
func (d setupDeps) installScreen(c choice, src, dest string, needs func(dest string) []need) (to string, have bool) {
	c.Title, c.BoxOption = "Legacy and Evrima Side by Side", 1
	if c.Options == nil {
		c.Options = []string{"Start", "Change", "Cancel"}
	}
	notIt := "" // what is wrong with the folder just picked as the player's Legacy: shown once
	c.Text += "\n\nLegacy goes to:"
	refused := ""
	var destErr error
	if _, err := os.Stat(filepath.Dir(dest)); err == nil { // a library with no game yet has no common folder: it is made on Start
		destErr = checkDestination(src, dest)
	}
	if destErr == nil {
		destErr = fitsDrive(src, dest)
	}
	if destErr != nil {
		refused = "\n\nThat folder can't be used: " + destErr.Error()
	}
	for {
		room, _ := d.room(needs(dest))
		c.Box, c.After, notIt = dest, strings.TrimLeft(room+refused+notIt, "\n"), ""
		i := d.ui.Choose(c)
		if i == len(c.Options)-1 {
			i = -1 // Cancel
		}
		switch i {
		case 0:
			// the room again: the tick box may have changed what goes along
			if _, fits := d.room(needs(dest)); fits && destErr == nil {
				return dest, false
			} // the screen comes back, with what to do about it under the room line
		case 1:
			picked := d.ui.PickFolder(pickPlace, filepath.Dir(dest))
			if picked == "" {
				continue
			}
			if !strings.EqualFold(filepath.Base(picked), copyName) {
				picked = filepath.Join(picked, copyName) // the game always gets a folder of its own
			}
			err := checkDestination(src, picked)
			if err == nil {
				err = fitsDrive(src, picked)
			}
			if err != nil {
				refused = "\n\nThat folder can't be used: " + err.Error()
				continue
			}
			dest, refused, destErr = picked, "", nil
		case 2:
			picked := d.ui.PickFolder(pickHave, filepath.Dir(dest))
			if picked == "" {
				continue
			}
			root, err := d.legacyIn(picked)
			if err == nil {
				return root, true
			}
			notIt = "\n\nThat folder can't be used: " + err.Error() + "."
		default:
			return "", false
		}
	}
}

// The folder window's titles: for Change, and for the Legacy the player has already.
const (
	pickPlace = "Pick Where The Isle Legacy Goes"
	pickHave  = "Pick the Folder Legacy Is In"
)

// moveFromSteam is the main install screen when Steam's own install is the Legacy game: that folder becomes the Legacy folder of
// its own in one rename, so the old copy is gone at once and nothing is copied; only a place the player
// picked on another drive takes a copy after it. The tick says whether the player's mods go along or are
// deleted. Steam is closed first, before anything is changed, so a Cancel while it closes leaves everything as it was and brings
// the install screen back. Then the Steam entry, and the switch of Steam to Evrima.
func (d setupDeps) moveFromSteam(s Survey) bool {
	// Steam mends it for much less than a Reinstall would download, but only while Steam is on Legacy: set to Evrima, Verify brings Evrima.
	// Then Legacy is moved as it is, and the ready screen names Reinstall.
	if _, broken := checkMainPak(s.Steam.Root); broken && s.Steam.Branch == "public" {
		d.ask("Legacy Can't Start", "You currently have Legacy installed on Steam, but it's damaged or incomplete, so it can't start.\n\n"+
			"To fix it, in your Steam Library, right click The Isle > Properties > Installed Files > Verify integrity of game files. When Steam is done, run this again.", "Close")
		return false
	}
	next := filepath.Join(filepath.Dir(s.Steam.Root), copyName) // next to Steam's own install
	mods := "No Legacy mods found."
	names, modBytes := ModFiles(s.Steam.Root)
	if len(names) > 0 {
		mods = fmt.Sprintf("Legacy mods found: %s (%s). Untick the box to delete them instead of moving them.", files(len(names)), humanSize(modBytes))
	}
	// Evrima mods left from when Steam was on Evrima stay in Steam's folder and are not mentioned: nothing happens to them.
	size, _ := treeBytes(s.Steam.Root)
	keepMods := true
	screen := choice{
		Text: "You currently have Legacy installed on Steam.\n\nPress Start to move Legacy into its own folder and rename it to The Isle Legacy. " +
			"It will add The Isle Legacy to Steam, so it shows up in your library. " +
			"After that, Steam switches to Evrima and downloads it. " +
			steamRestarts + "\n\n" + mods,
		Tick: "Move Legacy Mods Over Too!", Ticked: &keepMods}
	needs := func(dest string) []need {
		if sameDrive(s.Steam.Root, dest) { // Legacy stays on the drive, and Steam downloads Evrima to it
			return []need{{s.Steam.Root, evrimaBytes, "Evrima", false}}
		}
		n := size + roomMargin // Legacy leaves the drive, which makes the room Evrima needs
		if keepMods {
			n += modBytes
		}
		return []need{{dest, n, "Legacy", false}}
	}
	dest, closed := next, false
	for {
		if dest, _ = d.installScreen(screen, s.Steam.Root, dest, needs); dest == "" {
			return false
		}
		if d.steamRunning == nil || !d.steamRunning() {
			break
		}
		if closed = d.waitSteamClosed(); closed {
			break
		} // cancelled while Steam closed: nothing has changed yet, so the install screen again
	}
	first := dest
	if !sameDrive(s.Steam.Root, dest) {
		first = next // out of Steam's folder in one rename; the copy to the other drive comes after it
	}
	if err := MoveFromSteam(s.Steam.Root, first); err != nil {
		if closed {
			d.startSteam()
		}
		d.ask("Legacy Wasn't Moved", sentence(err)+"\n\nNothing changed. If the game is running, close it and try again.", "Close")
		return false
	}
	var modsErr error
	if !keepMods {
		modsErr = RemoveMods(first)
	}
	n := readyNote{moved: true}
	if first != dest {
		dest, n.rest = d.moveCopy(first, dest)
	}
	modsDir := filepath.Join(dest, filepath.FromSlash(modsRel))
	if modsErr != nil {
		n.rest += "\n\nYour Legacy mods couldn't be deleted (" + modsErr.Error() + "). They're in:\n  " + modsDir
	}
	n.entry, n.listed, _ = d.addToSteamLibrary(dest) // Steam is closed by now, unless it cannot be watched or was started meanwhile
	if d.steamRunning != nil && !d.steamRunning() {
		n.evrima = d.setSteamToEvrima(filepath.Dir(filepath.Dir(s.Steam.Root)))
	}
	return d.ready(dest, n) // Steam left open, or its record not changed: the ready screen says how to pick evrima in Steam
}

// moveCopy takes the Legacy folder to the place the player picked on another drive, with the progress bar (MoveCopy). It returns
// where Legacy is now, and a note for the ready screen when that did not go as asked.
func (d setupDeps) moveCopy(from, to string) (root, note string) {
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	if d.ui.Progress("Moving Legacy", "Starting...", 0, 0) {
		cancel()
	}
	arrived, err := MoveCopy(ctx, d.survey(), from, to, d.self, InstallPlan{FreeBytes: d.free, Say: d.say, Progress: d.bar("Moving Legacy", cancel)})
	switch {
	case !arrived:
		why := err.Error()
		if errors.Is(err, context.Canceled) {
			why = "you cancelled"
		}
		note := "\n\nLegacy wasn't moved to " + to + " (" + why + "). It's in " + from + " instead."
		if fileExists(filepath.Join(to, copyMarker)) { // a folder that was already there keeps what was copied into it
			note += " Part of the copy is still in " + to + ". You can delete it."
		}
		return from, note
	case err != nil:
		return to, "\n\nThe old Legacy folder couldn't be deleted (" + err.Error() + "). Delete it yourself:\n  " + from
	}
	return to, ""
}

// setSteamToEvrima sets Steam's branch of the game to evrima in its install record (Steam is closed) and starts Steam, which then
// downloads Evrima by itself. "" = not set: Steam is started all the same, still on Legacy, and the player picks evrima in Steam.
func (d setupDeps) setSteamToEvrima(steamapps string) (note string) {
	defer d.startSteam()
	if _, err := SetSteamToEvrima(steamapps); err != nil { // the old record is kept next to it as a backup
		d.sayf("Steam was not set to Evrima: %v", err)
		return ""
	}
	return "Steam is starting now and should begin downloading Evrima."
}

// startSteam starts Steam on the game's page: a Steam link opened while Steam is closed starts it.
func (d setupDeps) startSteam() {
	if err := d.steam("nav/games/details/" + steamAppID); err != nil {
		d.sayf("Could not start Steam: %v", err)
	}
}

// steamOther is the main install screen when Steam's files are not the Legacy game (Evrima, or a version this program does not
// know): Steam keeps what it has and Legacy is downloaded next to it, or a finished download from an earlier try is used. One
// screen per case, with the place and the room (installScreen).
func (d setupDeps) steamOther(s Survey) bool {
	from := stagingDir(d.firstLib()) // where Steam's console download lands
	if s.Staging != "" {
		from = s.Staging
	}
	lib := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(from)))) // <lib>/steamapps/content/app_/depot_ -> <lib>
	dest := filepath.Join(lib, "steamapps", "common", copyName)
	if p := d.place(); p != "" && fileExists(filepath.Join(p, copyMarker)) {
		dest = p // a copy into the player's folder that was stopped: the same folder again, where it picks up
	}
	dest, have := d.installScreen(choice{Text: evrimaScreenText(s.Steam.version(), s.Staging),
		Options: []string{"Start", "Change", "I Already Have Legacy", "Cancel"},
		Hints:   []string{"", "", "Pick the folder your Legacy is in. Nothing is downloaded, and your Legacy stays where it is.", ""}}, from, dest,
		func(dest string) (n []need) {
			if s.Staging == "" {
				n = append(n, need{from, downloadLeft(from) + roomMargin, "the Legacy download", true})
			}
			if !sameDrive(from, dest) { // the download cannot be renamed into place there: it is copied
				copied := legacyBytes
				if s.Staging != "" { // only a whole download tells what a stopped copy still lacks
					copied = copyLeft(from, dest, legacyBytes)
				}
				n = append(n, need{dest, copied + roomMargin, "Legacy", false})
			}
			return n
		})
	if dest == "" {
		return false
	}
	if have {
		d.writePlace(dest) // so the survey knows it, for a Reinstall
		return d.found(dest, true)
	}
	if s.Staging != "" {
		return d.fromDownload(s, dest)
	}
	return d.depotRoute(dest)
}

// The install screens' words that Steam is closed and started again by this program, and that the download line is typed into
// Steam's console for the player.
const (
	steamRestarts = "Steam will be closed and started again along the way."
)

// evrimaScreenText is the text of that screen; staging is a finished Legacy download that is already waiting ("" when none).
func evrimaScreenText(version, staging string) string {
	text := "You currently have " + version + " installed on Steam.\n\n"
	if staging != "" {
		return text + "A finished Legacy download is already on this PC:\n  " + staging +
			"\n\nIt gets its own folder and shows up in your Steam library as The Isle Legacy. " + steamRestarts
	}
	return text + "By pressing Start, The Isle Legacy downloads through Steam (about 22 GB), gets its own folder, and shows up in your Steam library as The Isle Legacy. " + steamRestarts
}

// downloadLeft is what Steam still has to write into its depot download folder stage: a stopped download keeps what it has.
func downloadLeft(stage string) int64 {
	have, _ := treeBytes(stage)
	return max(legacyBytes-have, 0)
}

// copyLeft is what a copy of src into dest still has to write: whole, or less when dest holds a stopped copy of ours, which the
// copy picks up (copyNeeds, as InstallCopy counts it).
func copyLeft(src, dest string, whole int64) int64 {
	if fileExists(filepath.Join(dest, copyMarker)) {
		if left, _, err := copyNeeds(src, dest); err == nil {
			return left
		}
	}
	return whole
}

// depotNote is when Steam last wrote its own note on the download into stage. Steam writes it as a download begins and deletes it
// when the download is complete (zero = no note). The size alone shows neither: a download cut off half-way first fills in files
// that already have their size.
func depotNote(stage string) time.Time {
	fi, err := os.Stat(filepath.Join(filepath.Dir(stage), "state_"+steamAppID+"_"+legacyDepot+".patch"))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func (d setupDeps) depotRoute(dest string) bool {
	s, ok := d.downloadLegacy()
	return ok && d.fromDownload(s, dest)
}

// downloadLegacy has Steam download the Legacy game into its depot download folder and waits for it. ok = the survey it returns has
// the finished download (Staging).
func (d setupDeps) downloadLegacy() (s Survey, ok bool) {
	// Steam's console download lands in Steam's own folder, the first library; a stopped download there is picked up
	stage := stagingDir(d.firstLib())
	left := downloadLeft(stage) + roomMargin
	if free, err := d.free(d.firstLib()); err == nil && free < left {
		d.ask("Not Enough Room", fmt.Sprintf("The Legacy download needs about %d GB more space. This drive has %s free. Free up some space and run this again.", (left+1<<29)>>30, humanSize(free)), "Close")
		return s, false
	}
	if d.ui.Progress("Downloading Legacy", startingDownload, 0, 0) {
		return s, false
	}
	var first int64    // the size, and
	var note time.Time // Steam's note, before Steam was told
	line, looks := "", 0
	seen, gone := false, 0 // Steam ran since it was told; looks in a row without it
	begin := func() {
		first, _ = treeBytes(stage)
		note, looks, seen, gone = depotNote(stage), 0, false, 0
		// Steam downloads it with the player's own account; this program never asks for it.
		if err := d.depot(); err != nil {
			d.sayf("Steam did not take the download: %v", err)
			looks = startLooks
		}
	}
	begin()
	// Steam may still write a file at the whole size, so the size has to hold still; one that holds above it has files Legacy has not
	var size, last int64 = 0, -1
	var lastNote time.Time
	still := 0
	for whole := 0; d.ctx.Err() == nil; last = size {
		size, _ = treeBytes(stage)
		if now := depotNote(stage); size != last || !now.Equal(lastNote) {
			still, lastNote = 0, now
		} else {
			still++
		}
		switch {
		case size < legacyBytes || !depotNote(stage).IsZero():
			whole = 0
		case size != last:
			whole = 1
		default:
			whole++
		}
		if whole >= doneLooks {
			break
		}
		if d.steamRunning != nil && d.steamRunning() {
			seen, gone = true, 0
		} else if gone++; seen && gone >= goneLooks {
			begin() // Steam was closed or crashed, and the download stopped with it: told again, it goes on from there
		}
		total := legacyBytes
		switch {
		case size != first || !depotNote(stage).Equal(note):
			line = "Legacy is downloading through Steam. This window will continue automatically when it's finished."
			if still == stillLooks { // Steam was restarted too fast to be seen gone, or gave up; a download that goes on isn't disturbed
				still = 0
				d.depot()
			}
		case looks < startLooks:
			line, total = startingDownload, 0
			if looks == againLooks {
				d.depot() // an error is the same as no answer: the player pastes it later
			}
		case looks == startLooks:
			line = d.pasteByHand()
		}
		looks++
		if d.ui.Progress("Downloading Legacy", line, size, total) {
			return s, false
		}
		d.sleep()
	}
	if d.ctx.Err() == nil && size > legacyBytes {
		d.ask("Download Has Extra Files", "Steam's download folder has more files than Legacy has:\n  "+stage+
			"\nDelete that folder and run this again to download Legacy fresh.", "Close")
		return s, false
	}
	if s = d.survey(); s.Staging == "" {
		d.ask("Download Not Finished", "The Legacy download isn't finished yet. Run this again when Steam's console says it's done.", "Close")
		return s, false
	}
	return s, true
}

const startingDownload = "Starting the download in Steam. This can take a minute..."

// pasteByHand is for a Steam that did not begin the download: the command goes on the clipboard, Steam's console opens, and the
// player pastes it there. It returns what the window says meanwhile.
func (d setupDeps) pasteByHand() string {
	if err := d.clip(depotCommand); err != nil {
		d.ask("Couldn't Copy The Command", sentence(err)+"\n\nType this into Steam's console yourself:\n  "+depotCommand, "Continue")
	}
	if err := d.steam("open/console"); err != nil {
		d.ask("Couldn't Open Steam", sentence(err)+"\n\nTo open Steam's console yourself: copy and paste "+steamScheme+"open/console into your browser's address bar. Then copy and paste this in and press Enter:\n  "+depotCommand, "Continue")
	}
	return "The download hasn't started yet. Click Steam's console, press Ctrl+V, then Enter. The command is:  " + depotCommand
}

func (d setupDeps) firstLib() string {
	if l := d.libs(); len(l) > 0 {
		return l[0]
	}
	return "."
}

// fromDownload moves the finished depot download into the Legacy folder the player confirmed.
func (d setupDeps) fromDownload(s Survey, dest string) bool {
	os.MkdirAll(filepath.Dir(dest), 0o755) // a library with no game installed yet has no common folder
	d.writePlace(dest)                     // a copy that is stopped is offered the same folder again (steamOther)
	res, err := d.install(InstallPlan{Source: s.Staging, Dest: dest, FromStaging: true, Bytes: legacyBytes})
	if err != nil {
		return false
	}
	var n readyNote
	if res.Leftover != "" { // Legacy was copied to another drive, so the download is still on the disk
		n.rest = "\n\n" + leftover(res.Leftover)
	}
	return d.listAndReady(res.Dest, n)
}

// bar is a copy's progress on the player's bar; their Cancel calls cancel.
func (d setupDeps) bar(title string, cancel func()) CopyProgress {
	var last int64 = -1
	var at time.Time
	return func(done, total int64, file string) {
		if total <= 0 {
			return
		}
		// A bar needs no more updates than a step per mille, but a Cancel is looked for at least every quarter second and always at
		// the end, where the last checks run before anything is deleted.
		if permille := done * 1000 / total; permille != last || time.Since(at) >= 250*time.Millisecond || done >= total {
			last, at = permille, time.Now()
			if d.ui.Progress(title, file, done, total) {
				cancel()
			}
		}
	}
}

// install runs InstallCopy with the player's progress bar and Cancel button.
func (d setupDeps) install(p InstallPlan) (InstallResult, error) {
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	p.FreeBytes, p.Say, p.Progress = d.free, d.say, d.bar("Copying Legacy", cancel)
	if d.ui.Progress("Copying Legacy", "Starting...", 0, 0) {
		cancel()
	}
	res, err := InstallCopy(ctx, p)
	switch {
	case errors.Is(err, context.Canceled):
		d.ask("Stopped", "Nothing is lost. Run this again and it picks up where it stopped.", "Close")
	case err != nil:
		d.ask("Setup Stopped", sentence(err), "Close")
	}
	return res, err
}

// readyNote is what the setup did just before the ready screen, in the order the screen shows it.
type readyNote struct {
	entry  string // the Steam library entry: the first line
	listed bool   // the entry is in Steam's list (entry is not a "couldn't add" note)
	moved  bool   // Legacy was moved just now
	saved  string // Legacy's own settings folder couldn't be made
	evrima string // goes under the line about Evrima
	rest   string // warnings and what a button did: last, each with its own blank line in front
	bad    string // why Legacy can't start: it ends the text in place of "You're all set"
}

// base is the game's folder in local app data ("" = unknown: the settings copy and the place file are skipped).
func (d setupDeps) base() string {
	if d.savedBase == nil {
		return ""
	}
	return d.savedBase()
}

func (d setupDeps) placePath() string {
	if d.base() == "" {
		return ""
	}
	return filepath.Join(d.base(), placeFile)
}

// place is the Legacy folder an earlier run wrote down ("" = none).
func (d setupDeps) place() string {
	b, err := os.ReadFile(d.placePath())
	if p := strings.TrimSpace(string(b)); err == nil && filepath.IsAbs(p) {
		return p
	}
	return ""
}

// writePlace writes down the Legacy folder, for a later run.
func (d setupDeps) writePlace(root string) {
	if p := d.placePath(); p != "" && os.MkdirAll(filepath.Dir(p), 0o755) == nil {
		os.WriteFile(p, []byte(root+"\r\n"), 0o644)
	}
}

// ready is the end of the setup, and what a later run shows: the copy checked (steam_appid.txt), its place written down, Legacy's own
// settings folder, then the buttons for repairing, the desktop shortcut and removing the copy. Each button does only what it says,
// when clicked.
func (d setupDeps) ready(root string, n readyNote) bool {
	if _, err := InstallCopy(d.ctx, InstallPlan{Dest: root, Say: d.say}); err != nil {
		d.ask("Couldn't Check Legacy", sentence(err), "Close")
		return false
	}
	d.writePlace(root)
	n.saved = d.separateSaved()
	if isLegacyBuild(root + ".old") {
		n.rest += "\n\nThere's an older Legacy in " + root + ".old. If any mods are missing, look in there. Delete it when you don't need it anymore."
	}
	damaged := "" // what Repair's full check found; it stays true until a Reinstall
	for {
		n.bad = damaged
		if line, _ := checkMainPak(root); line != "" {
			if again, _ := checkMainPak(root); again == "" {
				n.rest += "\n\n" + line // it just put the .sig back
			} else {
				n.bad = again
			}
		}
		switch d.ui.Choose(choice{Title: "Legacy Is Installed", Text: d.readyText(root, n),
			Options: []string{"Repair The Isle Legacy", "Add Desktop Shortcut", "Uninstall The Isle Legacy", "Done"},
			Hints:   []string{repairHint, "", removeHint, ""}}) {
		case 0:
			n, damaged = readyNote{}, d.repair(root)
		case 1:
			n = readyNote{rest: d.desktopShortcut(root)}
		case 2:
			if d.removeCopy(root) {
				return true
			}
			if !isLegacyBuild(root) {
				return false // a delete that stopped half way: there is no whole Legacy left to show
			}
			n = readyNote{}
		default:
			return true
		}
	}
}

// The mouse-overs of the ready screen's buttons.
const (
	repairHint = "Fixes the usual problems: The Isle Legacy missing from your Steam library, the Steam subnet error, or Legacy and Evrima sharing settings again. " +
		"You can also reset Legacy's settings or download Legacy again from there."
	removeHint = "Deletes The Isle Legacy folder and takes it out of your Steam library. Steam's default The Isle is never touched."
)

// repair is the Repair Legacy button. First the quick fix, which changes nothing that works: the file
// Legacy needs to find Steam, the main game file and its .sig, Legacy's own settings folder, and the Steam library entry with its flag
// for that folder. Then the whole main game file is read, and the two
// bigger fixes are buttons. It returns the damage that reading found, unless a Reinstall replaced the file ("" = none).
func (d setupDeps) repair(root string) (damaged string) {
	missing := !fileExists(filepath.Join(filepath.Dir(gameExe(root)), appIDFile))
	var lines []string // what was fixed: a thing that was fine gets no line
	switch _, err := InstallCopy(d.ctx, InstallPlan{Dest: root, Say: d.say}); {
	case errors.Is(err, errNotLegacy): // the check before the write refused the folder
		lines = append(lines, "Game files: couldn't be checked ("+err.Error()+").")
	case err != nil:
		lines = append(lines, "Steam file ("+appIDFile+"): couldn't be written ("+err.Error()+").")
	case missing:
		lines = append(lines, "Steam file ("+appIDFile+"): was missing, put back. That fixes the Steam subnet error.")
	}
	l, broken := checkMainPak(root)
	if l != "" {
		lines = append(lines, l)
	}
	if d.base() != "" {
		switch res, err := CopySaved(d.ctx, d.base()); {
		case err != nil:
			lines = append(lines, "Settings folder: couldn't be made ("+err.Error()+").")
		case res.Existing: // fine
		case res.NoSource:
			lines = append(lines, "Settings folder: Legacy makes it when it starts.")
		default:
			lines = append(lines, "Settings folder: was missing, made from your current settings.")
		}
	}
	entry, _, closed := d.addToSteamLibrary(root)
	if closed {
		d.startSteam() // Steam was closed for the entry, so it is started again
	}
	if !broken { // last, because it takes minutes: a Cancel here keeps the fixes above
		ctx, cancel := context.WithCancel(d.ctx)
		defer cancel()
		switch err := scanMainPak(ctx, root, d.bar("Checking Legacy", cancel)); {
		case errors.Is(err, context.Canceled):
			lines = append(lines, "You cancelled the check of Legacy's main game file.")
		case err == errPakDamaged:
			damaged = err.Error()
			lines = append(lines, damaged)
		}
	}
	if len(lines) == 0 && (entry == "" || entry == entryThere) {
		lines = append(lines, "Nothing needed fixing.")
	}
	if entry != "" {
		lines = append(lines, entry)
	}
	if !closed && d.steamRunning != nil && !d.steamRunning() {
		lines = append(lines, "Steam isn't running. Start Steam before you play Legacy.")
	}
	for {
		switch d.ask("Repair The Isle Legacy", strings.Join(lines, "\n")+
			"\n\nStill not working?\n- Fix Settings resets Legacy's settings.\n- Reinstall Legacy replaces the game files with a fresh copy from Steam.",
			"Fix Settings", "Reinstall Legacy", "Back") {
		case 0:
			if r := d.fixSettings(); r != "" {
				lines = []string{r}
			}
		case 1:
			r, replaced := d.downloadAgain(root)
			if r != "" {
				lines = []string{r}
			}
			if replaced {
				damaged = ""
			}
		default:
			return damaged
		}
	}
}

// fixSettings is the Repair screen's "Fix Settings": Legacy's own settings folder is set aside (never deleted) and made again from
// the player's current settings, or left for the game to make new. It returns what happened ("" = nothing was done).
func (d setupDeps) fixSettings() string {
	if d.base() == "" {
		return "The game's settings folder couldn't be found on this PC."
	}
	// The copy comes from the game's shared Saved folder: where Legacy's settings were before this program gave it its own.
	i := d.ask("Fix Settings",
		"Use this if Legacy's graphics, sound or key settings are messed up.\n\n"+
			"Copy my old settings: Legacy gets back the settings, key bindings and server favourites you had before it got its own folder.\n\n"+
			"Reset to default: Legacy starts with the game's default settings, like a new install.\n\n"+
			"Either way, Legacy's settings as they are now are kept as a backup, not deleted. Close Legacy first.",
		"Copy my old settings", "Reset to default", "Back")
	if i > 1 {
		return ""
	}
	aside, copied, err := ResetSaved(d.ctx, d.base(), i == 1)
	if err != nil {
		return "Legacy's settings weren't changed: " + err.Error()
	}
	text := "Legacy starts with default settings next time."
	if copied {
		text = "Legacy has your old settings again."
	}
	if aside != "" {
		text += " The backup is in " + aside
	}
	return text
}

// downloadAgain is the Repair screen's "Reinstall Legacy": Steam downloads a fresh Legacy (or a finished download that is
// already waiting is used), and it takes the place of the copy's game files, mods kept (ReplaceCopy). It returns what happened
// ("" = nothing was done), and whether the game files are the fresh ones now.
func (d setupDeps) downloadAgain(root string) (said string, replaced bool) {
	s := d.survey()
	err := checkRemovable(s, root, d.self) // what would stop it at the end is said now, not after the download
	if err == nil {
		err = checkAside(root)
	}
	if err != nil {
		return replacedText(InstallResult{}, err), false
	}
	from := s.Staging
	if from == "" {
		from = stagingDir(d.firstLib())
	}
	if !sameDrive(from, root) { // the fresh game is copied in while the old one is still there
		if text, fits := d.room([]need{{root, legacyBytes + roomMargin, "a fresh Legacy", true}}); !fits {
			return "Legacy wasn't replaced." + text + "\nFree up some space and try again.", false
		}
	}
	text := "This downloads a fresh Legacy through Steam (about 22 GB) and replaces the game files in:\n  " + root +
		"\nYour mods, settings and saves are kept. Close Legacy first."
	if s.Staging != "" {
		text = "A finished Legacy download is already on this PC:\n  " + s.Staging + "\n\nStart replaces the game files in\n  " + root +
			"\nwith it. Your mods, settings and saves are kept. Close Legacy first."
	}
	if d.ask("Reinstall Legacy", text, "Start", "Cancel") != 0 {
		return "", false
	}
	if s.Staging == "" {
		var ok bool
		if s, ok = d.downloadLegacy(); !ok {
			return "", false
		}
	}
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	if d.ui.Progress("Copying Legacy", "Starting...", 0, 0) {
		cancel()
	}
	res, err := ReplaceCopy(ctx, s, root, d.self, InstallPlan{Bytes: legacyBytes, FreeBytes: d.free, Say: d.say, Progress: d.bar("Copying Legacy", cancel)})
	return replacedText(res, err), res.Arrived
}

// replacedText is the Repair screen's line after ReplaceCopy.
func replacedText(res InstallResult, err error) string {
	text := "Legacy was replaced with a fresh copy from Steam. Your mods, settings and saves were kept."
	switch {
	case res.OldCopy != "" && errors.Is(err, context.Canceled):
		return "You cancelled, but your old Legacy couldn't be put back. It's in " + res.OldCopy + "."
	case errors.Is(err, context.Canceled):
		return "You cancelled, so Legacy wasn't replaced."
	case err != nil && res.Arrived: // the fresh game is in place; the error says what is left to do
		text = sentence(err)
	case err != nil:
		return "Legacy wasn't replaced: " + strings.TrimSuffix(err.Error(), ".") + "."
	}
	if res.Leftover != "" {
		text += " " + leftover(res.Leftover)
	}
	return text
}

// readyText is the ready screen: what was just done, where Legacy is and how to play it, and what Steam has now.
func (d setupDeps) readyText(root string, n readyNote) string {
	s := d.survey()
	// Layout: what was just done, the library line and how to play first, then where Legacy is.
	text := "Legacy is in " + root + "\nPlay it from The Isle Legacy in your Steam library."
	if n.entry != "" {
		where := "Legacy is in " + root + "."
		if n.moved {
			where = "Legacy has been moved to " + root + "."
		}
		text = n.entry
		if n.listed {
			text += " Play it from The Isle Legacy in your Steam library."
		}
		text += "\n" + where
	}
	if n.saved != "" {
		text += "\n\n" + n.saved
	}
	text += "\n\n" + savedNote
	evrima := ""
	switch {
	case s.Steam == nil:
		evrima = "Evrima isn't installed yet. If Steam doesn't download it by itself, " + pickEvrima + ". Then let it download."
	case !s.Steam.Complete && !s.Steam.Legacy:
		evrima = "Steam is still downloading Evrima."
	case s.Steam.Legacy:
		evrima = "Steam still has Legacy too, so you have two copies. To switch Steam to Evrima, " + pickEvrima + "."
	case s.Steam.version() != "Evrima":
		evrima = "Steam's own copy of The Isle wasn't changed."
	} // Evrima ready in Steam: nothing to say
	if n.evrima != "" {
		evrima = strings.TrimPrefix(evrima+"\n"+n.evrima, "\n")
	}
	if evrima != "" {
		text += "\n\n" + evrima
	}
	end := "You're all set. It's now safe to press Done."
	if n.bad != "" {
		end = n.bad
		if strings.Contains(end, "Reinstall Legacy") {
			end += " It's under Repair The Isle Legacy."
		}
	}
	return text + n.rest + "\n\n" + end
}

// pickEvrima is how the player sets Steam to Evrima by hand, worded once.
const pickEvrima = "in your Steam Library, right click The Isle (Not The Isle Legacy) > Properties > Betas > evrima"

// leftover is the line about a download that was copied into place, not moved, so it is still on the disk. This program deletes
// nothing in Steam's folders.
func leftover(dir string) string {
	return "The Legacy download (about 22 GB) is still in:\n  " + dir + "\nYou can delete it."
}

// separateSaved makes Legacy's own settings folder once, from a copy of the shared one.
func (d setupDeps) separateSaved() string {
	if d.base() == "" {
		return ""
	}
	shared, _ := savedPaths(d.base())
	if _, err := CopySaved(d.ctx, d.base()); err != nil {
		return "Couldn't make Legacy's settings folder (" + err.Error() + "). Legacy will make an empty one when it starts. Nothing in " + shared + " was changed."
	}
	return ""
}

// savedNote is on every ready screen: where Legacy's settings are, and what keeps them apart from Evrima's.
const savedNote = "Legacy now keeps its settings and saves in its own folder: AppData\\Local\\TheIsle\\Saved_" + savedSuffix +
	". For that to work, keep " + savedFlag + " in its Steam launch options."

func (d setupDeps) desktopShortcut(root string) string {
	if d.desktop == nil || d.shortcut == nil {
		return "\n\nDesktop shortcuts can't be made on this PC."
	}
	if _, err := MakeShortcut(root, d.desktop(), d.shortcut); err != nil {
		return "\n\nCouldn't add the desktop shortcut (" + err.Error() + ")."
	}
	return "\n\nShortcut added to your desktop."
}

// entryThere is the note when the Steam entry was already there and right.
const entryThere = steamAppName + " is already in your Steam library. Don't see it? Close Steam completely and start it again."

// addToSteamLibrary adds the one Steam library entry (for the Steam account used last) and returns the note for the
// window. Steam reads its list only when it starts, and may write its own list back as it closes, so while Steam runs the entry is
// written now, the program closes Steam, and the entry is written again once Steam has closed.
// listed = the entry is in Steam's list; closed = Steam was running and is closed now: the caller starts it again.
func (d setupDeps) addToSteamLibrary(root string) (note string, listed, closed bool) {
	var dirs []string
	if d.steamDirs != nil {
		dirs = d.steamDirs()
	}
	if len(dirs) == 0 {
		return "Couldn't find a Steam account on this PC, so nothing was added. You can add it yourself in Steam: Games > Add a Non-Steam Game to My Library > Browse:\n  " + gameExe(root) +
			"\nThen set its Launch Options to:\n  " + savedFlag, false, false
	}
	cfg := dirs[0]           // several accounts on this PC: the one used last, which is the one signed in (no question)
	pruned := d.pruneSteam() // an old entry for a copy that was deleted or moved would show as a second The Isle Legacy
	res, err := AddSteamShortcut(cfg, gameExe(root))
	switch {
	case err != nil:
		note = "Couldn't add The Isle Legacy to your Steam library (" + err.Error() + ")."
		if !pruned {
			note += " Nothing in Steam was changed."
		}
		return note, false, false
	case res.Existing && !res.Fixed && !res.FolderFixed:
		return entryThere, true, false
	}
	added := steamAppName + " was added to your Steam library." // the old list is kept next to it (res.Backup)
	switch {
	case res.Fixed:
		added = steamAppName + "'s Steam entry had lost the launch option that keeps Legacy's settings apart. It's back."
	case res.FolderFixed:
		added = "Steam's Browse local files now works for " + steamAppName + "."
	}
	if d.steamRunning == nil || d.steamRunning() {
		if !d.waitSteamClosed() {
			return added + " Close Steam completely (Steam > Exit) and start it again to see it. Still missing? Run this again and click Repair The Isle Legacy.", true, false
		}
		closed = true
		d.pruneSteam()                                                  // Steam's write-back may have brought old entries back too
		if _, err := AddSteamShortcut(cfg, gameExe(root)); err != nil { // puts it back if Steam wrote its old list as it closed
			return added + " It couldn't be checked after Steam closed (" + err.Error() + "). Don't see it? Run this again and click Repair The Isle Legacy.", false, closed
		}
	}
	switch {
	case res.Fixed:
		return added + " Steam uses it when it starts again.", true, closed
	case res.FolderFixed:
		return added, true, closed
	}
	return added + " It will show up when Steam starts again.", true, closed
}

// pruneSteam takes our Steam entries whose game program is gone out of every account's library. true = one was removed.
func (d setupDeps) pruneSteam() bool {
	removed := false
	if d.steamDirs != nil {
		for _, cfg := range d.steamDirs() {
			if r, err := PruneSteamShortcuts(cfg); err == nil && r.Removed > 0 {
				removed = true
			}
		}
	}
	return removed
}

// waitSteamClosed asks Steam to close with its own exit link and waits for it. If Steam is still open
// after closeWait looks (a game is running, or Steam did not take the link), the player is asked to close it.
// false = cancelled (or Steam cannot be watched); Steam is then started again if it was asked to close.
func (d setupDeps) waitSteamClosed() bool {
	title, line := "Closing Steam", "Steam is closing. It starts again in a moment."
	sent := d.steamRunning != nil && d.steam != nil && d.steam("exit") == nil
	for i := 0; d.steamRunning != nil && d.ctx.Err() == nil; i++ {
		if !d.steamRunning() {
			// a Cancel clicked since the last look still wins: the front end keeps answering cancelled once it was clicked
			if i == 0 || !d.ui.Progress(title, line, 0, 0) {
				return true
			}
			break
		}
		if !sent || i >= closeWait {
			title, line = "Close Steam To Continue", "Please close Steam to continue (Steam > Exit). "+
				"This allows The Isle Legacy to show up in your Steam Library once Steam is restarted."
		}
		if d.ui.Progress(title, line, 0, 0) {
			break
		}
		d.sleep()
	}
	if sent {
		d.startSteam() // it may be closing already: it comes back as it was
	}
	return false
}

// removeCopy deletes the Legacy copy after a yes that names it and its size, then takes out our desktop shortcut and Steam entry.
// true = it was removed.
func (d setupDeps) removeCopy(root string) bool {
	s := d.survey()
	if err := checkRemovable(s, root, d.self); err != nil {
		d.ask("Nothing Was Deleted", sentence(err), "Close")
		return false
	}
	size, _ := treeBytes(root)
	mods, _ := treeBytes(filepath.Join(root, filepath.FromSlash(modsRel))) // treeBytes leaves the mods folder out of a game's size
	size += mods
	keep := "Legacy's settings and saves are kept. Delete them yourself if you want them gone."
	if d.base() != "" {
		_, own := savedPaths(d.base())
		keep = "Legacy's settings and saves are kept in " + own + ". Delete that folder yourself if you want them gone."
	}
	also := ""
	if names := otherThings(root); len(names) > 0 {
		also = "\n\nThat folder has other things in it too, and they're deleted with it: " + someOf(names) + "."
	}
	if d.ask("Uninstall The Isle Legacy?",
		fmt.Sprintf("This deletes:\n  %s\n(%s). Steam's own copy of The Isle isn't touched.%s\n\n%s", root, humanSize(size), also, keep),
		"Delete it", "Keep it") != 0 {
		return false
	}
	// A running Steam writes its own list back as it closes, which would bring the entry back pointing at a deleted program, so Steam
	// is closed first and started again afterwards.
	if d.steamRunning != nil && d.steamRunning() {
		if !d.waitSteamClosed() {
			return false // cancelled while Steam closed: nothing was deleted
		}
		defer d.startSteam()
	}
	stillThere := ""
	if d.steamRunning == nil { // Steam cannot be watched, so it was not closed
		stillThere = "\nSteam is open, so you may still see The Isle Legacy in your library until Steam restarts.\n\n" +
			"Still there after that? Right-click it > Manage > Remove non-Steam game from your library."
	}
	// The folder first, then the Steam entry: the entry goes only once its program is gone, so a delete stopped by a locked file
	// leaves a working entry, not a half-deleted game with none.
	delErr := RemoveCopy(s, root, d.self)
	uninstalled := d.pruneSteam()
	if err := delErr; err != nil {
		text := sentence(err)
		if uninstalled {
			text += "\n\nThe Isle Legacy was uninstalled from your Steam library."
		}
		d.ask("Couldn't Delete Legacy", text+stillThere, "Close")
		return false
	}
	os.Remove(d.placePath())
	if d.desktop != nil { // the shortcut goes too
		if lnk := shortcutFile(d.desktop()); lnk != "" {
			os.Remove(lnk)
		}
	}
	text := "Legacy's files were deleted from:\n  " + root
	if uninstalled {
		text = "The Isle Legacy was uninstalled from your Steam library and Legacy's files were deleted from:\n  " + root
	}
	d.ask("Uninstalled", text+stillThere, "Close")
	return true
}

// files is a count of files in words ("1 file", "3 files").
func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// sentence is an error that opens a message, as a sentence: a capital first letter and a full stop. Go's errors start small and end without one.
func sentence(err error) string {
	s := strings.TrimSpace(err.Error())
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	s = string(unicode.ToUpper(r)) + s[n:]
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
		s += "."
	}
	return s
}
