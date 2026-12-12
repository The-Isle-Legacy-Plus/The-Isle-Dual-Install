package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Putting a Legacy game into a folder of its own (README.md). Two ways, both only into a NEW folder the player
// confirmed, never into Steam's own install folder (checkDestination):
//   - moveTree: the depot download folder is renamed into place (one volume: instant, no second 22 GB, nothing left behind);
//   - copyTree: a real copy, resumable (a finished file with the source's size and time is skipped on the next try), every
//     size checked afterwards.
// Only install.go calls these.

// copyMarker marks a folder this program is still filling, so an interrupted copy can be resumed and a folder that is
// someone's game is never written into. It is removed when the copy checked out.
const copyMarker = ".dualinstall-copy"

// skipInCopy says whether a path (slash separated, relative to the source) is left out of a copy: the mods folder. Only a move
// (MoveFromSteam, on the player's "Move Legacy Mods Over Too!") takes mods along.
func skipInCopy(rel string) bool {
	r := strings.ToLower(filepath.ToSlash(rel))
	const mods = "theisle/content/paks/~mods"
	return r == mods || strings.HasPrefix(r, mods+"/")
}

type treeFile struct {
	Rel  string
	Size int64
	Mod  time.Time
}

// listTree lists the regular files and the folders of src (without what skipInCopy leaves out) and the total size.
// A link or any other irregular entry stops it: a game folder has none, and a link could lead out of the folder.
func listTree(src string) (files []treeFile, dirs []string, total int64, err error) {
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if skipInCopy(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return fmt.Errorf("%s is a link or a special file; it is not copied", p)
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		info, ierr := os.Lstat(p) // not d.Info(): the folder's listing keeps the old size of a file another program is still writing
		if ierr != nil {
			return ierr
		}
		files = append(files, treeFile{Rel: rel, Size: info.Size(), Mod: info.ModTime()})
		total += info.Size()
		return nil
	})
	return
}

// treeBytes is the size of what a copy of src would hold.
func treeBytes(src string) (int64, error) {
	_, _, n, err := listTree(src)
	return n, err
}

// CopyProgress reports bytes done of the total and the file being copied.
type CopyProgress func(done, total int64, file string)

var errMoveFailed = errors.New("the folder could not be moved")

// moveTree renames src to dst; dst must not exist or be an empty folder, which it removes first. It fails when src and dst are
// on different drives or Windows refuses, leaving src where it was; the caller then copies.
func moveTree(src, dst string) error {
	if fi, err := os.Stat(dst); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%w: %s is a file", errMoveFailed, dst)
		}
		if err := os.Remove(dst); err != nil { // only works on an empty folder
			return fmt.Errorf("%w: %s is not empty", errMoveFailed, dst)
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("%w: %v", errMoveFailed, err)
	}
	return nil
}

// upToDate says whether to already holds f: an earlier, stopped copy finished it (copyOne gives each file its source's time),
// and the source has not changed since.
func upToDate(to string, f treeFile) bool {
	fi, err := os.Stat(to)
	return err == nil && fi.Mode().IsRegular() && fi.Size() == f.Size && fi.ModTime().Sub(f.Mod).Abs() < 2*time.Second // FAT keeps 2 s
}

// copyNeeds is what a copy of src into dst still has to write (an earlier, stopped copy may have done part of it) and the size
// of src's biggest file.
func copyNeeds(src, dst string) (left, biggest int64, err error) {
	files, _, _, err := listTree(src)
	for _, f := range files {
		to := filepath.Join(dst, f.Rel)
		if !upToDate(to, f) {
			left += f.Size
			if part, err := os.Stat(to + ".part"); err == nil { // rewritten from the start, so its space comes back first
				left -= min(part.Size(), f.Size)
			}
		}
		biggest = max(biggest, f.Size)
	}
	return left, biggest, err
}

// copyTree copies src into dst. A file already there and upToDate is kept (resuming); the rest is written as <name>.part and
// renamed when whole, so a stopped copy never leaves a half file under its real name.
func copyTree(ctx context.Context, src, dst string, prog CopyProgress) error {
	files, dirs, total, err := listTree(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(dst, d), 0o755); err != nil {
			return err
		}
	}
	var done int64
	buf := make([]byte, 1<<20)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		to := filepath.Join(dst, f.Rel)
		if upToDate(to, f) {
			done += f.Size
			if prog != nil {
				prog(done, total, f.Rel)
			}
			continue
		}
		if err := copyOne(ctx, filepath.Join(src, f.Rel), to, f.Mod, buf, func(n int64) {
			done += n
			if prog != nil {
				prog(done, total, f.Rel)
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

// renameFile is os.Rename; tests swap it.
var renameFile = os.Rename

func copyOne(ctx context.Context, from, to string, mod time.Time, buf []byte, step func(int64)) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	part := to + ".part"
	out, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return werr
			}
			step(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(part, mod, mod); err != nil {
		return err
	}
	for try := 1; ; try++ { // a virus scanner may hold a new file for a moment
		err := renameFile(part, to)
		if err == nil || try == 5 || ctx.Err() != nil {
			return err
		}
		time.Sleep(time.Duration(try) * 200 * time.Millisecond)
	}
}

// verifyTree checks that dst holds every file of src with the same size; it returns the problems found (at most 25).
func verifyTree(src, dst string) []string {
	files, _, _, err := listTree(src)
	if err != nil {
		return []string{err.Error()}
	}
	var bad []string
	for _, f := range files {
		fi, err := os.Stat(filepath.Join(dst, f.Rel))
		switch {
		case err != nil:
			bad = append(bad, f.Rel+": missing")
		case !fi.Mode().IsRegular() || fi.Size() != f.Size:
			bad = append(bad, fmt.Sprintf("%s: %d bytes, expected %d", f.Rel, fi.Size(), f.Size))
		}
		if len(bad) >= 25 {
			break
		}
	}
	return bad
}

// checkDestination says why dst cannot take a new Legacy game ("" error when it can). It never allows Steam's own
// install folder (nor anything inside a folder Steam has an install record for), the source itself, or a folder that
// already holds something that is not a copy this program was making.
func checkDestination(src, dst string) error {
	if !filepath.IsAbs(dst) {
		return fmt.Errorf("%q is not a full path", dst)
	}
	src, dst = filepath.Clean(src), filepath.Clean(dst)
	if sameFolder(src, dst) || inside(src, dst) || inside(dst, src) {
		return fmt.Errorf("it's the folder Legacy is copied from. Pick a different folder")
	}
	for a := dst; ; a = filepath.Dir(a) {
		if _, managed := readManifest(a); managed {
			return fmt.Errorf("%s is Steam's own The Isle folder. Pick a different folder", a)
		}
		if filepath.Dir(a) == a {
			break
		}
	}
	if fi, err := os.Stat(filepath.Dir(dst)); err != nil || !fi.IsDir() {
		return fmt.Errorf("the folder %s does not exist", filepath.Dir(dst))
	}
	ents, err := os.ReadDir(dst)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	case len(ents) == 0:
		return nil
	}
	if fileExists(filepath.Join(dst, copyMarker)) {
		return nil // an earlier copy of ours that was stopped: it is resumed
	}
	return fmt.Errorf("%s already has other files in it", dst)
}
