//go:build windows

package main

import (
	"errors"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The setup's small native window. Plain Windows controls from the standard library's
// syscall layer: a title, some text and buttons, with a band at the top and a progress bar drawn in dinocalls.com's look
// (theme_windows.go). It listens on nothing, opens no port, takes no login and no
// typing, and keeps nothing; it exists only while a question or a progress bar is on screen.
//
// One goroutine owns the window (Windows wants all of a window's messages on the thread that made it); the rest of the
// program talks to it through winUI's methods, which return when the player has clicked.

var (
	gdi32 = syscall.NewLazyDLL("gdi32.dll")

	pRegisterClassEx    = user32.NewProc("RegisterClassExW")
	pCreateWindowEx     = user32.NewProc("CreateWindowExW")
	pDefWindowProc      = user32.NewProc("DefWindowProcW")
	pGetMessage         = user32.NewProc("GetMessageW")
	pTranslateMessage   = user32.NewProc("TranslateMessage")
	pDispatchMessage    = user32.NewProc("DispatchMessageW")
	pPostMessage        = user32.NewProc("PostMessageW")
	pSendMessage        = user32.NewProc("SendMessageW")
	pShowWindow         = user32.NewProc("ShowWindow")
	pDestroyWindow      = user32.NewProc("DestroyWindow")
	pSetWindowText      = user32.NewProc("SetWindowTextW")
	pSetWindowPos       = user32.NewProc("SetWindowPos")
	pMoveWindow         = user32.NewProc("MoveWindow")
	pAdjustWindowRectEx = user32.NewProc("AdjustWindowRectEx")
	pGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	pSetForegroundWin   = user32.NewProc("SetForegroundWindow")
	pLoadCursor         = user32.NewProc("LoadCursorW")
	pGetDC              = user32.NewProc("GetDC")
	pReleaseDC          = user32.NewProc("ReleaseDC")
	pDrawText           = user32.NewProc("DrawTextW")
	pSetTimer           = user32.NewProc("SetTimer")
	pKillTimer          = user32.NewProc("KillTimer")
	pSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	pSetFocus           = user32.NewProc("SetFocus")
	pGetClientRect      = user32.NewProc("GetClientRect")
	pFillRect           = user32.NewProc("FillRect")
	pIsDialogMessage    = user32.NewProc("IsDialogMessageW")
	pGetFocus           = user32.NewProc("GetFocus")
	pGetDlgCtrlID       = user32.NewProc("GetDlgCtrlID")
	pSystemParamsInfo   = user32.NewProc("SystemParametersInfoW")
	pSetWindowTheme     = syscall.NewLazyDLL("uxtheme.dll").NewProc("SetWindowTheme")

	pCreateFont    = gdi32.NewProc("CreateFontW")
	pSelectObject  = gdi32.NewProc("SelectObject")
	pDeleteObject  = gdi32.NewProc("DeleteObject")
	pSetBkMode     = gdi32.NewProc("SetBkMode")
	pSetBkColor    = gdi32.NewProc("SetBkColor")
	pSetTextColor  = gdi32.NewProc("SetTextColor")
	pGetDeviceCaps = gdi32.NewProc("GetDeviceCaps")
	pCreateSolidBr = gdi32.NewProc("CreateSolidBrush")
)

const (
	wmSetFocus      = 0x0007
	wmClose         = 0x0010
	wmKeyDown       = 0x0100
	vkReturn        = 0x0D
	wmCommand       = 0x0111
	wmTimer         = 0x0113
	wmCtlColorStat  = 0x0138
	wmEraseBkgnd    = 0x0014
	wmSetFont       = 0x0030
	wmApp           = 0x8000
	wmApplyView     = wmApp + 1
	wmProgressNudge = wmApp + 2
	wmHide          = wmApp + 3
	wmPickFolder    = wmApp + 4

	wsOverlapped = 0x00000000
	wsCaption    = 0x00C00000
	wsSysMenu    = 0x00080000
	wsChild      = 0x40000000
	wsVisible    = 0x10000000
	wsTabStop    = 0x00010000
	wsClipSibl   = 0x04000000
	wsVScroll    = 0x00200000

	bnClicked = 0 // a WM_COMMAND's notification: a click (owner-drawn buttons also send double clicks)
	idOK      = 1 // Enter, from IsDialogMessage
	idCancel  = 2 // Esc, from IsDialogMessage

	ssLeft     = 0x00000000
	ssNoPrefix = 0x00000080

	esMultiline   = 0x0004
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800

	swHide = 0
	swShow = 5

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
	swpShowWindow = 0x0040
	hwndTop       = 0           // HWND_TOP: in front of our own windows, not above everything (Steam's windows must be able to come over)
	hwndTopmost   = ^uintptr(0) // HWND_TOPMOST, then HWND_NOTOPMOST: once above every window, without staying there
	hwndNoTopmost = ^uintptr(1)

	dtWordBreak = 0x0010
	dtCalcRect  = 0x0400
	dtNoPrefix  = 0x0800
	dtLeft      = 0x0000

	transparent  = 1
	logPixelsY   = 90
	smCxScreen   = 0
	smCyScreen   = 1
	spiWorkArea  = 0x0030
	idcArrow     = 32512
	btnIDBase    = 100
	cancelBtnID  = 99
	tickBtnID    = 98
	progressTick = 1

	spinStepMs    = 120 // how often the wheel moves one dot on
	stackLabelLen = 22  // a button label longer than this puts the buttons one under the other
	minButtonW    = 110 // the narrowest button in a row, before scaling
	clientW       = 560 // the window's inside width, before scaling
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

type winRect struct{ Left, Top, Right, Bottom int32 }

// view is what the window shows now; winUI changes it under its lock and tells the window thread.
type view struct {
	title    string
	body     string
	buttons  []string
	hints    []string // a mouse-over per button, by index
	tick     string   // the tick box's label ("" = none)
	ticked   bool
	box      string // a folder in a text box under the body ("" = none), button boxBtn beside it, after under it
	boxBtn   int
	after    string
	progress bool // a bar and a Cancel button instead of the choice buttons
	done     int64
	total    int64
	rebuild  bool // the controls must be made again (a new question or the first progress call)
}

type winUI struct {
	mu        sync.Mutex
	v         view
	hwnd      uintptr
	ready     chan struct{}
	startOnce sync.Once
	result    chan int // the answer to the question on screen
	pickStart string   // where the folder picker opens
	picked    chan string
	cancelled bool
	failed    error

	// window-thread state
	titleW, bodyW, tickW          uintptr
	boxW, afterW                  uintptr // the text box and the text under it
	box                           winRect // the panel around the text box, drawn by paint
	boxOn                         bool
	track                         uintptr // the text box's brush
	btnW                          []uintptr
	tipW                          uintptr // the mouse-overs of this view's buttons (0 = none)
	fontTitle, fontBody           uintptr
	fontButton, fontMark, fontSub uintptr // theme_windows.go
	fontTick                      uintptr
	page, icon                    uintptr // the page's brush, the skull at the top
	bar                           winRect // the progress bar, drawn by paint
	barOn, spin                   bool    // spin: the bar's place holds the spinning wheel (a wait of unknown length)
	barPos                        int     // of 1000
	scale                         float64
	spinDot                       int  // the wheel's brightest dot, 0 to spinDots-1
	bodyScroll                    bool // the body is a scrolling text box: it is taller than the screen has room for
	lastNudge                     time.Time
}

func newWindowUI() ui { return newWinUI() }

func newWinUI() *winUI {
	return &winUI{ready: make(chan struct{}), result: make(chan int, 1), picked: make(chan string, 1)}
}

var theWin *winUI // the window procedure is a plain callback: it finds its window here (there is only one)

func (u *winUI) start() error {
	u.startOnce.Do(func() {
		go u.thread()
	})
	<-u.ready
	return u.failed
}

func utf16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

// withStr calls f with a pointer to the UTF-16 form of s that stays alive for the whole call.
func withStr(s string, f func(p uintptr)) {
	p := utf16(s)
	f(uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}

func (u *winUI) thread() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	theWin = u
	fail := func(e error) { u.failed = e; close(u.ready) }
	pSetProcessDPIAware.Call()

	hdc, _, _ := pGetDC.Call(0)
	dpi, _, _ := pGetDeviceCaps.Call(hdc, logPixelsY)
	pReleaseDC.Call(0, hdc)
	if dpi == 0 {
		dpi = 96
	}
	u.scale = float64(dpi) / 96
	mkFont := func(name string, pt, weight int) uintptr {
		h := -int32(float64(pt) * float64(dpi) / 72)
		var f uintptr
		withStr(name, func(face uintptr) {
			f, _, _ = pCreateFont.Call(uintptr(h), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5 /* CLEARTYPE */, 0, face)
		})
		return f
	}
	u.fontTitle, u.fontBody = mkFont("Segoe UI", 13, 600), mkFont("Segoe UI", 10, 400)
	bigIcon := u.loadLook(mkFont)

	inst := uintptr(0)
	cls := utf16("IsleDualInstallWindow")
	cur, _, _ := pLoadCursor.Call(0, idcArrow)
	wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: syscall.NewCallback(wndProc), Instance: inst, Icon: bigIcon, Cursor: cur, Background: u.page, ClassName: cls}
	if r, _, e := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		fail(errors.New("could not register the window: " + e.Error()))
		return
	}
	var hwnd uintptr
	var e error
	withStr(appName, func(title uintptr) {
		hwnd, _, e = pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls)), title, wsOverlapped|wsCaption|wsSysMenu, 100, 100, 400, 300, 0, 0, inst, 0)
	})
	runtime.KeepAlive(cls)
	if hwnd == 0 {
		fail(errors.New("could not create the window: " + e.Error()))
		return
	}
	u.hwnd = hwnd
	darkFrame(hwnd)
	close(u.ready)

	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		if heldEnter(m) {
			continue
		}
		// Windows' dialog keys: Tab moves between the controls, Enter and Esc come back as idOK and idCancel
		if d, _, _ := pIsDialogMessage.Call(hwnd, uintptr(unsafe.Pointer(&m))); d != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// heldEnter is an Enter key that repeats because it is held down: it must not press the buttons of each screen that follows.
