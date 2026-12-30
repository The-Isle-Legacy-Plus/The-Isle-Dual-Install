package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Everything that writes game files: the Legacy copy in a folder of its own, steam_appid.txt next to its program, and the desktop
// shortcut. Steam's own Legacy folder is changed in one way only, which the player starts on the main install screen: it is moved,
// whole, into the Legacy folder of its own (MoveFromSteam), and its mods are deleted when the player unticked "Move Legacy Mods Over
// Too!" (RemoveMods). Evrima's mods in that folder are neither: they go back into Steam's folder. Steam's other files are written
// elsewhere: its list of Non-Steam games (shortcuts.vdf) in steamshortcut.go, the branch line of its install record (the
// appmanifest) in steambranch.go; the Saved folders in saveddir.go.

// copyName is the folder the Legacy copy gets, next to Steam's own install.
const copyName = "The Isle Legacy"

// appIDFile is the file the game reads to learn its Steam app when Steam did not start it (without it: a Steam subnet error).
const appIDFile = "steam_appid.txt"

// modsRel is the game's mods folder (Legacy loads the paks in it).
const modsRel = "TheIsle/Content/Paks/~mods"

var (
	errNotLegacy  = errors.New("that folder is not the Legacy build of the game")
	errIncomplete = errors.New("the download is not complete")
	errNoRoom     = errors.New("not enough free space")
)

// InstallPlan is one Legacy copy.
type InstallPlan struct {
	Source      string // Steam's Legacy install folder, or the depot download folder; "" = Dest already holds a Legacy game
	Dest        string // the new Legacy folder
	FromStaging bool   // Source is Steam's depot download folder: it is moved, not copied, so there is never a second copy
	Bytes       int64  // the size of the Legacy depot (0 = unknown); a download of another size is refused

	FreeBytes func(dir string) (int64, error) // free space of the drive of dir; nil skips the check
	Progress  CopyProgress
	Say       func(string)
}

// InstallResult says what happened.
type InstallResult struct {
	Dest     string
	Moved    bool   // the download folder was moved into place (nothing is left of it)
	Arrived  bool   // the whole game is in Dest, moved or copied (what failed after that is setup around it)
	Leftover string // a folder the player may delete: the download folder after a copy
	OldCopy  string // ReplaceCopy only: the old copy, set aside and not put back
}

func (p InstallPlan) say(s string) {
	if p.Say != nil {
		p.Say(s)
	}
}

// InstallCopy puts a Legacy game into p.Dest and sets it up. It stops at the first problem and says why; a stopped copy is
// resumed by running it again with the same destination.
func InstallCopy(ctx context.Context, p InstallPlan) (InstallResult, error) {
	res := InstallResult{Dest: p.Dest}
	if p.Source == "" {
		// A Legacy copy that is already in a folder of its own: only the setup around it. Steam's own folder is never one.
		if _, managed := readManifest(p.Dest); managed {
			return res, fmt.Errorf("%s is Steam's own install folder: a Legacy copy goes in a folder of its own", p.Dest)
		}
		if !isLegacyBuild(p.Dest) {
			return res, fmt.Errorf("%w: %s", errNotLegacy, p.Dest)
		}
		return res, p.finish()
	}
	if err := checkDestination(p.Source, p.Dest); err != nil {
		return res, err
	}
	if !isLegacyBuild(p.Source) {
		return res, fmt.Errorf("%w: %s", errNotLegacy, p.Source)
	}
	total, err := treeBytes(p.Source)
	if err != nil {
		return res, err
	}
	if p.FromStaging && p.Bytes > 0 && total != p.Bytes {
		return res, fmt.Errorf("%w: it holds %s, the Legacy game is %s", errIncomplete, humanSize(total), humanSize(p.Bytes))
	}

	moved := false
	if p.FromStaging {
		p.say("Moving the downloaded game into " + p.Dest + " (same drive: instant, no second copy) ...")
		if err := moveTree(p.Source, p.Dest); err == nil {
			moved = true
		} else {
			p.say("Could not move it (" + err.Error() + "). Copying it instead.")
		}
	}
	if !moved {
		if err := p.copy(ctx, total); err != nil {
			return res, err
		}
		if p.FromStaging {
			res.Leftover = p.Source
		}
	}
	res.Moved, res.Arrived = moved, true

	if !isLegacyBuild(p.Dest) {
		return res, fmt.Errorf("%w: %s", errNotLegacy, p.Dest)
	}
	return res, p.finish()
}

