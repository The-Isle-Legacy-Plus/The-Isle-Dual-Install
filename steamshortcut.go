package main

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Adding the Legacy copy to the player's Steam library as a Non-Steam game "The Isle Legacy": one entry in
// Steam's shortcuts file, userdata\<account number>\config\shortcuts.vdf, edited for that one entry only (the
// other Steam file the program writes is the game's install record: steambranch.go). Steam reads the file when it starts and may
// write its own list back as it exits, so with Steam running the setup writes the entry, waits for the player to close Steam, and
// writes it again. Before anything is written the file is copied next to itself as a backup; the new file is built beside it, read
// back and compared, and only then does it replace the old one. A file the program does not understand is never touched. (The parser and writer are the LegacyPlus updater's, tested there and here.)

const (
	shortcutsFile = "shortcuts.vdf"
	steamAppName  = "The Isle Legacy"
	maxShortcuts  = 4 << 20 // a shortcuts file bigger than this is not one we know
)

// The file is Steam's binary key-value format: a type byte, a zero-ended key, then the value; 0 = a map (ends with a byte 8),
// 1 = a zero-ended string, 2 = a 32-bit number (little endian), 8 = end of the map.
type vdfKV struct {
	key  string
	kind byte // 0 map, 1 string, 2 number
	str  string
	num  uint32
	kids []vdfKV
}

var errShortcutsFormat = errors.New("this shortcuts file is not in the format this program knows")

func parseVDF(b []byte) ([]vdfKV, error) {
	kids, rest, err := parseVDFMap(b, 0)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errShortcutsFormat
	}
	return kids, nil
}

func parseVDFMap(b []byte, depth int) ([]vdfKV, []byte, error) {
	if depth > 8 {
		return nil, nil, errShortcutsFormat
	}
	var out []vdfKV
	for {
		if len(b) == 0 {
			return nil, nil, errShortcutsFormat // a map that never ends
		}
		kind := b[0]
		b = b[1:]
		if kind == 8 {
			return out, b, nil
		}
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			return nil, nil, errShortcutsFormat
		}
		kv := vdfKV{key: string(b[:i]), kind: kind}
		b = b[i+1:]
		switch kind {
		case 0:
			kids, rest, err := parseVDFMap(b, depth+1)
			if err != nil {
				return nil, nil, err
			}
			kv.kids, b = kids, rest
		case 1:
			j := bytes.IndexByte(b, 0)
			if j < 0 {
				return nil, nil, errShortcutsFormat
			}
			kv.str, b = string(b[:j]), b[j+1:]
		case 2:
			if len(b) < 4 {
				return nil, nil, errShortcutsFormat
			}
			kv.num, b = uint32(b[0])|uint32(b[1])<<8|uint32(b[2])<<16|uint32(b[3])<<24, b[4:]
		default:
			return nil, nil, errShortcutsFormat // a type this program has not seen in this file: leave it alone
		}
		out = append(out, kv)
	}
}

func writeVDF(kids []vdfKV) []byte {
	var b bytes.Buffer
	var put func(kids []vdfKV)
	put = func(kids []vdfKV) {
		for _, kv := range kids {
			b.WriteByte(kv.kind)
			b.WriteString(kv.key)
			b.WriteByte(0)
			switch kv.kind {
			case 0:
				put(kv.kids)
			case 1:
				b.WriteString(kv.str)
				b.WriteByte(0)
			case 2:
				b.Write([]byte{byte(kv.num), byte(kv.num >> 8), byte(kv.num >> 16), byte(kv.num >> 24)})
			}
		}
		b.WriteByte(8)
	}
	put(kids)
	return b.Bytes()
}

func (kv vdfKV) is(key string) bool { return strings.EqualFold(kv.key, key) }

// shortcutList finds the "shortcuts" map of the file: its index and entries (-1 and none when the file has no such map).
func shortcutList(root []vdfKV) (idx int, list []vdfKV) {
	for i, kv := range root {
		if kv.kind == 0 && kv.is("shortcuts") {
			return i, kv.kids
		}
	}
	return -1, nil
}

func entryExe(e vdfKV) string {
	for _, f := range e.kids {
		if f.kind == 1 && f.is("exe") {
			return strings.Trim(f.str, `"`)
		}
	}
	return ""
}

// shortcutAppID is the number Steam gives a Non-Steam game: a checksum of the quoted program path and the name, high bit set.
func shortcutAppID(quotedExe, name string) uint32 {
	return crc32.ChecksumIEEE([]byte(quotedExe+name)) | 0x80000000
}

