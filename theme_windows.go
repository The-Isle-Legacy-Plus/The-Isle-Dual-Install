//go:build windows

package main

import (
	"math"
	"sync"
	"syscall"
	"unsafe"
)

// The window's look, after dinocalls.com: the skull and a green name on a dark green band, dark green
// buttons and panels, and the first option in the site's green. Plain GDI drawing: nothing here changes what the window says
// or does, and every button is still a real Windows button (keyboard, screen readers, the tests' clicks).

var (
	msimg32 = syscall.NewLazyDLL("msimg32.dll")
	dwmapi  = syscall.NewLazyDLL("dwmapi.dll")

	pGradientFill     = msimg32.NewProc("GradientFill")
	pDwmSetWindowAttr = dwmapi.NewProc("DwmSetWindowAttribute")
	pBeginPaint       = user32.NewProc("BeginPaint")
	pEndPaint         = user32.NewProc("EndPaint")
	pInvalidateRect   = user32.NewProc("InvalidateRect")
	pDrawIconEx       = user32.NewProc("DrawIconEx")
	pLoadImage        = user32.NewProc("LoadImageW")
	pGetWindowText    = user32.NewProc("GetWindowTextW")
	pGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	pCreateRoundRgn   = gdi32.NewProc("CreateRoundRectRgn")
	pSelectClipRgn    = gdi32.NewProc("SelectClipRgn")
	pFrameRgn         = gdi32.NewProc("FrameRgn")
	pFillRgn          = gdi32.NewProc("FillRgn")
	pTextOut          = gdi32.NewProc("TextOutW")
	pSetCharExtra     = gdi32.NewProc("SetTextCharacterExtra")
)

func rgb(r, g, b uint32) uint32 { return r | g<<8 | b<<16 }

// dinocalls.com's colours
var (
	colPage      = rgb(13, 22, 16) // the page behind everything
	colPanelTop  = rgb(31, 52, 38) // a panel, top to bottom
	colPanelBot  = rgb(17, 29, 22)
	colEdge      = rgb(43, 74, 53) // a panel's border
	colText      = rgb(216, 227, 221)
	colMuted     = rgb(143, 181, 157)
	colTitle     = rgb(134, 239, 172)
	colGreenTop  = rgb(52, 184, 98) // the green button, top to bottom
	colGreenBot  = rgb(31, 133, 73)
	colGreenEdge = rgb(74, 222, 128)
	colLime      = rgb(217, 249, 157) // the name's gradient, top to bottom
	colNameBot   = rgb(34, 197, 94)
	colBtnTop    = rgb(33, 58, 42) // the other buttons
	colBtnBot    = rgb(24, 43, 31)
	colBtnEdge   = rgb(47, 81, 57)
	colTrack     = rgb(27, 40, 34) // the empty part of a progress bar
	colWhite     = rgb(255, 255, 255)
)

const (
	appName  = "The Isle Dual Install" // the title bar; the band shows the full name
	markName = "THE ISLE DUAL INSTALL"
	markSub  = "FOR LEGACY AND EVRIMA"

	wmPaint     = 0x000F
	wmDrawItem  = 0x002B
	bsOwnerDraw = 0x0000000B
	odsSelected = 0x0001
	odsFocus    = 0x0010
	imageIcon   = 1
	lrDefault   = 0x0040 // LR_DEFAULTSIZE
	diNormal    = 3
	dtCenter    = 0x0001
	dtVCenter   = 0x0004
	dtSingle    = 0x0020
	dtEllipsis  = 0x8000
)

type drawItem struct {
	CtlType, CtlID, ItemID, ItemAction, ItemState uint32
	Item, DC                                      uintptr
	Rc                                            winRect
	Data                                          uintptr
}

type paintStruct struct {
	DC                 uintptr
	Erase              int32
	Paint              winRect
	Restore, IncUpdate int32
	Reserved           [32]byte
}