// finish is the setup around a Legacy copy that is in place: steam_appid.txt.
func (p InstallPlan) finish() error {
	if err := writeAppID(p.Dest); err != nil {
		return err
	}
	p.say("Wrote " + appIDFile + " next to the game program.")
	return nil
}

// fat32Max is the biggest file a FAT or FAT32 drive can hold (4 GB less a byte).
const fat32Max = 1<<32 - 1

// tooBigFor says whether a file of size bytes cannot go on a drive with the file system kind.
func tooBigFor(kind string, size int64) bool {
	return size > fat32Max && (strings.EqualFold(kind, "FAT") || strings.EqualFold(kind, "FAT32"))
}

// volumeFileSystem is fileSystem; tests swap it.
var volumeFileSystem = fileSystem

// legacyBiggestFile is the size of Legacy's biggest file (its main pak, about 21.3 GB), for a source not on the disk yet.
const legacyBiggestFile = 21 << 30

// fileSystemFits says why dest's drive cannot hold a file of biggest bytes (nil when it can, or when Windows will not say).
func fileSystemFits(dest string, biggest int64) error {
	if kind, err := volumeFileSystem(existingDir(dest)); err == nil && tooBigFor(kind, biggest) {
		return fmt.Errorf("%s is on a %s drive, which can't hold files over 4 GB, and Legacy has one of %s. Pick a different drive (one formatted as NTFS)", dest, kind, humanSize(biggest))
	}
	return nil
}

// fitsDrive is fileSystemFits for a copy of src: its biggest file, or Legacy's when src is not there yet.
func fitsDrive(src, dest string) error {
	files, _, _, err := listTree(src)
	biggest := int64(0)
	for _, f := range files {
		biggest = max(biggest, f.Size)
	}
	if err != nil || biggest == 0 {
		biggest = legacyBiggestFile
	}
	return fileSystemFits(dest, biggest)
}

// copy is the real copy into p.Dest, with the file-system and free-space checks, the marker and the size check.
func (p InstallPlan) copy(ctx context.Context, total int64) error {
	left, biggest, err := copyNeeds(p.Source, p.Dest)
	if err != nil {
		return err
	}
	if err := fileSystemFits(p.Dest, biggest); err != nil {
		return err
	}
	if p.FreeBytes != nil { // a resumed copy needs room only for what is left
		if free, err := p.FreeBytes(existingDir(p.Dest)); err == nil && free < left+(1<<30) {
			return fmt.Errorf("%w: the copy needs %s, the drive has %s", errNoRoom, humanSize(left+(1<<30)), humanSize(free))
		}
	}
	if err := os.MkdirAll(p.Dest, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(p.Dest, copyMarker), []byte("this folder is being filled by The Isle Dual Install\n"), 0o644); err != nil {
		return err
	}
	p.say(fmt.Sprintf("Copying the Legacy game (%s) into %s ...", humanSize(total), p.Dest))
	if err := copyTree(ctx, p.Source, p.Dest, p.Progress); err != nil {
		return err
	}
	if bad := verifyTree(p.Source, p.Dest); len(bad) > 0 {
		return fmt.Errorf("the copy does not match the original: %s", strings.Join(bad, "; "))
	}
	p.say("Every file was checked against the original (size).")
	if p.Progress != nil {
		p.Progress(total, total, checkingLine) // the bar's last look for a Cancel
	}
	if err := ctx.Err(); err != nil { // a Cancel at the very end keeps the marker: the next run picks up
		return err
	}
	return os.Remove(filepath.Join(p.Dest, copyMarker))
}

// checkingLine is the bar's line once every file is written and checked.
const checkingLine = "Checking the copy..."

// existingDir is the nearest folder at or above p that exists: what Windows can be asked about for a folder not made yet.
func existingDir(p string) string {
	for {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}

// writeAppID writes steam_appid.txt next to the game program of a game folder.
func writeAppID(root string) error {
	dir := filepath.Dir(gameExe(root))
	if b, err := os.ReadFile(filepath.Join(dir, appIDFile)); err == nil && strings.TrimSpace(string(b)) == steamAppID {
		return nil // already right, and it may be read-only
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, appIDFile), []byte(steamAppID), 0o644)
}