func heldEnter(m winMsg) bool {
	return m.Message == wmKeyDown && m.WParam == vkReturn && m.LParam&(1<<30) != 0 // bit 30: the key was already down
}

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	u := theWin
	switch msg {
	case wmApplyView:
		u.apply()
		return 0
	case wmProgressNudge:
		u.nudge()
		return 0
	case wmSetFocus: // the player came back from another window: Windows gives the window the keyboard, not the button that had it
		u.focusButton()
		return 0
	case wmHide:
		pKillTimer.Call(hwnd, progressTick)
		pShowWindow.Call(hwnd, swHide)
		return 0
	case wmPickFolder:
		u.mu.Lock()
		start := u.pickStart
		u.mu.Unlock()
		u.picked <- browseFolder(hwnd, start)
		return 0
	case wmTimer:
		u.spinStep()
		return 0
	case wmCommand:
		if wparam>>16&0xFFFF == bnClicked {
			u.command(int(wparam & 0xFFFF))
		}
		return 0
	case wmClose:
		u.closeView()
		return 0
	case wmPaint:
		u.paint(hwnd)
		return 0
	case wmDrawItem:
		u.drawButton(*(**drawItem)(unsafe.Pointer(&lparam)))
		return 1
	case wmCtlColorStat:
		if lparam == u.boxW { // a read-only text box asks as a label does; it sits on its panel
			pSetBkColor.Call(wparam, uintptr(colTrack))
			pSetTextColor.Call(wparam, uintptr(colText))
			return u.track
		}
		if lparam == u.bodyW && u.bodyScroll { // the scrolling body: opaque, so scrolled lines leave nothing behind
			pSetBkColor.Call(wparam, uintptr(colPage))
			pSetTextColor.Call(wparam, uintptr(colText))
			return u.page
		}
		pSetBkMode.Call(wparam, transparent)
		c := colText
		if lparam == u.titleW {
			c = colTitle
		}
		pSetTextColor.Call(wparam, uintptr(c))
		return u.page
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
	return r
}

