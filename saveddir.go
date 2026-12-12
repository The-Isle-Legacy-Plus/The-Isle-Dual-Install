package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Legacy's settings and saves apart from Evrima's. Both games keep them in %LOCALAPPDATA%\TheIsle\Saved and use the same config
// folder name, so each overwrites the other's settings. The game itself has a switch for this: started with
// -saveddirsuffix=Legacy it uses Saved_Legacy next to Saved and leaves Saved alone (proven on the 1.8.1 client).
// Every way this program starts Legacy (the Steam entry, the desktop shortcut) carries the flag.

const (
	savedSuffix = "Legacy"
	savedFlag   = "-saveddirsuffix=" + savedSuffix
	savedFolder = "Saved"
)

// savedBase is the game's own folder in the player's local app data (...\AppData\Local\TheIsle), or "" when Windows has none.
// Tests pass their own folder instead (setupDeps.savedBase).
func savedBase() string {
	if d := localAppData(); d != "" {
		return filepath.Join(d, "TheIsle")
	}
	return ""
}

// savedPaths are the shared Saved folder (Evrima's) and the folder Legacy gets of its own.
func savedPaths(base string) (shared, own string) {
	return filepath.Join(base, savedFolder), filepath.Join(base, savedFolder+"_"+savedSuffix)
}

// savedSkip are the folders of Saved that are not carried over: logs, crash reports and recordings belong to the game that wrote them.
var savedSkip = map[string]bool{"logs": true, "crashes": true, "demos": true}

// SavedResult says what CopySaved did.
type SavedResult struct {
	Copied   []string // the folders copied
	Bytes    int64
	Existing bool // Saved_Legacy was already there: nothing was copied and nothing was changed
	NoSource bool // there was nothing to copy from (a player who never started the game)
}

// CopySaved makes Legacy's own settings folder (Saved_Legacy) from a copy of the player's current Saved folder (settings, key
// bindings, saves, server favourites; not logs, crash reports or recordings), so Legacy starts with what the player had. It reads Saved
// and changes nothing in it, and never touches a Saved_Legacy that is already there: the copy is built under a temporary name and
// renamed into place only when every file checked out. A temporary folder left by a stopped run is deleted first, so nothing
// stale or since deleted from Saved comes along.
func CopySaved(ctx context.Context, base string) (SavedResult, error) {
	var res SavedResult
	if !filepath.IsAbs(base) || !strings.EqualFold(filepath.Base(base), "TheIsle") {
		return res, fmt.Errorf("%q is not the game's settings folder (...\\Local\\TheIsle)", base)
	}
	shared, own := savedPaths(base)
	if _, err := os.Stat(own); err == nil {
		res.Existing = true
		return res, nil
	}
	ents, err := os.ReadDir(shared)
	if err != nil && !os.IsNotExist(err) {
		return res, err
	}
	stage := own + ".copying"
	if err := removeStage(stage); err != nil {
		return res, err
	}
	for _, e := range ents {
		if !e.IsDir() || savedSkip[strings.ToLower(e.Name())] {
			continue
		}
		src, dst := filepath.Join(shared, e.Name()), filepath.Join(stage, e.Name())
		n, err := treeBytes(src)
		if err != nil {
			return res, err
		}
		if err := copyTree(ctx, src, dst, nil); err != nil {
			return res, err
		}
		if bad := verifyTree(src, dst); len(bad) > 0 {
			return res, fmt.Errorf("the copy of %s did not check out: %s", e.Name(), bad[0])
		}
		res.Copied, res.Bytes = append(res.Copied, e.Name()), res.Bytes+n
	}
	if len(res.Copied) == 0 {
		res.NoSource = true // the game makes Saved_Legacy itself on its first start
		return res, nil
	}
	return res, os.Rename(stage, own)
}

// ResetSaved is the Repair screen's "Fix settings". Legacy's own settings folder is set aside under a new
// name next to it (aside; nothing is deleted), then made again from the player's current Saved folder (copied), or, with fresh or
// when there is nothing to copy, left as an empty folder the game fills at its next start (empty, so that CopySaved leaves it alone
// later). When the new copy fails the old folder is put back. A folder the game has open cannot be renamed: the error says so and
// nothing has changed.
func ResetSaved(ctx context.Context, base string, fresh bool) (aside string, copied bool, err error) {
	if !filepath.IsAbs(base) || !strings.EqualFold(filepath.Base(base), "TheIsle") {
		return "", false, fmt.Errorf("%q is not the game's settings folder (...\\Local\\TheIsle)", base)
	}
	_, own := savedPaths(base)
	if _, e := os.Stat(own); e == nil {
		aside = own + ".old"
		for n := 2; ; n++ { // never over an earlier one
			if _, e := os.Stat(aside); os.IsNotExist(e) {
				break
			}
			aside = fmt.Sprintf("%s.old-%d", own, n)
		}
		if err := os.Rename(own, aside); err != nil {
			return "", false, fmt.Errorf("the folder is in use (is Legacy running?): %w", err)
		}
	}
	if !fresh {
		res, err := CopySaved(ctx, base)
		if err != nil {
			if aside != "" {
				os.Rename(aside, own)
			}
			return "", false, err
		}
		copied = !res.NoSource
	}
	if !copied {
		err = os.MkdirAll(own, 0o755)
	}
	return aside, copied, err
}