// gameExe is the game program of a game folder: what the Steam entry and the shortcut start.
func gameExe(root string) string { return filepath.Join(root, filepath.FromSlash(gameExeRel)) }

// rootOfGameExe is the game folder of a game program (the inverse of gameExe).
func rootOfGameExe(exe string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Clean(exe)))))
}

// gameProgram is the program that carries the game's icon ("" when there is none).
func gameProgram(root string) string {
	for _, p := range []string{filepath.Join(root, "TheIsle.exe"), gameExe(root)} {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

// ---- the main game file ----

// mainPak holds nearly the whole game, and Legacy opens it only with its own mainSig beside it. When it cannot, it stops with "Failed to
// open descriptor file ../../../TheIsle/TheIsle.uproject". Mods bring a copy of that .sig under their own name.
const (
	paksRel = "TheIsle/Content/Paks"
	mainPak = "TheIsle-WindowsClient.pak"
	mainSig = "TheIsle-WindowsClient.sig"
)

// The size and the SHA-256 Steam's Legacy has them with (vars only so the tests can use a small made-up game).
var (
	mainPakBytes int64 = 21329463797
	mainSigSHA         = "78d4cc965897cc37bde5b8e32b5606f0c452096fb559840b4f6d89a5a5191feb"
)

// checkMainPak looks at Legacy's main game file and puts its .sig back from a mod's copy when that is what is wrong. It returns the line
// for the screen ("" when nothing is wrong), and whether only Reinstall Legacy helps. The .pak is judged by its size and its footer, which is written last.
// Damage inside a .pak of the right size is scanMainPak's to find, which reads all of it. A whole .pak of another size with a .sig that isn't
// ours either is a Legacy newer than this program, not a damaged one. Mods only Evrima can load are named too.
func checkMainPak(root string) (line string, reinstall bool) {
	paks := filepath.Join(root, filepath.FromSlash(paksRel))
	pak, sig := filepath.Join(paks, mainPak), filepath.Join(paks, mainSig)
	f, err := os.Open(pak)
	if errors.Is(err, fs.ErrNotExist) {
		return mainPak + " is missing, so Legacy can't start. If you moved or renamed it, put it back in " + paks + ". If not, use Reinstall Legacy.", true
	}
	if err != nil {
		return mainPak + " couldn't be opened, so Legacy can't start (" + err.Error() + "). Another program may be using it.", false
	}
	f.Close()
	version := pakVersion(pak)
	fi, err := os.Stat(pak)
	if err == nil && fi.Size() != mainPakBytes && version > 0 && version <= legacyPakVersion && fileExists(sig) && readMainSig(sig) == nil {
		return evrimaModsLine(root), false
	}
	if err != nil || fi.Size() != mainPakBytes || version == 0 {
		return mainPak + " is damaged or incomplete, so Legacy can't start. Reinstall Legacy replaces it.", true
	}
	if readMainSig(sig) != nil {
		return evrimaModsLine(root), false
	}
	files, _, _, _ := listTree(paks)
	for _, c := range files {
		if !strings.EqualFold(filepath.Ext(c.Rel), ".sig") {
			continue
		}
		if b := readMainSig(filepath.Join(paks, c.Rel)); b != nil {
			if err := os.WriteFile(sig, b, 0o644); err != nil {
				return mainSig + " is missing or damaged and couldn't be put back (" + err.Error() + ").", false
			}
			return mainSig + " was missing or damaged, and Legacy can't start without it. It's fixed now.", false
		}
	}
	return mainSig + " is missing or damaged, so Legacy can't start. Reinstall Legacy replaces it.", true
}

// evrimaModsLine names the files in Legacy's Paks folder (its mods folder too) that only Evrima can load ("" when there are none).
func evrimaModsLine(root string) string {
	_, evrima, _ := splitMods(root, paksRel)
	if len(evrima) == 0 {
		return ""
	}
	var names []string
	for _, f := range evrima {
		names = append(names, f.Rel)
	}
	return "Legacy may not start, because it has Evrima mods in it: " + someOf(names) + ". Take them out of " + filepath.Join(root, filepath.FromSlash(paksRel)) + "."
}

// someOf lists the first three names, and how many more there are.
func someOf(names []string) string {
	if n := len(names) - 3; n > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), n)
	}
	return strings.Join(names, ", ")
}