// command acts on a click (or Space) on one of the view's buttons, Enter (the focused button) and Esc (as the X button).
func (u *winUI) command(id int) {
	if id == idOK {
		f, _, _ := pGetFocus.Call()
		r, _, _ := pGetDlgCtrlID.Call(f) // 0 for the text boxes: Enter there does nothing
		id = int(r)
		if f == u.hwnd { // the window itself (a progress view): Enter does nothing
			id = 0
		}
	}
	if id == idCancel {
		u.closeView()
		return
	}
	u.mu.Lock()
	progress := u.v.progress
	u.mu.Unlock()
	switch {
	case id == cancelBtnID && progress:
		u.mu.Lock()
		u.cancelled = true
		u.mu.Unlock()
	case id >= btnIDBase && !progress:
		u.answer(id - btnIDBase)
	case id == tickBtnID && !progress:
		u.mu.Lock()
		u.v.ticked = !u.v.ticked
		v := u.v
		u.mu.Unlock()
		withStr(tickText(v), func(p uintptr) { pSetWindowText.Call(u.tickW, p) })
		pInvalidateRect.Call(u.tickW, 0, 1)
	}
}

// closeView is the X button (and Esc): a question is answered "close" (-1), a progress bar is cancelled; the window stays for
// what follows.
func (u *winUI) closeView() {
	u.mu.Lock()
	progress := u.v.progress
	if progress {
		u.cancelled = true
	}
	u.mu.Unlock()
	if !progress {
		u.answer(-1)
	}
}