// startDir is the folder of an entry the way Steam itself writes it. Steam's "Browse local files" opens exactly this text, so with
// quotes around it (up to 0.1.3) nothing opened.
func startDir(exe string) string { return filepath.Dir(exe) + string(filepath.Separator) }

// newShortcutEntry is the entry: the copy's game program, its own folder to start in, and the flag that gives Legacy its own Saved
// folder. The icon is the game program, a path without quotes as Steam writes it: with none, Steam shows no icon in places.
func newShortcutEntry(index int, exe string) vdfKV {
	q := `"` + exe + `"`
	s := func(k, v string) vdfKV { return vdfKV{key: k, kind: 1, str: v} }
	n := func(k string, v uint32) vdfKV { return vdfKV{key: k, kind: 2, num: v} }
	return vdfKV{key: strconv.Itoa(index), kind: 0, kids: []vdfKV{
		n("appid", shortcutAppID(q, steamAppName)),
		s("AppName", steamAppName),
		s("Exe", q),
		s("StartDir", startDir(exe)),
		s("icon", exe),
		s("ShortcutPath", ""),
		s("LaunchOptions", savedFlag),
		n("IsHidden", 0),
		n("AllowDesktopConfig", 1),
		n("AllowOverlay", 1),
		n("OpenVR", 0),
		n("Devkit", 0),
		s("DevkitGameID", ""),
		n("DevkitOverrideAppID", 0),
		n("LastPlayTime", 0),
		s("FlatpakAppID", ""),
		{key: "tags", kind: 0},
	}}
}

var accountDir = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// checkConfigDir accepts only <Steam>\userdata\<account number>\config.
func checkConfigDir(cfgDir string) error {
	cfg := filepath.Clean(cfgDir)
	if !filepath.IsAbs(cfg) || filepath.Base(cfg) != "config" || !accountDir.MatchString(filepath.Base(filepath.Dir(cfg))) ||
		filepath.Base(filepath.Dir(filepath.Dir(cfg))) != "userdata" {
		return fmt.Errorf("%s is not a Steam account's config folder", cfgDir)
	}
	return nil
}

// checkShortcutsDir accepts only a Steam account's config folder, and exe only as the game program of a separate Legacy copy.
func checkShortcutsDir(cfgDir, exe string) error {
	if err := checkConfigDir(cfgDir); err != nil {
		return err
	}
	e := filepath.Clean(exe)
	if !filepath.IsAbs(e) || strings.Contains(e, `"`) || !strings.EqualFold(filepath.Base(e), filepath.Base(gameExeRel)) {
		return fmt.Errorf("%s is not the Legacy game program", exe)
	}
	if root := rootOfGameExe(e); !isLegacyBuild(root) {
		return fmt.Errorf("%s is not the game program of a Legacy copy", exe)
	} else if _, managed := readManifest(root); managed {
		return fmt.Errorf("%s is in Steam's own install; the library entry is only for a separate copy", exe)
	}
	return nil
}

// ShortcutResult says what AddSteamShortcut / PruneSteamShortcuts did.
type ShortcutResult struct {
	Added, Existing bool
	Fixed           bool // the entry was there without the launch option for Legacy's own settings folder: it was put back
	FolderFixed     bool // the entry's folder had quotes around it (startDir)
	Removed         int
	Backup          string // the copy of the old file ("" when there was no file)
}

// editShortcuts is the only writer of Steam's shortcuts file: read and parse it (refusing what it does not understand), let change
// build the new list, copy the old file aside, write the new bytes to a file beside it, read them back and compare, then replace.
func editShortcuts(cfgDir string, change func(list []vdfKV) (newList []vdfKV, changed bool)) (res ShortcutResult, err error) {
	if err = checkConfigDir(cfgDir); err != nil {
		return res, err
	}
	path := filepath.Join(cfgDir, shortcutsFile)
	old, rerr := os.ReadFile(path)
	root := []vdfKV{}
	switch {
	case os.IsNotExist(rerr) || (rerr == nil && len(old) == 0):
		old = nil
	case rerr != nil:
		return res, rerr
	case len(old) > maxShortcuts:
		return res, errShortcutsFormat
	default:
		if root, err = parseVDF(old); err != nil {
			return res, err
		}
	}
	idx, list := shortcutList(root)
	newList, changed := change(list)
	if !changed {
		return res, nil
	}
	nr := append([]vdfKV{}, root...)
	if idx < 0 {
		nr = append(nr, vdfKV{key: "shortcuts", kind: 0, kids: newList})
	} else {
		nr[idx] = vdfKV{key: nr[idx].key, kind: 0, kids: newList}
	}
	data := writeVDF(nr)
	if again, perr := parseVDF(data); perr != nil || !bytes.Equal(writeVDF(again), data) {
		return res, errors.New("the new shortcuts file did not check out, so nothing was changed")
	}
	if old != nil { // the old file, copied before anything else is written
		if res.Backup, err = backupFile(path, old); err != nil {
			return ShortcutResult{}, err
		}
	}
	if err = replaceFile(path, data); err != nil {
		return ShortcutResult{}, err
	}
	return res, nil
}