var errPakDamaged = errors.New(mainPak + " is damaged. Reinstall Legacy replaces it.")

// scanMainPak reads the whole main game file against the checksums at the end of its .sig (a CRC-32 for each 64 KB). A copy that went
// wrong keeps the size and often the footer, all checkMainPak looks at. errPakDamaged = a piece is wrong or can't be read; any other
// error = not checked (stopped by the player, or a file that checkMainPak has already named).
func scanMainPak(ctx context.Context, root string, prog CopyProgress) error {
	const piece = 64 << 10
	paks := filepath.Join(root, filepath.FromSlash(paksRel))
	sums := readMainSig(filepath.Join(paks, mainSig))
	table := int((mainPakBytes + piece - 1) / piece * 4)
	if len(sums) < table {
		return errors.New("no checksums")
	}
	sums = sums[len(sums)-table:]
	f, err := os.Open(filepath.Join(paks, mainPak))
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 16*piece)
	for done := int64(0); done < mainPakBytes; {
		b := buf[:min(int64(len(buf)), mainPakBytes-done)]
		if _, err := io.ReadFull(f, b); err != nil {
			return errPakDamaged
		}
		done += int64(len(b))
		for ; len(b) > 0; b, sums = b[min(piece, len(b)):], sums[4:] {
			if crc32.ChecksumIEEE(b[:min(piece, len(b))]) != binary.LittleEndian.Uint32(sums) {
				return errPakDamaged
			}
		}
		prog(done, mainPakBytes, checkingPak)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

const checkingPak = "Checking Legacy's main game file. This can take a few minutes."

// readMainSig returns the bytes of a .sig file when they are the game's own (nil when they are not, or it can't be read).
func readMainSig(path string) []byte {
	b, _ := os.ReadFile(path)
	if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != mainSigSHA {
		return nil
	}
	return b
}

// ---- the player's mods ----

// legacyPakVersion is the newest pak file version Legacy (Unreal 4.25) loads; Evrima's paks are newer (11).
const legacyPakVersion = 9

// pakVersion reads the version in a pak file's footer (0 when the file is not a pak this program can read).
func pakVersion(path string) uint32 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0
	}
	var b [8]byte
	for _, back := range []int64{44, 172, 204, 205} { // where the footer's magic number sits, counted from the end, in each pak layout
		if _, err := f.ReadAt(b[:], fi.Size()-back); err == nil && binary.LittleEndian.Uint32(b[:4]) == 0x5A6F12E1 {
			return binary.LittleEndian.Uint32(b[4:])
		}
	}
	return 0
}