// loadLook makes the fonts, brush and pictures of the look; a missing picture is left out, never an error.
func (u *winUI) loadLook(mkFont func(face string, pt, weight int) uintptr) (bigIcon uintptr) {
	u.fontButton = mkFont("Segoe UI", 10, 600)
	u.fontMark = mkFont("Segoe UI Black", 20, 900) // the nearest Windows font to the site's Lilita One
	u.fontSub = mkFont("Segoe UI", 8, 600)
	u.fontTick = mkFont("Segoe UI Symbol", 10, 700) // has the tick mark; Segoe UI may not
	u.page, _, _ = pCreateSolidBr.Call(uintptr(colPage))
	u.track, _, _ = pCreateSolidBr.Call(uintptr(colTrack))
	inst, _, _ := pGetModuleHandle.Call(0)
	s := u.sc(44)
	u.icon, _, _ = pLoadImage.Call(inst, 1 /* the skull, icon group 1 of make_syso.py */, imageIcon, uintptr(s), uintptr(s), 0)
	bigIcon, _, _ = pLoadImage.Call(inst, 1, imageIcon, 0, 0, lrDefault)
	return bigIcon
}

// darkFrame asks Windows for a dark title bar (Windows 10 2004+ reads 20, earlier builds 19; Windows 11 also takes the colour).
func darkFrame(hwnd uintptr) {
	if pDwmSetWindowAttr.Find() != nil {
		return
	}
	on, c := int32(1), colPage
	if r, _, _ := pDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4); r != 0 {
		pDwmSetWindowAttr.Call(hwnd, 19, uintptr(unsafe.Pointer(&on)), 4)
	}
	pDwmSetWindowAttr.Call(hwnd, 35 /* DWMWA_CAPTION_COLOR */, uintptr(unsafe.Pointer(&c)), 4)
}

func (u *winUI) headerH() int32 { return u.sc(76) }

type triVertex struct {
	X, Y       int32
	R, G, B, A uint16
}

// gradient fills r from top's colour down to bottom's.
func gradient(hdc uintptr, r winRect, top, bottom uint32) {
	v := [2]triVertex{{X: r.Left, Y: r.Top}, {X: r.Right, Y: r.Bottom}}
	for i, c := range [2]uint32{top, bottom} {
		v[i].R, v[i].G, v[i].B = uint16(c&0xFF)<<8, uint16(c>>8&0xFF)<<8, uint16(c>>16&0xFF)<<8
	}
	g := [2]uint32{0, 1}
	pGradientFill.Call(hdc, uintptr(unsafe.Pointer(&v[0])), 2, uintptr(unsafe.Pointer(&g[0])), 1, 1 /* GRADIENT_FILL_RECT_V */)
}

func (u *winUI) roundRgn(r winRect) uintptr {
	rad := u.sc(8)
	if h := r.Bottom - r.Top; rad > h {
		rad = h
	}
	g, _, _ := pCreateRoundRgn.Call(uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(rad), uintptr(rad))
	return g
}

// panel paints r as one of the site's rounded boxes: a top-to-bottom gradient and a border of edge's colour.
func (u *winUI) panel(hdc uintptr, r winRect, top, bottom, edge uint32, width int32) {
	g := u.roundRgn(r)
	pSelectClipRgn.Call(hdc, g)
	gradient(hdc, r, top, bottom)
	pSelectClipRgn.Call(hdc, 0)
	br, _, _ := pCreateSolidBr.Call(uintptr(edge))
	pFrameRgn.Call(hdc, g, br, uintptr(width), uintptr(width))
	pDeleteObject.Call(br)
	pDeleteObject.Call(g)
}

func textOut(hdc uintptr, x, y int32, s string) {
	p, _ := syscall.UTF16FromString(s)
	pTextOut.Call(hdc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1))
}

