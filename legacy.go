package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Finding the Legacy game on this PC, read only: Steam's own install (and the branch it is on), a separate copy of Legacy
// next to it, and the folder Steam's depot download leaves behind. Nothing here writes a file.
//
// The rule these answers serve: at most ONE Legacy copy on the PC. Steam's own install counts when
// the files in it are the Legacy build, every separate copy counts, and so does a finished depot download that has not been
// moved into a copy yet.

// The Legacy depot as Steam has it (SteamCMD). legacyDepot is The Isle's one depot (shared by Legacy and the Evrima beta; the
// branch picks the manifest); legacyManifest is the default "public" branch's manifest and legacyBytes its installed size. A new
// Legacy build needs a new release of this program for the console download; a PC whose Steam is on Legacy always has the current one.
const (
	legacyDepot    = "376212"
	legacyManifest = "923669276770277096"
)

var legacyBytes int64 = 22223594178 // a var only so the tests can use a small made-up download

// gameExeRel is the game program next to which steam_appid.txt goes (a copy of Legacy that Steam did not install needs it,
// or the game stops with a Steam subnet error).
const gameExeRel = "TheIsle/Binaries/Win64/TheIsleClient-Win64-Shipping.exe"

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// isLegacyBuild says whether the files in root are the Legacy build of the game: a game program, a Paks folder with at
// least one .pak, no anti-cheat folder and no IoStore containers (.utoc/.ucas: the Evrima build). Containers beside Legacy's own main
// file are Evrima mods the player put there, unless Evrima's global one is among them. It reads the files, not
// Steam's record, because for a moment after a branch switch the two can disagree.
func isLegacyBuild(root string) bool {
	if checkGameRoot(root) != nil || antiCheat(root) != "" {
		return false
	}
	if !fileExists(filepath.Join(root, "TheIsle.exe")) && !fileExists(filepath.Join(root, filepath.FromSlash(gameExeRel))) {
		return false
	}
	ents, err := os.ReadDir(filepath.Join(root, filepath.FromSlash("TheIsle/Content/Paks")))
	if err != nil {
		return false
	}
	sawPak, sawMain, containers := false, false, false
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		switch name := strings.ToLower(e.Name()); filepath.Ext(name) {
		case ".utoc", ".ucas":
			if strings.HasPrefix(name, "global.") {
				return false
			}
			containers = true
		case ".pak":
			sawPak = true
			sawMain = sawMain || strings.EqualFold(name, mainPak)
		}
	}
	return sawPak && (sawMain || !containers)
}

// The bits of StateFlags in Steam's record: the game is installed, and Steam is working on an update right now.
const (
	stateInstalled = 4
	stateUpdating  = 256 | 1024
)

// steamInstall is Steam's own install of the game, as Steam's install record says.
type steamInstall struct {
	Root     string
	Branch   string // "public" is the default branch (Legacy)
	Complete bool   // Steam's record says fully installed (Evrima also with an update waiting: Steam may never start that by itself)
	Legacy   bool   // the files in Root are the Legacy build
	Build    string // Steam's build id of what it installed
}

// Survey is what is on this PC, as far as the install folders of Steam's libraries (and a folder the caller adds) show.
type Survey struct {
	Steam   *steamInstall // nil when Steam has no install of the game
	Copies  []string      // separate Legacy copies: not Steam's install, the Legacy build
	Staging string        // the depot download folder when a whole Legacy game is in it ("" when none)
}

// stagingDir is where Steam's `download_depot` leaves a depot inside a library.
func stagingDir(lib string) string {
	return filepath.Join(lib, "steamapps", "content", "app_"+steamAppID, "depot_"+legacyDepot)
}