// splitMods sorts the files in a game folder's mods folder (rel; or all of Paks) into those Legacy can load and those only Evrima can: IoStore containers
// (.utoc/.ucas), paks newer than Legacy reads, and whatever shares a name with one of them (its .sig). A player who had Steam on
// Evrima before has such files in the folder Steam now calls Legacy. No mods folder is no mods; a folder that cannot be read is an
// error.
func splitMods(root, rel string) (legacy, evrima []treeFile, err error) {
	dir := filepath.Join(root, filepath.FromSlash(rel))
	files, _, _, err := listTree(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	stem := func(rel string) string { return strings.ToLower(strings.TrimSuffix(rel, filepath.Ext(rel))) }
	onlyEvrima := map[string]bool{}
	for _, f := range files {
		switch ext := strings.ToLower(filepath.Ext(f.Rel)); {
		case ext == ".utoc", ext == ".ucas", ext == ".pak" && pakVersion(filepath.Join(dir, f.Rel)) > legacyPakVersion:
			onlyEvrima[stem(f.Rel)] = true
		}
	}
	for _, f := range files {
		if onlyEvrima[stem(f.Rel)] {
			evrima = append(evrima, f)
		} else {
			legacy = append(legacy, f)
		}
	}
	return legacy, evrima, nil
}

// ModFiles lists the Legacy mods in a game folder's mods folder (slash paths relative to it) and their size; none when there is no
// folder or it cannot be read.
func ModFiles(root string) (names []string, bytes int64) {
	legacy, _, _ := splitMods(root, modsRel)
	for _, f := range legacy {
		names = append(names, filepath.ToSlash(f.Rel))
		bytes += f.Size
	}
	return names, bytes
}

// evrimaMods lists the files in a game folder's mods folder that only Evrima can load (slash paths relative to it).
func evrimaMods(root string) (names []string, err error) {
	_, evrima, err := splitMods(root, modsRel)
	for _, f := range evrima {
		names = append(names, filepath.ToSlash(f.Rel))
	}
	return names, err
}

// MoveFromSteam moves Steam's own Legacy install folder, Legacy mods and all, to dest: a new folder on the same drive, next to it in
// the same library unless the player picked another place. It is one rename, so it is
// instant, copies nothing, and leaves no second Legacy behind. It works only on the folder Steam's install record names when the
// files in it are the Legacy build (never Evrima), and it fails, changing nothing, when dest is on another drive, already holds
// something, or Windows refuses (the game, or anything else, has a file in it open). Evrima's mods then go
// back into Steam's folder, where Evrima looks for them; one that cannot be put back is still in dest's
// mods folder (checkMainPak names it).
func MoveFromSteam(steamRoot, dest string) error {
	steamRoot, dest = filepath.Clean(steamRoot), filepath.Clean(dest)
	if _, managed := readManifest(steamRoot); !managed || !isLegacyBuild(steamRoot) {
		return fmt.Errorf("%s is not Steam's Legacy install", steamRoot)
	}
	if err := checkDestination(steamRoot, dest); err != nil {
		return err
	}
	evrima, err := evrimaMods(steamRoot)
	if err != nil { // without the list, Evrima's mods would go along and stay in dest
		return fmt.Errorf("the mods folder couldn't be read: %w", err)
	}
	if err := moveTree(steamRoot, dest); err != nil {
		return err
	}
	for _, rel := range evrima {
		back := filepath.Join(steamRoot, filepath.FromSlash(modsRel+"/"+rel))
		if os.MkdirAll(filepath.Dir(back), 0o755) == nil {
			os.Rename(filepath.Join(dest, filepath.FromSlash(modsRel+"/"+rel)), back)
		}
	}
	return nil
}

// RemoveMods deletes the mods folder of a separate Legacy copy (the player unticked "Move Legacy Mods Over Too!"). Steam's own folder,
// anything that is not the Legacy build, a mods folder that still holds Evrima mods, and one that cannot be read are refused.
func RemoveMods(root string) error {
	if !isSeparateCopy(root) {
		return fmt.Errorf("%s is not a separate Legacy copy", root)
	}
	evrima, err := evrimaMods(root)
	if err != nil {
		return fmt.Errorf("the mods folder couldn't be read: %w", err)
	}
	if n := len(evrima); n > 0 {
		return fmt.Errorf("%d Evrima mod files are still in it", n)
	}
	return os.RemoveAll(filepath.Join(root, filepath.FromSlash(modsRel)))
}

// ---- removing a copy ----

// RemoveCopy deletes one Legacy copy the survey found (a separate copy, or a depot download folder). With ReplaceCopy and MoveCopy it
// is the only place this program deletes a game folder, and it refuses everything that is not clearly a separate copy: Steam's own install (or
// anything inside it), a folder Steam has a record for, a folder that is not the Legacy build, and the folder this program runs
// from. The caller asks first.
func RemoveCopy(s Survey, root, self string) error {
	if err := checkRemovable(s, root, self); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Clean(root))
}

// removeStage deletes a temporary folder this program builds under its own name (Saved_Legacy.copying) and was left by a stopped
// run; nothing when there is none.
func removeStage(dir string) error { return os.RemoveAll(dir) }

// checkRemovable says why root may not be deleted (nil when it may). It deletes nothing.
func checkRemovable(s Survey, root, self string) error {
	root = filepath.Clean(root)
	found := s.Staging != "" && sameFolder(root, s.Staging)
	for _, c := range s.Copies {
		found = found || sameFolder(root, c)
	}
	switch {
	case !found:
		return fmt.Errorf("%s is not one of the Legacy copies this program found", root)
	case s.Steam != nil && (sameFolder(root, s.Steam.Root) || inside(s.Steam.Root, root)):
		return fmt.Errorf("%s is Steam's own install; this program never deletes it", root)
	case !isLegacyBuild(root):
		return fmt.Errorf("%s is not the Legacy build; nothing was deleted", root)
	case self != "" && inside(root, self):
		return fmt.Errorf("this program is running from inside %s; start it from another folder to delete that one", root)
	case filepath.Dir(root) == root:
		return fmt.Errorf("%s is a whole drive; this program never deletes it", root)
	}
	// The folder this program makes, by its name, is Legacy's own; the Uninstall question names what else is in it.
	if names := otherThings(root); len(names) > 0 && !strings.EqualFold(filepath.Base(root), copyName) {
		return fmt.Errorf("%s has other things in it too (%s), so this program doesn't touch it. Move them somewhere else first", root, someOf(names))
	}
	if _, managed := readManifest(root); managed {
		return fmt.Errorf("Steam has an install record for %s; nothing was deleted", root)
	}
	return nil
}

