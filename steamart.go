package main

// The pictures of The Isle Legacy's page in the Steam library: The Isle's own ones, with LEGACY under the logo. They are made on the
// player's PC from the pictures Steam keeps there, so none of the game's art is in this program.

import (
	"bytes"
	_ "embed"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// G, A, C and Y drawn to go with the logo's letters, at the size of Steam's logo picture. L and E are the logo's own.
//
//go:embed letters.png
var lettersPNG []byte

// lineGap is the room between THE ISLE and LEGACY, in the pixels of Steam's logo picture.
const lineGap = 27

var errArt = errors.New("Steam's pictures of The Isle aren't the ones this program knows")

// steamArt makes the pictures from Steam's cache of The Isle's (appcache\librarycache\376210): the logo and the two covers get
// their line, the background is copied as it is. The keys are the endings of the file names in Steam's grid folder, after the entry's
// number. A picture Steam doesn't have, or one this program doesn't know, is left out; the others are made all the same.
func steamArt(cache string) map[string][]byte {
	out := map[string][]byte{}
	if b, err := findArt(cache, "library_hero.jpg"); err == nil {
		out["_hero.jpg"] = b
	}
	b, _ := findArt(cache, "logo.png")
	src, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return out
	}
	logo, err := legacyLogo(src)
	if err != nil {
		return out
	}
	var pic bytes.Buffer
	if png.Encode(&pic, logo) != nil {
		return out
	}
	out["_logo.png"] = pic.Bytes()
	// where Steam puts The Isle's own logo, with room for the extra line
	out[".json"] = []byte(`{"nVersion":1,"logoPosition":{"pinnedPosition":"BottomLeft","nWidthPct":41,"nHeightPct":59}}`)
	// LEGACY on the covers too: in the library's grid the two games look alike without it. Steam is giving the covers new names, game
	// by game (The Isle's wide one in December 2026).
	for end, names := range map[string][]string{"p.jpg": {"library_capsule.jpg", "library_600x900.jpg"}, ".jpg": {"library_header.jpg", "header.jpg"}} {
		b, _ := findArt(cache, names...)
		src, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			continue
		}
		cover, err := legacyCover(src, logo)
		if err != nil {
			continue
		}
		var pic bytes.Buffer
		if jpeg.Encode(&pic, cover, &jpeg.Options{Quality: 95}) == nil {
			out[end] = pic.Bytes()
		}
	}
	return out
}

// legacyCover writes LEGACY under THE ISLE in a cover, as in the logo. The picture moves up by that line, and its own dark ground
// fills the strip below.
func legacyCover(src image.Image, logo *image.NRGBA) (image.Image, error) {
	b := src.Bounds()
	bright := func(x, y int) int {
		r, g, b, _ := src.At(x, y).RGBA()
		return int(r+g+b) / 3 / 257
	}
	var title image.Rectangle // THE ISLE in the cover: the lowest rows with bright pixels
	for y := b.Max.Y - 1; y > b.Min.Y+b.Dy()/2; y-- {
		var row image.Rectangle
		for x := b.Min.X; x < b.Max.X; x++ {
			if bright(x, y) > 110 {
				row = row.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		if row.Empty() && !title.Empty() {
			break
		}
		title = title.Union(row)
	}
	_, legacy := runs(logo, image.Rect(logo.Rect.Min.X, logo.Rect.Max.Y*7/10, logo.Rect.Max.X, logo.Rect.Max.Y))
	for x := title.Min.X - title.Dx()/20; x < title.Min.X; x++ { // the thin arm of the T
		if bright(x, title.Min.Y) > 60 || bright(x, title.Min.Y-1) > 60 {
			title.Min.X = x
			title.Min.Y--
			break
		}
	}
	ground := b.Max.Y - title.Max.Y - 2 // the rows below THE ISLE
	if d := title.Dx() * 10 / max(1, title.Dy()); d < 120 || d > 180 || ground < 1 || legacy.Empty() {
		return nil, errArt
	}
	k := float64(title.Dx()) / float64(legacy.Dx())
	up := int(math.Round(k*2*lineGap)) + title.Dy()
	out := image.NewNRGBA(b)
	draw.Draw(out, b, src, b.Min.Add(image.Pt(0, up)), draw.Src)
	for y := 0; y < up; y++ { // there and back again
		n := y % (2 * ground)
		at := b.Max.Y - up + y
		draw.Draw(out, image.Rect(b.Min.X, at, b.Max.X, at+1), src, image.Pt(b.Min.X, b.Max.Y-1-min(n, 2*ground-1-n)), draw.Src)
	}
	line := scaled(logo, legacy.Inset(-1), title.Dx(), title.Dy())
	at := line.Rect.Add(image.Pt(title.Min.X, title.Max.Y-title.Dy()))
	draw.DrawMask(out, at, image.NewUniform(color.NRGBA{236, 236, 230, 220}), image.Point{}, line, image.Point{}, draw.Over)
	return out, nil
}

// lower is the part of the logo picture with THE ISLE.
func lower(logo image.Image) image.Rectangle {
	b := logo.Bounds()
	return image.Rect(b.Min.X, b.Min.Y+b.Dy()*6/10, b.Max.X, b.Max.Y)
}

// artKinds are the endings of a grid picture's name without its type: cover, wide cover, background, logo.
var artKinds = []string{"p", "", "_hero", "_logo"}

// artPlace is where Steam keeps a Non-Steam game's own pictures, and where it keeps The Isle's.
func artPlace(cfgDir string) (grid, cache string) {
	return filepath.Join(cfgDir, "grid"), filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(cfgDir))), "appcache", "librarycache", steamAppID)
}