// backupFile copies old, the bytes of the file at path, to a new file beside it (never over an earlier backup), checks the copy and
// returns its name.
func backupFile(path string, old []byte) (string, error) {
	stamp := path + ".bak-dualinstall-" + time.Now().Format("20060102-150405")
	backup := stamp
	for n := 2; ; n++ {
		if _, err := os.Stat(backup); os.IsNotExist(err) {
			break
		}
		backup = stamp + "-" + strconv.Itoa(n)
	}
	if err := os.WriteFile(backup, old, 0o644); err != nil {
		return "", err
	}
	if b, err := os.ReadFile(backup); err != nil || !bytes.Equal(b, old) {
		return "", errors.New("the backup copy did not check out, so nothing was changed")
	}
	return backup, nil
}

// replaceFile writes data to a file beside path, reads it back and compares, and only then puts it in place of path.
func replaceFile(path string, data []byte) error {
	tmp := path + ".dualinstall-new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if b, err := os.ReadFile(tmp); err != nil || !bytes.Equal(b, data) {
		os.Remove(tmp)
		return errors.New("the new file did not read back the same, so nothing was changed")
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// AddSteamShortcut adds the Legacy copy's game program as a Non-Steam game (one entry, after the player's own). An entry for the same
// program that is already there keeps everything the player changed, with one exception: the launch option that gives Legacy its own
// settings folder is put back in front of the player's own options (after %command%) when it is gone (Fixed), because without it Legacy and Evrima
// share their settings again. An empty icon gets the game program too, and the folder loses the quotes of up to 0.1.3 (FolderFixed). With Steam running the caller adds it again once Steam has closed (addToSteamLibrary).
func AddSteamShortcut(cfgDir, exe string) (ShortcutResult, error) {
	if err := checkShortcutsDir(cfgDir, exe); err != nil {
		return ShortcutResult{}, err
	}
	var found, fixed, folder bool
	id := shortcutAppID(`"`+filepath.Clean(exe)+`"`, steamAppName)
	res, err := editShortcuts(cfgDir, func(list []vdfKV) ([]vdfKV, bool) {
		next := 0
		for i, e := range list {
			if strings.EqualFold(entryExe(e), filepath.Clean(exe)) {
				found, id = true, entryID(e)
				kids := append([]vdfKV{}, e.kids...)
				has, iconSet := false, false
				for j, f := range kids {
					switch {
					case f.kind == 1 && f.is("LaunchOptions"):
						has = true
						if !hasSavedFlag(f.str) {
							fixed = true
							kids[j].str = withSavedFlag(f.str)
						}
					case f.kind == 1 && f.is("icon") && f.str == "": // an entry from before the icon was set
						iconSet = true
						kids[j].str = filepath.Clean(exe)
					case f.kind == 1 && f.is("StartDir") && strings.HasPrefix(f.str, `"`) && sameFolder(strings.Trim(f.str, `"`), filepath.Dir(exe)):
						folder = true
						kids[j].str = startDir(filepath.Clean(exe))
					}
				}
				if !has { // no LaunchOptions field at all: Legacy would share Evrima's settings
					fixed = true
					kids = append(kids, vdfKV{key: "LaunchOptions", kind: 1, str: savedFlag})
				}
				if !fixed && !iconSet && !folder {
					return list, false
				}
				list = append([]vdfKV{}, list...)
				list[i].kids = kids
				return list, true
			}
			if n, err := strconv.Atoi(e.key); err == nil && n >= next {
				next = n + 1
			}
		}
		return append(append([]vdfKV{}, list...), newShortcutEntry(next, filepath.Clean(exe))), true
	})
	if err != nil {
		return ShortcutResult{}, err
	}
	addArt(cfgDir, id)
	res.Added, res.Existing, res.Fixed, res.FolderFixed = !found, found, fixed, folder
	return res, nil
}

// inSteamLibrary says whether the account's library has an entry for exe. A list that cannot be read counts as having it: nothing is
// offered then, and Repair says what is wrong.
func inSteamLibrary(cfgDir, exe string) bool {
	b, err := os.ReadFile(filepath.Join(cfgDir, shortcutsFile))
	if err != nil {
		return !os.IsNotExist(err)
	}
	root, err := parseVDF(b)
	if err != nil {
		return true
	}
	_, list := shortcutList(root)
	return slices.ContainsFunc(list, func(e vdfKV) bool { return strings.EqualFold(entryExe(e), filepath.Clean(exe)) })
}

// withSavedFlag puts the launch option in front of the player's own options. With %command% in them, what comes before it starts
// the game (a wrapper program, settings), so the option goes right after %command%, where the game's own options begin.
func withSavedFlag(opts string) string {
	if i := strings.Index(strings.ToLower(opts), "%command%"); i >= 0 {
		i += len("%command%")
		return opts[:i] + " " + savedFlag + opts[i:]
	}
	return strings.TrimSpace(savedFlag + " " + opts)
}

// hasSavedFlag: the launch option is there as a whole word (not -saveddirsuffix=LegacyX).
func hasSavedFlag(opts string) bool {
	for _, w := range strings.Fields(opts) {
		if strings.EqualFold(w, savedFlag) {
			return true
		}
	}
	return false
}

// PruneSteamShortcuts removes our entries ("The Isle Legacy" on the Legacy game program) whose program is gone: a copy deleted by
// hand, moved, reinstalled elsewhere, or just uninstalled. An entry whose program is still there is never touched, nor one on a
// drive that is not there now (an unplugged disk or a network share that is offline).
func PruneSteamShortcuts(cfgDir string) (ShortcutResult, error) {
	return dropShortcuts(cfgDir, func(e vdfKV) bool {
		exe := entryExe(e)
		if !strings.EqualFold(entryName(e), steamAppName) || !filepath.IsAbs(exe) ||
			!strings.EqualFold(filepath.Base(exe), filepath.Base(gameExeRel)) {
			return false
		}
		if _, err := os.Stat(filepath.VolumeName(exe) + string(filepath.Separator)); err != nil {
			return false
		}
		_, err := os.Stat(exe)
		return os.IsNotExist(err)
	})
}

func entryName(e vdfKV) string {
	for _, f := range e.kids {
		if f.kind == 1 && f.is("AppName") {
			return f.str
		}
	}
	return ""
}

// entryID is the number the entry's pictures are named after.
func entryID(e vdfKV) uint32 {
	for _, f := range e.kids {
		if f.kind == 2 && f.is("appid") {
			return f.num
		}
	}
	return 0
}

// dropShortcuts removes the entries drop picks and our pictures of them, and numbers the rest again.
func dropShortcuts(cfgDir string, drop func(vdfKV) bool) (ShortcutResult, error) {
	var removed []uint32
	res, err := editShortcuts(cfgDir, func(list []vdfKV) ([]vdfKV, bool) {
		var keep []vdfKV
		for _, e := range list {
			if drop(e) {
				removed = append(removed, entryID(e))
				continue
			}
			keep = append(keep, e)
		}
		if len(removed) == 0 {
			return list, false
		}
		for i := range keep {
			keep[i].key = strconv.Itoa(i)
		}
		return keep, true
	})
	if err == nil {
		for _, id := range removed {
			dropArt(cfgDir, id)
		}
	}
	res.Removed = len(removed)
	return res, err
}

// steamConfigDirs lists the config folders of the Steam accounts that have been used on this PC (userdata\<number>\config), the
// most recently used first. It only reads folder names and dates.
func steamConfigDirs(steam string) []string {
	if steam == "" {
		return nil
	}
	ents, err := os.ReadDir(filepath.Join(steam, "userdata"))
	if err != nil {
		return nil
	}
	type acct struct {
		dir string
		mod time.Time
	}
	var accts []acct
	for _, e := range ents {
		if !e.IsDir() || !accountDir.MatchString(e.Name()) {
			continue
		}
		cfg := filepath.Join(steam, "userdata", e.Name(), "config")
		st, err := os.Stat(cfg)
		if err != nil || !st.IsDir() {
			continue
		}
		mod := st.ModTime()
		if lc, err := os.Stat(filepath.Join(cfg, "localconfig.vdf")); err == nil {
			mod = lc.ModTime()
		}
		accts = append(accts, acct{cfg, mod})
	}
	sort.SliceStable(accts, func(i, j int) bool { return accts[i].mod.After(accts[j].mod) })
	out := make([]string, len(accts))
	for i, a := range accts {
		out[i] = a.dir
	}
	return out
}