// answer hands the question its answer. While the view is being remade the buttons on screen are still the old question's:
// their clicks are dropped.
func (u *winUI) answer(i int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.v.rebuild {
		return
	}
	select {
	case u.result <- i:
	default:
	}
}

func rect(h uintptr) winRect {
	var r winRect
	pGetClientRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

// measure returns the width and height of text wrapped to width with the given font.
func (u *winUI) measure(text string, font uintptr, width int32) (w, h int32) {
	hdc, _, _ := pGetDC.Call(0)
	old, _, _ := pSelectObject.Call(hdc, font)
	r := winRect{0, 0, width, 0}
	withStr(text, func(p uintptr) {
		pDrawText.Call(hdc, p, ^uintptr(0), uintptr(unsafe.Pointer(&r)), dtCalcRect|dtWordBreak|dtNoPrefix|dtLeft)
	})
	pSelectObject.Call(hdc, old)
	pReleaseDC.Call(0, hdc)
	return r.Right - r.Left, r.Bottom - r.Top
}

// fitWide returns text with every word that is wider than the window broken into lines that fit, at a folder separator where it
// can (a long path has no spaces, so Windows cannot wrap it: it would be cut off at the right edge, and the window, sized from the
// measured height, would cut off the last lines too). Text that already fits is returned unchanged; nothing is dropped.
func (u *winUI) fitWide(text string, font uintptr, width int32) string {
	tw := func(s string) int32 { w, _ := u.measure(s, font, 1<<20); return w }
	lines := strings.Split(text, "\n")
	for li, line := range lines {
		if tw(line) <= width {
			continue
		}
		words := strings.Split(line, " ")
		var out strings.Builder // what is built so far; the current line ends it
		for wi, word := range words {
			sep := " "
			if wi == 0 {
				sep = ""
			}
			if tw(word) <= width {
				out.WriteString(sep + word)
				continue
			}
			// an over-wide word starts its own line (spaces before it, such as an indent, go with the line it would have shared)
			if prior := out.String(); strings.TrimSpace(prior) != "" {
				out.WriteString("\n")
			} else {
				out.Reset()
			}
			pieces := breakWide(word, width, tw)
			out.WriteString(strings.Join(pieces, "\n"))
		}
		lines[li] = out.String()
	}
	return strings.Join(lines, "\n")
}

// breakWide cuts one word into pieces that each fit width, after the last "\" or "/" in a piece when that leaves a piece of at
// least half the width, otherwise where the width runs out.
func breakWide(word string, width int32, tw func(string) int32) []string {
	var pieces []string
	rest := []rune(word)
	for len(rest) > 1 && tw(string(rest)) > width {
		lo, hi := 1, len(rest)-1 // the longest prefix that fits, at least one character
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if tw(string(rest[:mid])) <= width {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		cut := lo
		for k := lo - 1; k >= lo/2; k-- {
			if rest[k] == '\\' || rest[k] == '/' {
				cut = k + 1
				break
			}
		}
		pieces = append(pieces, string(rest[:cut]))
		rest = rest[cut:]
	}
	return append(pieces, string(rest))
}

func (u *winUI) sc(n int) int32 { return int32(float64(n) * u.scale) }

func (u *winUI) child(class, text string, style uint32, id int) uintptr {
	var h uintptr
	withStr(class, func(c uintptr) {
		withStr(text, func(tx uintptr) {
			h, _, _ = pCreateWindowEx.Call(0, c, tx, uintptr(style|wsChild|wsVisible), 0, 0, 10, 10, u.hwnd, uintptr(id), 0, 0)
		})
	})
	return h
}

// apply makes the controls for the current view and sizes and shows the window, inside the screen's work area (the taskbar
// left out). A view taller than that gets a scrolling body.
func (u *winUI) apply() {
	u.mu.Lock()
	v := u.v
	if !v.rebuild {
		u.mu.Unlock()
		u.nudge()
		return
	}
	u.v.rebuild = false
	u.mu.Unlock()

	sw, _, _ := pGetSystemMetrics.Call(smCxScreen)
	sh, _, _ := pGetSystemMetrics.Call(smCyScreen)
	wa := winRect{0, 0, int32(sw), int32(sh)} // the whole screen, if Windows cannot say
	pSystemParamsInfo.Call(spiWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	outer := func(clientH int32) winRect {
		r := winRect{0, 0, u.sc(clientW), clientH}
		pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), wsOverlapped|wsCaption|wsSysMenu, 0, 0)
		return r
	}
	h, bodyH := u.layout(v, 0)
	r := outer(h)
	if over := (r.Bottom - r.Top) - (wa.Bottom - wa.Top); over > 0 {
		h, _ = u.layout(v, max(bodyH-over, u.sc(60)))
		r = outer(h)
	}
	ow, oh := r.Right-r.Left, r.Bottom-r.Top
	left, top := wa.Left+(wa.Right-wa.Left-ow)/2, max(wa.Top+(wa.Bottom-wa.Top-oh)/3, wa.Top)
	pSetWindowPos.Call(u.hwnd, hwndTop, uintptr(left), uintptr(top), uintptr(ow), uintptr(oh), swpShowWindow)
	pInvalidateRect.Call(u.hwnd, 0, 1) // the band and the bar are painted, not controls
	pShowWindow.Call(u.hwnd, swShow)
	if steamInFront() { // Steam comes to the front when it is given the download, and Windows lets nobody else push in front of it
		pSetWindowPos.Call(u.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		pSetWindowPos.Call(u.hwnd, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}
	pSetForegroundWin.Call(u.hwnd)
	pSetFocus.Call(u.hwnd)
	u.focusButton()
}

// focusButton gives the keyboard to the view's safe button; on a progress view it stays with the window.
func (u *winUI) focusButton() {
	u.mu.Lock()
	i := focusIndex(u.v)
	u.mu.Unlock()
	if i >= 0 && i < len(u.btnW) {
		pSetFocus.Call(u.btnW[i])
	}
}

// focusIndex is the button Enter presses when a view appears: the last option, the safe one (Cancel, Close, Keep it), and on a
// progress view none (-1), so Enter does not cancel a wait.
func focusIndex(v view) int {
	if v.progress {
		return -1
	}
	return len(v.buttons) - 1
}

// layout makes the view's controls (the old ones go) and returns the inside height they need and the body's height. bodyMax > 0
// caps the body: a body taller than that becomes a read-only text box that scrolls, in the body's colours.
func (u *winUI) layout(v view, bodyMax int32) (height, bodyH int32) {
	for _, h := range append([]uintptr{u.tipW, u.titleW, u.bodyW, u.tickW, u.boxW, u.afterW}, u.btnW...) {
		if h != 0 {
			pDestroyWindow.Call(h)
		}
	}
	u.tipW, u.titleW, u.bodyW, u.tickW, u.boxW, u.afterW, u.btnW, u.barOn, u.boxOn, u.bodyScroll = 0, 0, 0, 0, 0, 0, nil, false, false, false
	pKillTimer.Call(u.hwnd, progressTick)

	margin, innerW := u.sc(26), u.sc(clientW)-2*u.sc(26)
	y := u.headerH() + u.sc(20)

	var th int32
	u.titleW, th = u.label(v.title, u.fontTitle, margin, y, innerW)
	y += th + u.sc(12)

	body := u.fitWide(v.body, u.fontBody, innerW)
	if _, bodyH = u.measure(body, u.fontBody, innerW); bodyMax > 0 && bodyH > bodyMax {
		bodyH, u.bodyScroll = bodyMax, true
		u.bodyW = u.child("EDIT", strings.ReplaceAll(body, "\n", "\r\n"), esMultiline|esReadOnly|wsVScroll|wsTabStop, 0)
		pSendMessage.Call(u.bodyW, wmSetFont, u.fontBody, 1)
		withStr("DarkMode_Explorer", func(p uintptr) { pSetWindowTheme.Call(u.bodyW, p, 0) }) // a dark scroll bar where Windows has one
		pMoveWindow.Call(u.bodyW, uintptr(margin), uintptr(y), uintptr(innerW), uintptr(bodyH), 1)
	} else {
		u.bodyW, _ = u.label(body, u.fontBody, margin, y, innerW)
	}
	y += bodyH

	// The text box: the folder on a panel (paint draws it), its button at the right of the same row, and the text under the row.
	// The folder can be selected and copied, not typed over. A folder wider than the box scrolls with the arrow keys.
	boxBtn, boxBtnW := -1, uintptr(0)
	if v.box != "" && !v.progress {
		boxBtn = v.boxBtn
		y += u.sc(8)
		rowH, pad := u.sc(32), u.sc(10)
		w, _ := u.measure(v.buttons[boxBtn], u.fontButton, innerW)
		bw := w + u.sc(32)
		boxBtnW = u.child("BUTTON", v.buttons[boxBtn], bsOwnerDraw|wsTabStop, btnIDBase+boxBtn)
		pMoveWindow.Call(boxBtnW, uintptr(margin+innerW-bw), uintptr(y), uintptr(bw), uintptr(rowH), 1)
		u.box, u.boxOn = winRect{margin, y, margin + innerW - bw - u.sc(8), y + rowH}, true
		_, lh := u.measure("Ag", u.fontBody, innerW)
		u.boxW = u.child("EDIT", v.box, esAutoHScroll|esReadOnly|wsTabStop, 0)
		pSendMessage.Call(u.boxW, wmSetFont, u.fontBody, 1)
		pMoveWindow.Call(u.boxW, uintptr(u.box.Left+pad), uintptr(y+(rowH-lh)/2), uintptr(u.box.Right-u.box.Left-2*pad), uintptr(lh), 1)
		y += rowH
		if v.after != "" {
			y += u.sc(10)
			var ah int32
			u.afterW, ah = u.label(u.fitWide(v.after, u.fontBody, innerW), u.fontBody, margin, y, innerW)
			y += ah
		}
	}
	y += u.sc(18)

	if v.tick != "" && !v.progress {
		u.tickW = u.child("BUTTON", tickText(v), bsOwnerDraw|wsTabStop, tickBtnID) // drawn by drawTick
		pMoveWindow.Call(u.tickW, uintptr(margin), uintptr(y), uintptr(innerW), uintptr(u.sc(26)), 1)
		y += u.sc(26) + u.sc(16)
	}

	labels := v.buttons
	if v.progress {
		h := u.sc(14)
		u.spin = v.total <= 0
		if u.spin { // the spinning wheel (spinner) needs more room than a bar
			h = u.sc(36)
		}
		u.bar, u.barOn, u.barPos = winRect{margin, y, margin + innerW, y + h}, true, 0
		u.setBar(v)
		pSetTimer.Call(u.hwnd, progressTick, spinStepMs, 0)
		y += h + u.sc(20)
		labels = []string{"Cancel"}
	}

	// Buttons: side by side when they are few and short, otherwise one under the other, full width. btnW[i] is option i's button.
	u.btnW = make([]uintptr, len(labels))
	var row []int // the options of the button row: all but the text box's own button
	for i := range labels {
		if i == boxBtn {
			u.btnW[i] = boxBtnW
		} else {
			row = append(row, i)
		}
	}
	stack := len(row) > 2
	for _, i := range row {
		if len(labels[i]) > stackLabelLen {
			stack = true
		}
	}
	bhgt := u.sc(32)
	button := func(i int, x, y, w int32) {
		id := btnIDBase + i
		if v.progress {
			id = cancelBtnID
		}
		u.btnW[i] = u.child("BUTTON", labels[i], bsOwnerDraw|wsTabStop, id) // drawn by drawButton
		pMoveWindow.Call(u.btnW[i], uintptr(x), uintptr(y), uintptr(w), uintptr(bhgt), 1)
	}
	if stack {
		for _, i := range row {
			button(i, margin, y, innerW)
			y += bhgt + u.sc(8)
		}
	} else {
		// right-aligned, made left to right so Tab goes left to right
		widths := make([]int32, len(row))
		x := margin + innerW + u.sc(10)
		for k, i := range row {
			w, _ := u.measure(labels[i], u.fontButton, innerW)
			widths[k] = max(w+u.sc(44), u.sc(minButtonW))
			x -= widths[k] + u.sc(10)
		}
		for k, i := range row {
			button(i, x, y, widths[k])
			x += widths[k] + u.sc(10)
		}
		y += bhgt + u.sc(8)
	}
	y += u.sc(14)
	if !v.progress {
		u.addTips(v.hints, innerW)
	}
	return y, bodyH
}

// label makes a text label at x, y, wrapped to width w, and returns it and its height.
func (u *winUI) label(text string, font uintptr, x, y, w int32) (uintptr, int32) {
	h := u.child("STATIC", text, ssLeft|ssNoPrefix, 0)
	pSendMessage.Call(h, wmSetFont, font, 1)
	_, th := u.measure(text, font, w)
	pMoveWindow.Call(h, uintptr(x), uintptr(y), uintptr(w), uintptr(th), 1)
	return h, th
}

// Mouse-overs: one Windows tooltip window per view, a tool per button that has a hint. The tooltip watches the button's mouse
// messages itself (TTF_SUBCLASS), wraps at the text width, and stays up long enough to read.
var (
	comctl32            = syscall.NewLazyDLL("comctl32.dll")
	pInitCommonControls = comctl32.NewProc("InitCommonControlsEx")
)

type toolInfo struct { // TOOLINFOW without its last, newer field: the size every version of the control accepts
	Size   uint32
	Flags  uint32
	Hwnd   uintptr
	ID     uintptr
	Rect   winRect
	Inst   uintptr
	Text   *uint16
	LParam uintptr
}

const (
	wsPopup         = 0x80000000
	ttsAlwaysTip    = 0x01
	ttsNoPrefix     = 0x02
	ttfIDIsHwnd     = 0x0001
	ttfSubclass     = 0x0010
	ttmSetDelayTime = 0x0403
	ttmSetMaxWidth  = 0x0418
	ttmAddTool      = 0x0432
	ttdtAutoPop     = 2
	iccBarClasses   = 0x0004
)

func (u *winUI) addTips(hints []string, width int32) {
	has := false
	for i, h := range hints {
		has = has || (h != "" && i < len(u.btnW))
	}
	if !has {
		return
	}
	icc := struct{ Size, ICC uint32 }{8, iccBarClasses} // registers the tooltip class
	pInitCommonControls.Call(uintptr(unsafe.Pointer(&icc)))
	withStr("tooltips_class32", func(c uintptr) {
		u.tipW, _, _ = pCreateWindowEx.Call(0, c, 0, wsPopup|ttsAlwaysTip|ttsNoPrefix, 0, 0, 0, 0, u.hwnd, 0, 0, 0)
	})
	if u.tipW == 0 {
		return
	}
	pSendMessage.Call(u.tipW, ttmSetMaxWidth, 0, uintptr(width))
	pSendMessage.Call(u.tipW, ttmSetDelayTime, ttdtAutoPop, 20000)
	for i, h := range hints {
		if h == "" || i >= len(u.btnW) {
			continue
		}
		text := utf16(h)
		ti := toolInfo{Flags: ttfIDIsHwnd | ttfSubclass, Hwnd: u.hwnd, ID: u.btnW[i], Text: text}
		ti.Size = uint32(unsafe.Sizeof(ti))
		pSendMessage.Call(u.tipW, ttmAddTool, 0, uintptr(unsafe.Pointer(&ti)))
		runtime.KeepAlive(text)
	}
}

func (u *winUI) setBar(v view) {
	if u.barOn && v.total > 0 {
		u.moveBar(int(v.done * 1000 / v.total))
	}
}

// moveBar sets the bar to pos of 1000 and has it drawn again.
func (u *winUI) moveBar(pos int) {
	u.barPos = pos
	pInvalidateRect.Call(u.hwnd, uintptr(unsafe.Pointer(&u.bar)), 0)
}

// nudge updates the text and the bar of a progress view without remaking the controls.
func (u *winUI) nudge() {
	u.mu.Lock()
	v := u.v
	u.mu.Unlock()
	if !v.progress || u.bodyW == 0 {
		return
	}
	body := v.body
	if u.bodyScroll {
		body = strings.ReplaceAll(body, "\n", "\r\n") // a text box's line break
	}
	withStr(body, func(p uintptr) { pSetWindowText.Call(u.bodyW, p) })
	u.setBar(v)
}

// spinStep is the wheel's timer step: on a wait whose length is not known (a wait for Steam) it turns the wheel one dot on, so
// the player sees something is alive.
func (u *winUI) spinStep() {
	if !u.barOn || !u.spin {
		return
	}
	u.spinDot = (u.spinDot + 1) % spinDots
	u.moveBar((u.spinDot*1000 + spinDots - 1) / spinDots) // rounded up, so the spinner's barPos*spinDots/1000 gives back spinDot
}

func (u *winUI) post(msg uintptr) { pPostMessage.Call(u.hwnd, msg, 0, 0) }

// Choose shows the question and waits for the click. A closed window answers -1.
func (u *winUI) Choose(c choice) int {
	if err := u.start(); err != nil {
		return 0
	}
	u.setQuestion(c)
	u.post(wmApplyView)
	i := <-u.result
	u.mu.Lock()
	if u.v.tick != "" {
		*c.Ticked = u.v.ticked
	}
	u.mu.Unlock()
	return i
}

// setQuestion puts the question's view in place, to be made by the window thread.
func (u *winUI) setQuestion(c choice) {
	u.mu.Lock()
	defer u.mu.Unlock()
	select { // an answer left over from an earlier view (a click as it went) must not answer this one
	case <-u.result:
	default:
	}
	u.v = view{title: c.Title, body: c.Text, buttons: c.Options, hints: c.Hints, box: c.Box, boxBtn: c.BoxOption, after: c.After, rebuild: true}
	if c.Tick != "" && c.Ticked != nil {
		u.v.tick, u.v.ticked = c.Tick, *c.Ticked
	}
	u.cancelled = false
}

// PickFolder shows Windows' own folder picker over the window and returns the folder picked ("" = none).
func (u *winUI) PickFolder(start string) string {
	if err := u.start(); err != nil {
		return ""
	}
	u.mu.Lock()
	u.pickStart = start
	u.mu.Unlock()
	u.post(wmPickFolder)
	return <-u.picked
}

// pickTitle is the folder picker's title.
const pickTitle = "Pick Where The Isle Legacy Goes"

var (
	clsidFileOpenDialog = comGUID{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpenDialog   = comGUID{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidShellItem        = comGUID{0x43826D1E, 0xE718, 0x42EE, [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

// browseFolder runs Windows' folder picker on the window's own thread and returns the folder picked ("" = cancelled, or not a
// folder on a drive). It is the Explorer one (IFileOpenDialog), because it opens inside start with the address at the top: the older
// tree picker only selects start, far down a tree that opens scrolled to its top.
func browseFolder(owner uintptr, start string) string {
	const (
		fosPickFolders     = 0x20
		fosForceFileSystem = 0x40
		sigdnFileSysPath   = 0x80058000
	)
	ole32.NewProc("CoInitializeEx").Call(0, 2) // COINIT_APARTMENTTHREADED; a second call on the thread changes nothing
	var dlg uintptr
	r, _, _ := ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1, /* CLSCTX_INPROC_SERVER */
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&dlg)))
	if int32(r) < 0 || dlg == 0 {
		return ""
	}
	defer vcall(dlg, 2) // Release
	var opts uint32
	vcall(dlg, 10, uintptr(unsafe.Pointer(&opts)))                 // GetOptions
	vcall(dlg, 9, uintptr(opts|fosPickFolders|fosForceFileSystem)) // SetOptions
	withStr(pickTitle, func(t uintptr) { vcall(dlg, 17, t) })      // SetTitle
	var at uintptr
	withStr(start, func(f uintptr) {
		shell32.NewProc("SHCreateItemFromParsingName").Call(f, 0, uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&at)))
	})
	if at != 0 { // a start that is gone: the picker opens where Windows last had it
		vcall(dlg, 12, at) // SetFolder
		vcall(at, 2)
	}
	if int32(vcall(dlg, 3, owner)) < 0 { // Show: closed without a pick
		return ""
	}
	var item, name uintptr
	if vcall(dlg, 20, uintptr(unsafe.Pointer(&item))); item == 0 { // GetResult
		return ""
	}
	defer vcall(item, 2)
	if vcall(item, 5, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))); name == 0 { // IShellItem.GetDisplayName
		return ""
	}
	defer ole32.NewProc("CoTaskMemFree").Call(name)
	text := *(*unsafe.Pointer)(unsafe.Pointer(&name)) // as vcall reads a pointer Windows owns
	n := 0
	for *(*uint16)(unsafe.Add(text, 2*n)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(text), n))
}