// addArt gives a library entry the pictures it has none of: one the player chose stays. Pictures are only looks, so whatever goes
// wrong here leaves the entry without them and stops nothing.
func addArt(cfgDir string, id uint32) {
	grid, cache := artPlace(cfgDir)
	made := steamArt(cache)
	if id == 0 || len(made) == 0 || os.MkdirAll(grid, 0o755) != nil {
		return
	}
	name := filepath.Join(grid, strconv.FormatUint(uint64(id), 10))
	for _, kind := range artKinds {
		own := func(end string) bool { _, err := os.Stat(name + kind + end); return err == nil }
		if slices.ContainsFunc([]string{".png", ".jpg", ".jpeg", ".webp", ".gif"}, own) {
			continue
		}
		for end, b := range made {
			if strings.TrimSuffix(end, filepath.Ext(end)) == kind && end != ".json" {
				os.WriteFile(name+end, b, 0o644)
			}
		}
		if kind == "_logo" && made[".json"] != nil { // where our logo stands on the page
			os.WriteFile(name+".json", made[".json"], 0o644)
		}
	}
}

// dropArt removes the pictures of an entry that is gone, only those that are still exactly what addArt makes.
func dropArt(cfgDir string, id uint32) {
	grid, cache := artPlace(cfgDir)
	if id == 0 {
		return
	}
	for end, b := range steamArt(cache) {
		path := filepath.Join(grid, strconv.FormatUint(uint64(id), 10)+end)
		if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, b) {
			os.Remove(path)
		}
	}
}

// findArt reads one of Steam's cached pictures, by the first of its names that is there: newer Steams keep each in a folder of its own
// below the game's.
func findArt(cache string, names ...string) ([]byte, error) {
	for _, name := range names {
		var path string
		filepath.WalkDir(cache, func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() && e.Name() == name {
				path = p
				return fs.SkipAll
			}
			return err
		})
		if path != "" {
			return os.ReadFile(path)
		}
	}
	return nil, os.ErrNotExist
}

