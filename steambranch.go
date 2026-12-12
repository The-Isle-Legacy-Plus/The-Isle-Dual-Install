package main

import (
	"errors"
	"os"
	"regexp"
)

// Setting Steam to Evrima without the player's clicks. The branch Steam has of a game is the "BetaKey" line
// in the UserConfig block of its install record, steamapps\appmanifest_376210.acf: the line Steam's own Properties > Betas pick
// writes. This is the ONE line of Steam's install records the program writes: only while Steam is closed (Steam reads the record when
// it starts, and then downloads that branch), only for this game, only to "evrima", with the old file kept next to it as a backup.
// It is not a documented route: when Steam does not take it, the player picks evrima under Betas, as the window then says.

const evrimaBranch = "evrima"

var (
	userConfigRe = regexp.MustCompile(`(?is)"UserConfig"\s*\{([^{}]*)\}`)
	betaLineRe   = regexp.MustCompile(`(?i)("BetaKey"\s+")[^"]*(")`)
)

// SetSteamToEvrima writes the evrima branch into Steam's install record of the game in the library folder steamapps, and returns the
// backup it left ("" when the record already said evrima: nothing is written then). The caller has seen Steam closed. A record this
// program does not understand is never touched; the changed text is parsed again, and written beside the old file and read back
// before it replaces it.
func SetSteamToEvrima(steamapps string) (backup string, err error) {
	path := manifestPath(steamapps)
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	old := string(b)
	m, ok := parseManifest(old)
	loc := userConfigRe.FindStringSubmatchIndex(old)
	if !ok || loc == nil {
		return "", errors.New("Steam's install record of The Isle is not in the form this program knows")
	}
	if m.Branch == evrimaBranch {
		return "", nil
	}
	body := old[loc[2]:loc[3]]
	if betaLineRe.MatchString(body) {
		body = betaLineRe.ReplaceAllString(body, "${1}"+evrimaBranch+"${2}")
	} else {
		body = "\n\t\t\"BetaKey\"\t\t\"" + evrimaBranch + "\"" + body
	}
	text := old[:loc[2]] + body + old[loc[3]:]
	if got, ok := parseManifest(text); !ok || got.Branch != evrimaBranch || got.InstallDir != m.InstallDir || got.BuildID != m.BuildID || got.StateFlags != m.StateFlags {
		return "", errors.New("the changed install record did not read back right; nothing was written")
	}
	if backup, err = backupFile(path, b); err != nil {
		return "", err
	}
	if err = replaceFile(path, []byte(text)); err != nil {
		return "", err
	}
	return backup, nil
}