// drawButton paints one button. The first option (where the window starts) is green like the site's chosen tab; Cancel and
// the other options are dark panels. A pressed button darkens from the top; the keyboard's button gets a thicker bright edge.
func (u *winUI) drawButton(d *drawItem) {
	if d.CtlID == tickBtnID {
		u.drawTick(d)
		return
	}
	hdc, r := d.DC, d.Rc
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), u.page) // the corners outside the round shape
	top, bottom, edge, text, focusEdge := colBtnTop, colBtnBot, colBtnEdge, colText, colGreenEdge
	if d.CtlID == btnIDBase {
		top, bottom, edge, text, focusEdge = colGreenTop, colGreenBot, colGreenEdge, colWhite, colLime
	}
	pressed := d.ItemState&odsSelected != 0
	if pressed {
		top, bottom = bottom, top
	}
	width := int32(1)
	if d.ItemState&odsFocus != 0 {
		edge, width = focusEdge, u.sc(2)
	}
	u.panel(hdc, r, top, bottom, edge, width)

	var buf [512]uint16
	pGetWindowText.Call(d.Item, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	old, _, _ := pSelectObject.Call(hdc, u.fontButton)
	pSetBkMode.Call(hdc, transparent)
	pSetTextColor.Call(hdc, uintptr(text))
	if pressed {
		r.Top += u.sc(2) // the label moves down with the press
	}
	pDrawText.Call(hdc, uintptr(unsafe.Pointer(&buf[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), dtCenter|dtVCenter|dtSingle|dtNoPrefix|dtEllipsis)
	pSelectObject.Call(hdc, old)
}

// drawTick paints the tick box: a small panel, green with a white tick when ticked, dark when not, and its label beside it. The
// keyboard's tick box gets the bright edge (Space switches it).
func (u *winUI) drawTick(d *drawItem) {
	hdc, r := d.DC, d.Rc
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), u.page)
	u.mu.Lock()
	label, on := u.v.tick, u.v.ticked
	u.mu.Unlock()
	s := u.sc(20)
	top := r.Top + (r.Bottom-r.Top-s)/2
	box := winRect{r.Left, top, r.Left + s, top + s}
	fillTop, fillBot, edge, width := colBtnTop, colBtnBot, colGreenEdge, int32(1)
	if on {
		fillTop, fillBot = colGreenTop, colGreenBot
	}
	if d.ItemState&odsFocus != 0 {
		edge, width = colLime, u.sc(2)
	}
	u.panel(hdc, box, fillTop, fillBot, edge, width)
	pSetBkMode.Call(hdc, transparent)
	draw := func(text string, font uintptr, colour uint32, in winRect, flags uintptr) {
		old, _, _ := pSelectObject.Call(hdc, font)
		pSetTextColor.Call(hdc, uintptr(colour))
		withStr(text, func(p uintptr) { pDrawText.Call(hdc, p, ^uintptr(0), uintptr(unsafe.Pointer(&in)), flags) })
		pSelectObject.Call(hdc, old)
	}
	if on {
		draw("✔", u.fontTick, colWhite, box, dtCenter|dtVCenter|dtSingle|dtNoPrefix)
	}
	r.Left = box.Right + u.sc(10)
	draw(label, u.fontButton, colText, r, dtLeft|dtVCenter|dtSingle|dtNoPrefix|dtEllipsis)
}

