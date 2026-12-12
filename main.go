// The Isle Dual Install For Legacy and Evrima: Steam keeps Evrima (and keeps it updated), Legacy gets a folder of its own beside it,
// with its own settings and saves, in the Steam library as "The Isle Legacy". Free, and not tied to any server or mod.
//
// Its source is public and this file is where it starts. What it does and never does is written in README.md and enforced by tests
// (dual_test.go). Short version: it has no network code at all, never asks for a login, moves or copies only the game files Steam put
// on this PC, writes two files of Steam's (its shortcuts file for the library entry, and the branch line of its record of the game
// so Steam downloads Evrima), has Steam run one console command, the Legacy download, and deletes nothing without the player's say.
//
// Where things are:
//   - setup.go: the setup's screens and steps, from what is on the PC to "Legacy Is Installed", repair and uninstall
//   - game.go, legacy.go: finding Steam's libraries and the game, and telling Legacy from Evrima (the survey; read only)
//   - install.go, copytree.go: putting Legacy in its own folder (a move or a copy that can resume), its mods, removing the copy
//   - saveddir.go: Legacy's own settings and saves folder (Saved_Legacy)
//   - steamshortcut.go, steambranch.go: the two Steam files written (the library entry, the branch line)
//   - steamlink.go, steam_windows.go: Steam's pages and its download command, whether it runs
//   - steamlink_windows.go: opening a Steam page (a steam:// link) through Windows
//   - shortcut_windows.go, disk_windows.go, clipboard_windows.go: the desktop shortcut, free space, the clipboard
//   - volume_windows.go: which volume (drive) a folder is on, so a move on one drive is a rename, not a copy
//   - window_windows.go, theme_windows.go: the window and its look; ui_console.go, console_windows.go: the same in a terminal
//   - instance_windows.go: one setup at a time
//   - *_other.go: stand-ins so the tests build on other systems (there the program only runs in a terminal)
package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// version is this program's own version.
const version = "0.1.3"

// notAffiliated is the small line at the bottom of every screen, so nobody takes this for the game's own developers' work.
const notAffiliated = "Fan-made. Not affiliated with Afterthought LLC, the developers of The Isle."

const helpText = `The Isle Dual Install For Legacy and Evrima

  "The Isle Dual Install.exe"             the setup (a small window); run again: check, repair, Steam entry, shortcut, remove the copy
  "The Isle Dual Install.exe" --console   the same as questions in this terminal instead of a window
  "The Isle Dual Install.exe" --survey    print what it finds on this PC (read only): Steam's install, Legacy copies, the download folder
What it does and never does: README.md.
` + notAffiliated + "\n"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "--help", "-h", "/?":
			attachConsole()
			fmt.Print(helpText)
			return 0
		case "--survey": // what is on this PC, read only: for a player to paste into a bug report
			attachConsole()
			for _, l := range realSurvey().report() {
				fmt.Println(l)
			}
			return 0
		case "--console":
			return setup(true)
		default: // not one of ours: say so, and what is
			attachConsole()
			fmt.Fprintf(os.Stderr, "Unknown option: %s\n\n", args[0])
			fmt.Print(helpText)
			return 2
		}
	}
	return setup(false)
}

// say prints a line (the console; a window program without a console prints nowhere).
func say(s string) { fmt.Println(s) }

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

// realUI is the window when one can be made, otherwise (or when asked) the console.
func realUI(console bool) ui {
	if !console {
		if w := newWindowUI(); w != nil {
			if s, ok := w.(interface{ start() error }); ok && s.start() == nil {
				return w
			}
		}
	}
	attachConsole()
	say(notAffiliated)
	return newConsoleUI()
}

func setup(console bool) int {
	if !oneInstance() { // two setups at once would write the same half-copied files
		alreadyOpen(console)
		return 1
	}
	var lines func(string)
	if console {
		lines = say
	}
	ok := Setup(setupDeps{
		ui:           realUI(console),
		survey:       realSurvey,
		libs:         steamLibraries,
		clip:         copyToClipboard,
		steam:        openSteamPage,
		depot:        startDepot,
		steamRunning: steamRunning,
		steamDirs:    func() []string { return steamConfigDirs(steamPath()) },
		free:         freeBytes,
		desktop:      desktopDir,
		shortcut:     makeShortcut,
		savedBase:    savedBase,
		self:         selfPath(),
		poll:         4 * time.Second,
		say:          lines,
	})
	if ok {
		return 0
	}
	return 1
}
