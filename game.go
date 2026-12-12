package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Finding the game folders, and telling Legacy from Evrima (read only).
//
// The Isle is one Steam app (376210) with one install folder. Its Steam branches (the default "public" branch is Legacy, the
// "evrima" beta is Evrima) swap the files inside that folder. So this program never trusts a branch name: it reads the files.

// steamAppID is The Isle's Steam app; Legacy and Evrima are branches of this one app.
const steamAppID = "376210"

// checkGameRoot says why root is not a game folder at all (nil when TheIsle/Content/Paks is there).
func checkGameRoot(root string) error {
	fi, err := os.Stat(filepath.Join(root, filepath.FromSlash("TheIsle/Content/Paks")))
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("%s has no TheIsle/Content/Paks folder: not a game folder", root)
	}
	return nil
}

// antiCheat returns the name of an anti-cheat folder in the game folder ("" when there is none). Legacy has none; Evrima does.
func antiCheat(root string) string {
	ents, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "easyanticheat") {
			return e.Name()
		}
	}
	return ""
}

// inside reports whether path is at or below dir.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// ---- Steam's install record (read only) ----

var (
	manifestFieldRe = func(name string) *regexp.Regexp { return regexp.MustCompile(`(?i)"` + name + `"\s+"([^"]*)"`) }
	appIDRe         = manifestFieldRe("appid")
	installDirRe    = manifestFieldRe("installdir")
	stateFlagsRe    = manifestFieldRe("StateFlags")
	buildIDRe       = manifestFieldRe("buildid")
	betaKeyRe       = regexp.MustCompile(`(?is)"UserConfig"\s*\{[^}]*?"BetaKey"\s+"([^"]*)"`)
	vdfPathRe       = regexp.MustCompile(`"path"\s+"([^"]+)"`)
)

// manifest is what Steam records about an installed game in steamapps/appmanifest_<appid>.acf.
type manifest struct {
	InstallDir string
	Branch     string // the selected Steam branch; "public" is the default branch
	StateFlags string // Steam's install state; "4" is fully installed
	BuildID    string
}

func manifestPath(steamapps string) string {
	return filepath.Join(steamapps, "appmanifest_"+steamAppID+".acf")
}

// parseManifest reads the fields it needs from the text of an appmanifest file.
func parseManifest(text string) (manifest, bool) {
	a, d := appIDRe.FindStringSubmatch(text), installDirRe.FindStringSubmatch(text)
	if a == nil || a[1] != steamAppID || d == nil {
		return manifest{}, false
	}
	m := manifest{InstallDir: d[1], Branch: "public"}
	if f := stateFlagsRe.FindStringSubmatch(text); f != nil {
		m.StateFlags = f[1]
	}
	if f := buildIDRe.FindStringSubmatch(text); f != nil {
		m.BuildID = f[1]
	}
	if b := betaKeyRe.FindStringSubmatch(text); b != nil && b[1] != "" {
		m.Branch = strings.ToLower(b[1])
	}
	return m, true
}

// readManifest finds Steam's install record for the game folder root (root is steamapps/common/<installdir>). ok is
// false when the folder is not a Steam install (a copy): then nothing is known about a branch.
func readManifest(root string) (manifest, bool) {
	common := filepath.Dir(root)
	if !strings.EqualFold(filepath.Base(common), "common") {
		return manifest{}, false
	}
	b, err := os.ReadFile(manifestPath(filepath.Dir(common)))
	if err != nil {
		return manifest{}, false
	}
	m, ok := parseManifest(string(b))
	if !ok || !strings.EqualFold(m.InstallDir, filepath.Base(root)) {
		return manifest{}, false
	}
	return m, true
}

// isSeparateCopy says whether root is a Legacy game in a folder of its own: the Legacy build, and no Steam install record for it.
func isSeparateCopy(root string) bool {
	_, managed := readManifest(root)
	return !managed && isLegacyBuild(root)
}

// ---- finding the install ----

// parseLibraries reads the library folders out of Steam's libraryfolders.vdf (read only).
func parseLibraries(vdf string) []string {
	var out []string
	for _, m := range vdfPathRe.FindAllStringSubmatch(vdf, -1) {
		out = append(out, filepath.Clean(strings.ReplaceAll(m[1], `\\`, `\`)))
	}
	return out
}

// installsIn lists the game folders of The Isle in the given Steam library folders: the install folder named in Steam's
// own record (normally "The Isle"), plus "The Isle Legacy", the name of the copy this program makes.
func installsIn(libs []string) []string {
	seen := map[string]bool{}
	var roots []string
	for _, l := range libs {
		steamapps := filepath.Join(l, "steamapps")
		names := []string{}
		if b, err := os.ReadFile(manifestPath(steamapps)); err == nil {
			if m, ok := parseManifest(string(b)); ok {
				names = append(names, m.InstallDir)
			}
		}
		names = append(names, "The Isle", copyName)
		for _, n := range names {
			r := filepath.Join(steamapps, "common", n)
			key := strings.ToLower(r)
			if seen[key] {
				continue
			}
			seen[key] = true
			if checkGameRoot(r) == nil {
				roots = append(roots, r)
			}
		}
	}
	return roots
}