// paint draws the band at the top (skull, name, line under it), the progress bar and the panel around the text box; the controls
// draw themselves.
func (u *winUI) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	cr, h := rect(hwnd), u.headerH()
	gradient(hdc, winRect{0, 0, cr.Right, h}, colPanelTop, colPanelBot)
	line := winRect{0, h - 1, cr.Right, h}
	edge, _, _ := pCreateSolidBr.Call(uintptr(colEdge))
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&line)), edge)
	pDeleteObject.Call(edge)

	x := u.sc(26)
	if u.icon != 0 {
		s := u.sc(44)
		pDrawIconEx.Call(hdc, uintptr(x), uintptr((h-s)/2), u.icon, uintptr(s), uintptr(s), 0, 0, diNormal)
		x += s + u.sc(12)
	}
	_, mh := u.measure(markName, u.fontMark, 1<<20)
	_, sh := u.measure(markSub, u.fontSub, 1<<20)
	y := (h - mh - sh) / 2
	pSetBkMode.Call(hdc, transparent)
	old, _, _ := pSelectObject.Call(hdc, u.fontMark)
	pSetCharExtra.Call(hdc, uintptr(u.sc(2)))
	// the name in the site's lime-to-green with smooth edges (GDI+; a GDI clip path was jagged), plain green if that fails
	if !u.gradientText(hdc, u.fontMark, x, y, mh, u.sc(2), markName, colLime, colNameBot) {
		pSetTextColor.Call(hdc, uintptr(colTitle))
		textOut(hdc, x, y, markName)
	}
	pSelectObject.Call(hdc, u.fontSub)
	pSetTextColor.Call(hdc, uintptr(colMuted))
	textOut(hdc, x, y+mh, markSub)
	pSetCharExtra.Call(hdc, 0)
	pSelectObject.Call(hdc, old)

	if u.boxOn {
		u.panel(hdc, u.box, colTrack, colTrack, colEdge, 1)
	}
	if u.barOn && u.spin { // a wait of unknown length (Steam downloading): a spinning wheel, not a bar that starts over
		u.spinner(hdc)
	} else if u.barOn {
		u.panel(hdc, u.bar, colTrack, colTrack, colEdge, 1)
		fill := u.bar
		fill.Right = fill.Left + (fill.Right-fill.Left)*int32(u.barPos)/1000
		if fill.Right > fill.Left {
			g := u.roundRgn(u.bar)
			pSelectClipRgn.Call(hdc, g)
			gradient(hdc, fill, colGreenTop, colGreenBot)
			pSelectClipRgn.Call(hdc, 0)
			pDeleteObject.Call(g)
		}
	}
}

// spinDots is how many dots make the wheel; barPos/1000 of a turn says which one is brightest.
const spinDots = 12

// spinner paints a ring of dots in the middle of the bar's place, the brightest at barPos, the ones behind it fading out. GDI+
// draws them with smooth edges (GDI's were jagged); GDI regions only if GDI+ cannot start.
func (u *winUI) spinner(hdc uintptr) {
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&u.bar)), u.page) // smooth edges blend with what is under them: start clean
	h := u.bar.Bottom - u.bar.Top
	cx, cy := float64(u.bar.Left+u.bar.Right)/2, float64(u.bar.Top)+float64(h)/2
	dot := float64(h) / 12 // a dot's radius: small enough that the twelve stand apart
	ring := float64(h)/2 - dot
	head := u.barPos * spinDots / 1000
	g := gdipGraphics(hdc)
	if g != 0 {
		defer pGdipDeleteGraphics.Call(g)
	}
	for i := 0; i < spinDots; i++ {
		behind := (head - i + spinDots) % spinDots                    // 0 = the brightest
		c := mix(colGreenTop, colTrack, 0.7*float64(behind)/spinDots) // the last ones stay faintly visible: a full ring
		a := 2 * math.Pi * float64(i) / spinDots
		x, y, d := int32(cx+ring*math.Sin(a)-dot), int32(cy-ring*math.Cos(a)-dot), int32(2*dot)
		if g != 0 {
			var br uintptr
			pGdipCreateSolidFill.Call(uintptr(argb(c)), uintptr(unsafe.Pointer(&br)))
			pGdipFillEllipseI.Call(g, br, uintptr(x), uintptr(y), uintptr(d), uintptr(d))
			pGdipDeleteBrush.Call(br)
			continue
		}
		r, _, _ := pCreateRoundRgn.Call(uintptr(x), uintptr(y), uintptr(x+d), uintptr(y+d), uintptr(d), uintptr(d))
		br, _, _ := pCreateSolidBr.Call(uintptr(c))
		pFillRgn.Call(hdc, r, br)
		pDeleteObject.Call(br)
		pDeleteObject.Call(r)
	}
}