// legacyLogo is The Isle's logo with a second line, LEGACY, as high and as wide as THE ISLE; twice the size, for sharp letters.
func legacyLogo(src image.Image) (*image.NRGBA, error) {
	const up, below = 2, 10
	b := src.Bounds()
	isle, rows := runs(src, lower(src))
	letters, err := png.Decode(bytes.NewReader(lettersPNG))
	if err != nil {
		return nil, err
	}
	gacy, _ := runs(letters, letters.Bounds())
	if len(isle) != 8 || len(gacy) != 4 { // T H E (dot) I S L E
		return nil, errArt
	}
	high := rows.Dy()
	type glyph struct { // each with a row of air above and below
		img  image.Image
		from image.Rectangle
		wide float64 // in the logo's pixels
	}
	var line []glyph
	add := func(img image.Image, cols []image.Rectangle, top int) {
		for _, r := range cols {
			line = append(line, glyph{img, image.Rect(r.Min.X-1, top-1, r.Max.X+1, top+high+1), float64(r.Dx() + 2)})
		}
	}
	add(src, isle[6:], rows.Min.Y)
	add(letters, gacy, letters.Bounds().Min.Y+1)
	left, right := float64(isle[0].Min.X), float64(isle[7].Max.X)
	air := right - left
	for _, g := range line {
		air -= g.wide
	}
	air /= float64(len(line) - 1)
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx()*up, (rows.Max.Y-b.Min.Y+lineGap+high+below)*up))
	draw.Draw(out, image.Rect(0, 0, b.Dx()*up, b.Dy()*up), scaled(src, b, b.Dx()*up, b.Dy()*up), image.Point{}, draw.Over)
	x, y := left, rows.Max.Y+lineGap
	for _, g := range line {
		w, h := int(math.Round(g.wide*up)), (high+2)*up
		at := image.Pt(int(math.Round((x-float64(b.Min.X))*up)), (y-1-b.Min.Y)*up)
		draw.Draw(out, image.Rect(at.X, at.Y, at.X+w, at.Y+h), scaled(g.img, g.from, w, h), image.Point{}, draw.Over)
		x += g.wide + air
	}
	return out, nil
}

// runs finds the letters in a part of a picture with a clear background: each one's columns, and the rows they all take.
func runs(img image.Image, in image.Rectangle) (cols []image.Rectangle, rows image.Rectangle) {
	start := -1
	for x := in.Min.X; x <= in.Max.X; x++ {
		ink := false
		for y := in.Min.Y; x < in.Max.X && y < in.Max.Y; y++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0x3c00 {
				ink, rows = true, rows.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		switch {
		case ink && start < 0:
			start = x
		case !ink && start >= 0:
			cols, start = append(cols, image.Rect(start, in.Min.Y, x, in.Max.Y)), -1
		}
	}
	return cols, rows
}

// scaled is a part of a picture at another size (Catmull-Rom, over the whole area a new pixel covers when it gets smaller).
func scaled(src image.Image, part image.Rectangle, w, h int) *image.NRGBA {
	weights := func(from, to int) [][]float64 {
		step := float64(from) / float64(to)
		reach := max(step, 1)
		all := make([][]float64, to)
		for i := range all {
			at := (float64(i)+0.5)*step - 0.5
			all[i] = make([]float64, from)
			sum := 0.0
			for j := max(0, int(at-2*reach)); j <= min(from-1, int(at+2*reach)+1); j++ {
				d, v := math.Abs(float64(j)-at)/reach, 0.0
				if d < 1 {
					v = 1.5*d*d*d - 2.5*d*d + 1
				} else if d < 2 {
					v = -0.5*d*d*d + 2.5*d*d - 4*d + 2
				}
				all[i][j] = v
				sum += v
			}
			for j := range all[i] {
				all[i][j] /= sum
			}
		}
		return all
	}
	wx, wy := weights(part.Dx(), w), weights(part.Dy(), h)
	mid := make([][4]float64, w*part.Dy()) // colours multiplied by their alpha
	for y := 0; y < part.Dy(); y++ {
		for j := 0; j < part.Dx(); j++ {
			r, g, b, a := src.At(part.Min.X+j, part.Min.Y+y).RGBA()
			for x := 0; x < w; x++ {
				if k := wx[x][j]; k != 0 {
					m := &mid[y*w+x]
					m[0] += k * float64(r)
					m[1] += k * float64(g)
					m[2] += k * float64(b)
					m[3] += k * float64(a)
				}
			}
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var c [4]float64
			for j, k := range wy[y] {
				if k != 0 {
					for n := range c {
						c[n] += k * mid[j*w+x][n]
					}
				}
			}
			if a := min(c[3], 0xffff); a > 0 {
				at := out.PixOffset(x, y)
				for n := 0; n < 3; n++ {
					out.Pix[at+n] = uint8(math.Round(255 * min(1, max(0, c[n]/c[3]))))
				}
				out.Pix[at+3] = uint8(math.Round(a / 257))
			}
		}
	}
	return out
}
