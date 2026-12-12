package main

import (
	"errors"
	"path/filepath"
	"regexp"
)

// The setup can open a few pages in the player's own Steam when the player asks (the install page for The Isle, Steam's
// console, the game's page). They are an allow-list: any other page is refused, and nothing outside Steam is ever opened.
// Steam's own windows ask for the player's login and password; this program never sees them.
// One link is not a page: exit, Steam's own way to close, sent when the setup needs Steam closed. It must be steam://exit:
// steam://ExitSteam does not close Steam.
//
// (Steam's addnonsteamgame page was tried: Steam took the link and added nothing. The library entry is
// written into Steam's shortcuts file instead: steamshortcut.go.)
const steamScheme = "steam://"

var steamPages = regexp.MustCompile(`^(install/` + steamAppID + `|open/console|nav/games/details/` + steamAppID + `|exit)$`)

// steamURL returns the link for an allowed Steam page.
func steamURL(page string) (string, bool) {
	if !steamPages.MatchString(page) {
		return "", false
	}
	return steamScheme + page, true
}

// openSteamPage opens an allowed Steam page in the player's Steam (nothing is started by this program itself).
func openSteamPage(page string) error {
	u, ok := steamURL(page)
	if !ok {
		return errors.New("that Steam page is not one this program opens")
	}
	return openLink(u, "")
}

// depotCommand is the one command of Steam's console this program uses: the download of the last Legacy build.
const depotCommand = "download_depot " + steamAppID + " " + legacyDepot + " " + legacyManifest

// startDepot has the player's own Steam run depotCommand. Steam takes a console command on its command line, after a +: a running
// Steam gets it passed on, a closed one starts and runs it once the player is signed in. Nothing is typed into Steam's window.
func startDepot() error {
	exe := filepath.Join(steamPath(), "steam.exe")
	if !fileExists(exe) {
		return errors.New("Steam's program wasn't found")
	}
	return openLink(exe, "+"+depotCommand)
}