var (
	gdiplus                   = syscall.NewLazyDLL("gdiplus.dll")
	pGdiplusStartup           = gdiplus.NewProc("GdiplusStartup")
	pGdipCreateFromHDC        = gdiplus.NewProc("GdipCreateFromHDC")
	pGdipDeleteGraphics       = gdiplus.NewProc("GdipDeleteGraphics")
	pGdipSetSmoothingMode     = gdiplus.NewProc("GdipSetSmoothingMode")
	pGdipSetTextRenderingHint = gdiplus.NewProc("GdipSetTextRenderingHint")
	pGdipCreateSolidFill      = gdiplus.NewProc("GdipCreateSolidFill")
	pGdipFillEllipseI         = gdiplus.NewProc("GdipFillEllipseI")
	pGdipDeleteBrush          = gdiplus.NewProc("GdipDeleteBrush")
	pGdipCreateLineBrushI     = gdiplus.NewProc("GdipCreateLineBrushI")
	pGdipCreateFontFromDC     = gdiplus.NewProc("GdipCreateFontFromDC")
	pGdipDeleteFont           = gdiplus.NewProc("GdipDeleteFont")
	pGdipDrawString           = gdiplus.NewProc("GdipDrawString")
	pGdipTypographicFormat    = gdiplus.NewProc("GdipStringFormatGetGenericTypographic")
	gdipOnce                  sync.Once
	gdipOK                    bool
)

// gdipGraphics is a GDI+ drawing surface on hdc with smooth edges and smooth text, or 0 when GDI+ cannot start. The caller
// deletes it (GdipDeleteGraphics).
func gdipGraphics(hdc uintptr) uintptr {
	gdipOnce.Do(func() {
		if gdiplus.Load() != nil {
			return
		}
		in := struct {
			Version                  uint32
			Callback                 uintptr
			NoBackgroundThread, NoCC int32
		}{Version: 1}
		var token uintptr
		r, _, _ := pGdiplusStartup.Call(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&in)), 0)
		gdipOK = r == 0
	})
	var g uintptr
	if !gdipOK {
		return 0
	}
	if r, _, _ := pGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&g))); r != 0 {
		return 0
	}
	pGdipSetSmoothingMode.Call(g, 4 /* AntiAlias */)
	pGdipSetTextRenderingHint.Call(g, 4 /* AntiAlias: a gradient brush cannot use ClearType */)
	return g
}

// argb is a GDI colour (0x00BBGGRR) as an opaque GDI+ colour (0xAARRGGBB).
func argb(c uint32) uint32 { return 0xFF000000 | (c&0xFF)<<16 | c&0xFF00 | c>>16&0xFF }

// gradientText draws s at x, y in the font selected into hdc, filled top to bottom from top's colour to bottom's, with smooth
// edges, extra pixels between the letters as SetTextCharacterExtra would. false = GDI+ could not draw it.
func (u *winUI) gradientText(hdc uintptr, font uintptr, x, y, h, extra int32, s string, top, bottom uint32) bool {
	g := gdipGraphics(hdc)
	if g == 0 {
		return false
	}
	defer pGdipDeleteGraphics.Call(g)
	var f, br, format uintptr
	if r, _, _ := pGdipCreateFontFromDC.Call(hdc, uintptr(unsafe.Pointer(&f))); r != 0 {
		return false
	}
	defer pGdipDeleteFont.Call(f)
	p1, p2 := [2]int32{x, y}, [2]int32{x, y + h}
	if r, _, _ := pGdipCreateLineBrushI.Call(uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)), uintptr(argb(top)),
		uintptr(argb(bottom)), 0, uintptr(unsafe.Pointer(&br))); r != 0 {
		return false
	}
	defer pGdipDeleteBrush.Call(br)
	pGdipTypographicFormat.Call(uintptr(unsafe.Pointer(&format))) // no padding around each letter: GDI's spacing
	for _, ch := range s {
		w, _ := u.measure(string(ch), font, 1<<20)
		t, _ := syscall.UTF16FromString(string(ch))
		rect := [4]float32{float32(x), float32(y), 0, 0} // 0 by 0: no layout box
		pGdipDrawString.Call(g, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)-1), f, uintptr(unsafe.Pointer(&rect)), format, br)
		x += w + extra
	}
	return true
}

// mix is a+(b-a)*t for each colour channel.
func mix(a, b uint32, t float64) uint32 {
	var out uint32
	for s := uint32(0); s < 24; s += 8 {
		x, y := float64(a>>s&0xFF), float64(b>>s&0xFF)
		out |= uint32(x+(y-x)*t) << s
	}
	return out
}