// otherThings names the files and folders beside the game's own in root. A folder the player picked may hold more than Legacy (a games
// or a downloads folder the game was unpacked into), and that must not go with it.
func otherThings(root string) (names []string) {
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		switch strings.ToLower(e.Name()) {
		case "engine", "theisle", "theisle.exe", "manifest_debugfiles_win64.txt", "manifest_nonufsfiles_win64.txt", appIDFile:
		case "runasadmin.vdf", "installscript.vdf": // Steam's own, left there when it installs the game
		default:
			names = append(names, e.Name())
		}
	}
	return names
}

// checkAside says why the old copy in root can't be set aside for a Reinstall: there is something under that name already.
func checkAside(root string) error {
	if _, err := os.Lstat(root + ".old"); err == nil {
		return fmt.Errorf("%s is in the way. It's probably your old Legacy from a Reinstall that was stopped. Take any mods you still need out of it, then delete it and try again", root+".old")
	}
	return nil
}

// keepOwn moves everything in the old copy that the fresh one doesn't have into the fresh one, so nothing the player put there is lost
// (mods, ReShade, folders of their own). A file both have is the game's: the fresh one stays.
func keepOwn(old, fresh string) error {
	ents, err := os.ReadDir(old)
	if err != nil {
		return err
	}
	for _, e := range ents {
		from, to := filepath.Join(old, e.Name()), filepath.Join(fresh, e.Name())
		switch fi, err := os.Lstat(to); {
		case err != nil: // the fresh game doesn't have it
		case fi.IsDir() && e.IsDir():
			if err := keepOwn(from, to); err != nil {
				return err
			}
			continue
		case !fi.IsDir() && !e.IsDir():
			continue
		case !fi.IsDir() || os.Remove(to) != nil: // a folder and a file under one name; an empty folder makes way
			return fmt.Errorf("%s is in the way", to)
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceCopy swaps the fresh Legacy download the survey found (Steam's depot download folder) in for the separate Legacy copy in
// root, keeping everything the player put into the copy (keepOwn): the Repair screen's "Reinstall Legacy". It works on the same folders
// RemoveCopy would delete and no others. The old copy is set aside under another name first and deleted only once the fresh one is in
// place, set up, with the player's files in it; when the fresh one does not arrive, the old copy is put back.
func ReplaceCopy(ctx context.Context, s Survey, root, self string, p InstallPlan) (InstallResult, error) {
	root = filepath.Clean(root)
	if s.Staging == "" || sameFolder(root, s.Staging) {
		return InstallResult{}, errIncomplete
	}
	if err := checkRemovable(s, root, self); err != nil {
		return InstallResult{}, err
	}
	total, err := treeBytes(s.Staging) // before the old copy is touched
	if err != nil {
		return InstallResult{}, err
	}
	if p.Bytes > 0 && total != p.Bytes {
		return InstallResult{}, fmt.Errorf("%w: it holds %s, the Legacy game is %s", errIncomplete, humanSize(total), humanSize(p.Bytes))
	}
	aside := root + ".old"
	if err := checkAside(root); err != nil {
		return InstallResult{}, err
	}
	if err := os.Rename(root, aside); err != nil {
		return InstallResult{}, fmt.Errorf("the Legacy folder is in use (is the game running?): %w", err)
	}
	p.Source, p.Dest, p.FromStaging = s.Staging, root, true
	res, err := InstallCopy(ctx, p)
	if err != nil && !res.Arrived { // the fresh game did not arrive: what was started goes, the old game comes back
		os.RemoveAll(root)
		if e := os.Rename(aside, root); e != nil {
			res.OldCopy = aside
			return res, fmt.Errorf("%w; your old Legacy is in %s", err, aside)
		}
		return res, err
	}
	if e := keepOwn(aside, root); e != nil {
		return res, fmt.Errorf("the fresh Legacy is in place, but not all of your mods could be moved (%v). The rest are still in %s", e, aside)
	}
	if e := os.RemoveAll(aside); e != nil {
		return res, fmt.Errorf("the fresh Legacy is in place with your mods, but the old files couldn't be deleted (%v). Delete %s yourself", e, aside)
	}
	if err != nil { // the fresh game and the mods are in; what failed after the copy (steam_appid.txt), Repair writes again
		return res, fmt.Errorf("the fresh Legacy is in place with your mods, but %v. Run this again and click Repair The Isle Legacy", err)
	}
	return res, nil
}

// MoveCopy takes the separate Legacy copy in from to the folder to on another drive, where a rename cannot go: a checked copy of
// the game and of its mods, and only then is the old folder deleted. It moves the same folders RemoveCopy would delete and no
// others. arrived = the game is in to; when it is not, the game is still whole in from, and a folder this program made for the
// copy is taken away again.
func MoveCopy(ctx context.Context, s Survey, from, to, self string, p InstallPlan) (arrived bool, err error) {
	if err := checkRemovable(s, from, self); err != nil {
		return false, err
	}
	// to is ours to take away when this run makes it or an earlier stopped copy of ours left it; a folder that was already there is
	// the player's and stays (a stopped copy in it keeps its marker and is resumed).
	_, e := os.Stat(to)
	ours := os.IsNotExist(e) || fileExists(filepath.Join(to, copyMarker))
	oldMods, newMods := filepath.Join(from, filepath.FromSlash(modsRel)), filepath.Join(to, filepath.FromSlash(modsRel))
	game, _ := treeBytes(from)
	mods, _ := treeBytes(oldMods)
	prog := p.Progress
	if prog == nil {
		prog = func(int64, int64, string) {}
	}
	// One bar for the game and its mods: the game's part counts the mods in its total, the mods' part starts after the game.
	p.Progress = func(done, total int64, file string) { prog(done, total+mods, file) }
	p.Source, p.Dest, p.FromStaging = from, to, false
	_, err = InstallCopy(ctx, p)
	if _, e := os.Stat(oldMods); err == nil && e == nil { // a copy leaves the mods out (skipInCopy); a move takes them along
		err = copyTree(ctx, oldMods, newMods, func(done, total int64, file string) { prog(game+done, game+total, file) })
		if err == nil {
			if bad := verifyTree(oldMods, newMods); len(bad) > 0 {
				err = fmt.Errorf("the copy of the mods does not match: %s", bad[0])
			}
		}
	}
	if err == nil {
		prog(game+mods, game+mods, checkingLine) // the bar's last look for a Cancel
		err = ctx.Err()                          // a Cancel at the very end still keeps from
	}
	if err != nil {
		if ours {
			os.RemoveAll(to)
		}
		return false, err
	}
	return true, os.RemoveAll(from)
}

// ---- the desktop shortcut ----

// shortcutName is the desktop shortcut's name (the same as the Steam entry).
const shortcutName = steamAppName

// MakeShortcut puts "The Isle Legacy" on the desktop: the copy's game program with the flag for its own Saved folder, the game's
// icon. The file is made by Windows' own shortcut service through mk.
func MakeShortcut(root, desktop string, mk func(lnk, target, args, workDir, icon, desc string) error) (string, error) {
	if !isLegacyBuild(root) {
		return "", fmt.Errorf("%w: %s", errNotLegacy, root)
	}
	if fi, err := os.Stat(desktop); err != nil || !fi.IsDir() {
		return "", errors.New("the desktop folder could not be found")
	}
	if checkGameRoot(desktop) == nil || inside(root, desktop) {
		return "", errors.New("that folder is a game folder, not a desktop")
	}
	exe, lnk := gameExe(root), filepath.Join(desktop, shortcutName+".lnk")
	return lnk, mk(lnk, exe, savedFlag, filepath.Dir(exe), gameProgram(root), "The Isle Legacy, with its own settings and saves (Steam must be running)")
}

// shortcutFile is our desktop shortcut's file when it exists ("" when not; used when a copy is removed; the .lnk is ours by its name).
func shortcutFile(desktop string) string {
	if desktop == "" {
		return ""
	}
	if p := filepath.Join(desktop, shortcutName+".lnk"); fileExists(p) {
		return p
	}
	return ""
}
