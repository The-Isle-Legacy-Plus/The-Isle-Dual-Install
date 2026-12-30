package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeArt puts stand-ins for Steam's four pictures of The Isle in its cache: bars where the letters are, at the real ones' places.
func fakeArt(t *testing.T, cache string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cache, "0a1b2c"), 0o755); err != nil {
		t.Fatal(err)
	}
	bars := func(img draw.Image, left, right, top, bottom int, c color.Color) { // T H E (dot) I S L E
		for i := range 8 {
			x := left + i*(right-left)/8
			draw.Draw(img, image.Rect(x, top, x+(right-left)/8-3, bottom), image.NewUniform(c), image.Point{}, draw.Src)
		}
		draw.Draw(img, image.Rect(right-2, top, right, bottom), image.NewUniform(c), image.Point{}, draw.Src)
	}
	logo := image.NewNRGBA(image.Rect(0, 0, 512, 129))
	for i := range 8 {
		draw.Draw(logo, image.Rect(14+i*61, 88, 44+i*61, 118), image.White, image.Point{}, draw.Src)
	}
	cover := func(w, h, left, right, top, bottom int) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(img, img.Rect, image.NewUniform(color.Gray{12}), image.Point{}, draw.Src)
		bars(img, left, right, top, bottom, color.Gray{230})
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	var b bytes.Buffer
	if err := png.Encode(&b, logo); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cache, "logo.png"), b.Bytes())
	writeFile(t, filepath.Join(cache, "0a1b2c", "library_600x900.jpg"), cover(300, 450, 58, 240, 422, 434)) // a folder of its own, as newer Steams have it
	writeFile(t, filepath.Join(cache, "header.jpg"), cover(460, 215, 146, 312, 183, 195))
	writeFile(t, filepath.Join(cache, "library_hero.jpg"), []byte("the background"))
}

func TestSteamEntryGetsItsPictures(t *testing.T) {
	l, _ := lib(t, "evrima", true)
	copyRoot := filepath.Join(l, "steamapps", "common", copyName)
	exe := gameExe(copyRoot)
	legacyTree(t, copyRoot)
	cfg := steamCfg(t, "123")
	grid, cache := artPlace(cfg)
	id := strconv.FormatUint(uint64(shortcutAppID(`"`+exe+`"`, steamAppName)), 10)
	run := func(f func() (ShortcutResult, error)) string { // the pictures there are afterwards
		t.Helper()
		if _, err := f(); err != nil {
			t.Fatal(err)
		}
		var names []string
		ents, _ := os.ReadDir(grid)
		for _, e := range ents {
			names = append(names, strings.TrimPrefix(e.Name(), id))
		}
		return strings.Join(names, " ")
	}
	add := func() (ShortcutResult, error) { return AddSteamShortcut(cfg, exe) }
	prune := func() (ShortcutResult, error) { return PruneSteamShortcuts(cfg) }

	// Steam has no pictures of The Isle: the entry is there all the same
	if got := run(add); got != "" || !inSteamLibrary(cfg, exe) {
		t.Fatal(got)
	}
	// a cover the player chose stays; the others come with the next Repair
	fakeArt(t, cache)
	mine := filepath.Join(grid, id+"p.png")
	os.Mkdir(grid, 0o755)
	writeFile(t, mine, []byte("the player's"))
	if got := run(add); got != ".jpg .json _hero.jpg _logo.png p.png" {
		t.Fatal(got)
	}
	os.Remove(mine)
	if got := run(add); got != ".jpg .json _hero.jpg _logo.png p.jpg" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(filepath.Join(grid, id+"_hero.jpg")); string(b) != "the background" {
		t.Fatal("the background is not Steam's")
	}
	// both covers: the same size, THE ISLE one line higher, LEGACY as a whole where it stood
	for end, want := range map[string]image.Rectangle{"p.jpg": image.Rect(58, 422, 240, 434), ".jpg": image.Rect(146, 183, 312, 195)} {
		f, err := os.Open(filepath.Join(grid, id+end))
		if err != nil {
			t.Fatal(err)
		}
		pic, err := jpeg.Decode(f)
		f.Close()
		if err != nil || (end == "p.jpg" && pic.Bounds().Size() != image.Pt(300, 450)) || (end == ".jpg" && pic.Bounds().Size() != image.Pt(460, 215)) {
			t.Fatal(end, err)
		}
		ink := func(y int) (n int) {
			for x := want.Min.X; x < want.Max.X; x++ {
				if r, _, _, _ := pic.At(x, y).RGBA(); r > 0x6000 {
					n++
				}
			}
			return n
		}
		if ink(want.Min.Y+1) < 5 || ink(want.Max.Y-2) < 5 || ink(want.Min.Y-4) != 0 || ink(want.Max.Y+3) != 0 || ink(want.Min.Y-16) < 50 {
			t.Errorf("%s: LEGACY %d..%d, air %d %d, THE ISLE %d", end, ink(want.Min.Y+1), ink(want.Max.Y-2), ink(want.Min.Y-4), ink(want.Max.Y+3), ink(want.Min.Y-16))
		}
	}
	// the game is gone: our pictures go with the entry, a logo the player put there since stays
	writeFile(t, filepath.Join(grid, id+"_logo.png"), []byte("the player's"))
	os.RemoveAll(copyRoot)
	if got := run(prune); got != "_logo.png" {
		t.Fatal(got)
	}
}

// Pictures Steam doesn't have or this program doesn't know (The Isle may get new ones), and Steam's newer names for the covers: only
// what can't be made is left out. In December 2026 a renamed wide cover cost players all five.
func TestOnePictureLessLeavesTheOthers(t *testing.T) {
	all := ".jpg .json _hero.jpg _logo.png p.jpg"
	for name, c := range map[string]struct{ file, to, want string }{ // to: the file's new name, "" = deleted, "other" = another picture in it
		"all there":          {"logo.png", "logo.png", all},
		"wide cover renamed": {"header.jpg", "library_header.jpg", all},
		"cover renamed":      {"0a1b2c/library_600x900.jpg", "library_capsule.jpg", all},
		"no wide cover":      {"header.jpg", "", ".json _hero.jpg _logo.png p.jpg"},
		"other wide cover":   {"header.jpg", "other", ".json _hero.jpg _logo.png p.jpg"},
		"no background":      {"library_hero.jpg", "", ".jpg .json _logo.png p.jpg"},
		"no logo":            {"logo.png", "", "_hero.jpg"},
		"other logo":         {"logo.png", "other", "_hero.jpg"},
	} {
		cache := t.TempDir()
		fakeArt(t, cache)
		file := filepath.Join(cache, filepath.FromSlash(c.file))
		switch c.to {
		case "":
			os.Remove(file)
		case "other":
			var b bytes.Buffer
			plain := image.NewGray(image.Rect(0, 0, 460, 215))
			if c.file == "logo.png" {
				png.Encode(&b, plain)
			} else {
				jpeg.Encode(&b, plain, nil)
			}
			writeFile(t, file, b.Bytes())
		default:
			if err := os.Rename(file, filepath.Join(cache, c.to)); err != nil {
				t.Fatal(err)
			}
		}
		if got := strings.Join(slices.Sorted(maps.Keys(steamArt(cache))), " "); got != c.want {
			t.Errorf("%s: made %q, want %q", name, got, c.want)
		}
	}
}