func sameFolder(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// surveyLibs looks in the given Steam library folders (and extra game folders, such as the one this program runs from).
func surveyLibs(libs []string, extra ...string) Survey {
	var s Survey
	seen := map[string]bool{}
	for _, l := range libs {
		steamapps := filepath.Join(l, "steamapps")
		if b, err := os.ReadFile(manifestPath(steamapps)); err == nil && s.Steam == nil {
			if m, ok := parseManifest(string(b)); ok {
				root := filepath.Join(steamapps, "common", m.InstallDir)
				// A folder Steam calls installed with no game program in it is not an install: the game was moved out of it, and
				// only Evrima's mods were left there.
				if fi, err := os.Stat(root); err == nil && fi.IsDir() && (m.StateFlags != "4" || gameProgram(root) != "") {
					s.Steam = &steamInstall{Root: root, Branch: m.Branch, Complete: m.StateFlags == "4", Legacy: isLegacyBuild(root), Build: m.BuildID}
					if flags, _ := strconv.Atoi(m.StateFlags); flags&stateInstalled != 0 && flags&stateUpdating == 0 && s.Steam.version() == "Evrima" {
						s.Steam.Complete = true
					}
				}
			}
		}
		// a download Steam has not finished looks like Legacy too: it counts only at the depot's whole size
		if st := stagingDir(l); s.Staging == "" && isLegacyBuild(st) && depotNote(st).IsZero() {
			if n, err := treeBytes(st); err == nil && n == legacyBytes {
				s.Staging = st
			}
		}
	}
	for _, r := range append(installsIn(libs), extra...) {
		key := strings.ToLower(filepath.Clean(r))
		if seen[key] || (s.Steam != nil && sameFolder(r, s.Steam.Root)) {
			continue
		}
		seen[key] = true
		// a copy still being filled (its marker) is not one yet: the setup resumes it instead of calling it ready
		if _, managed := readManifest(r); !managed && isLegacyBuild(r) && !fileExists(filepath.Join(r, copyMarker)) {
			s.Copies = append(s.Copies, r)
		}
	}
	return s
}

// steamLibraries lists Steam's install folder and its library folders (the registry entry and libraryfolders.vdf, read only).
func steamLibraries() []string {
	var libs []string
	if steam := steamPath(); steam != "" {
		libs = append(libs, steam)
		if b, err := os.ReadFile(filepath.Join(steam, "steamapps", "libraryfolders.vdf")); err == nil {
			libs = append(libs, parseLibraries(string(b))...)
		}
	}
	return libs
}

// version names what Steam's folder holds, judged by the files.
func (si *steamInstall) version() string {
	switch {
	case si.Legacy:
		return "Legacy"
	case antiCheat(si.Root) != "":
		return "Evrima"
	}
	return "an unknown version"
}

// realSurvey surveys Steam's libraries (and the extra folders given).
func realSurvey(extra ...string) Survey { return surveyLibs(steamLibraries(), extra...) }

// legacyPlaces lists every place that holds a Legacy game: Steam's own install when the files in it are Legacy, each
// separate copy, and a depot download not yet moved.
func (s Survey) legacyPlaces() []string {
	var out []string
	if s.Steam != nil && s.Steam.Legacy {
		out = append(out, s.Steam.Root)
	}
	out = append(out, s.Copies...)
	if s.Staging != "" {
		out = append(out, s.Staging)
	}
	return out
}

// tooManyCopies describes the "more than one Legacy copy" state in plain words ("" when there is at most one).
func (s Survey) tooManyCopies() string {
	p := s.legacyPlaces()
	if len(p) < 2 {
		return ""
	}
	msg := fmt.Sprintf("There are %d copies of the Legacy game on this PC (about 22 GB each):", len(p))
	for _, x := range p {
		msg += "\n  " + x
	}
	return msg
}

// report describes what the survey found, one plain line each (what `--survey` prints; it reads and writes nothing).
func (s Survey) report() []string {
	var out []string
	switch {
	case s.Steam == nil:
		out = append(out, "Steam's install of The Isle: none found")
	default:
		yes := func(b bool) string {
			if b {
				return "yes"
			}
			return "no"
		}
		out = append(out, fmt.Sprintf("Steam's install of The Isle: %s", s.Steam.Root),
			fmt.Sprintf("  Steam branch: %s, build %s, fully installed: %s, the files are: %s", s.Steam.Branch, s.Steam.Build, yes(s.Steam.Complete), s.Steam.version()))
	}
	if len(s.Copies) == 0 {
		out = append(out, "Separate Legacy copies: none")
	}
	for _, c := range s.Copies {
		_, hasID := os.Stat(filepath.Join(c, filepath.FromSlash(filepath.Dir(gameExeRel)), appIDFile))
		out = append(out, "Separate Legacy copy: "+c, fmt.Sprintf("  steam_appid.txt present: %v", hasID == nil))
	}
	if s.Staging != "" {
		out = append(out, "Steam's depot download folder holds a Legacy game: "+s.Staging)
	} else {
		out = append(out, "Steam's depot download folder: nothing")
	}
	out = append(out, fmt.Sprintf("Legacy copies counted: %d", len(s.legacyPlaces())))
	if m := s.tooManyCopies(); m != "" {
		out = append(out, m)
	}
	return out
}