// tickText is the tick box's window text: what a screen reader says, with its state (drawTick paints the label and the box).
func tickText(v view) string {
	if v.ticked {
		return v.tick + " (ticked)"
	}
	return v.tick + " (not ticked)"
}

// Progress shows (or updates) a bar and returns whether the player has cancelled.
func (u *winUI) Progress(title, line string, done, total int64) bool {
	if err := u.start(); err != nil {
		return false
	}
	msg, c := u.setProgress(title, line, done, total)
	if msg != 0 {
		u.post(msg)
	}
	return c
}

// setProgress puts the bar's view in place and returns the message the window thread needs (0 = none) and whether the player has
// cancelled. A Cancel holds until the next question (Choose resets it): a wait that changes its title, or a wheel that turns into
// a bar, is still the wait the player cancelled.
func (u *winUI) setProgress(title, line string, done, total int64) (msg uintptr, cancelled bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	was := u.v
	rebuild := !was.progress || was.title != title || (was.total > 0) != (total > 0) // a bar and the wheel need different room
	u.v = view{title: title, body: line, progress: true, done: done, total: total, rebuild: rebuild || was.rebuild}
	if !was.progress {
		u.cancelled = false
	}
	switch {
	case rebuild:
		msg = wmApplyView
	case (was.body != line || was.done != done || was.total != total) && (done == total || time.Since(u.lastNudge) > 60*time.Millisecond):
		u.lastNudge = time.Now() // a bar needs a redraw a few times a second, not once per chunk of a download
		msg = wmProgressNudge
	}
	return msg, u.cancelled
}

// Close hides the window (the next question or bar shows it again).
func (u *winUI) Close() {
	if u.hwnd == 0 {
		return
	}
	u.mu.Lock()
	u.v = view{}
	u.mu.Unlock()
	u.post(wmHide)
	time.Sleep(20 * time.Millisecond)
}

var _ ui = (*winUI)(nil)
