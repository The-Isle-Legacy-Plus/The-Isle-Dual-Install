package main

import (
	"errors"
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
	return openLink(u)
}
