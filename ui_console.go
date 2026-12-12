package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// consoleUI is the setup's front end for a console window: the same questions as numbered buttons, and progress
// as lines. It is what runs over SSH, in a terminal, or when a window cannot be made.
type consoleUI struct {
	in       *bufio.Reader
	last     map[string]int64 // per bar title the 5 % step last printed (+1), per wait line 1 once printed
	lastDone map[string]int64 // per bar title the last done: a smaller one is a new bar
}

func newConsoleUI() *consoleUI {
	return &consoleUI{in: bufio.NewReader(os.Stdin), last: map[string]int64{}, lastDone: map[string]int64{}}
}

func (u *consoleUI) Choose(c choice) int {
	clear(u.last) // the bars after a question are new ones, even with an earlier bar's title
	clear(u.lastDone)
	say("\n== " + c.Title + " ==\n" + c.plain())
	for i, o := range c.Options {
		say(fmt.Sprintf("  [%d] %s", i+1, o))
		if i < len(c.Hints) && c.Hints[i] != "" { // the window's mouse-over
			say("      " + c.Hints[i])
		}
	}
	tick := func() {
		state := "not ticked"
		if *c.Ticked {
			state = "ticked"
		}
		say(fmt.Sprintf("  [t] %s: %s (t switches it)", c.Tick, state))
	}
	if c.Tick != "" && c.Ticked != nil {
		tick()
	}
	for {
		fmt.Print("> ")
		s, err := u.in.ReadString('\n')
		if c.Tick != "" && c.Ticked != nil && strings.EqualFold(strings.TrimSpace(s), "t") {
			*c.Ticked = !*c.Ticked
			tick()
			continue
		}
		var n int
		if _, e := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); e == nil && n >= 1 && n <= len(c.Options) {
			return n - 1
		}
		if err != nil {
			return -1 // nobody is answering: every caller treats this as the last button (Cancel / Close)
		}
		// anything else, an empty line too, asks again: an option is only ever the one typed
	}
}

// PickFolder is the window's folder picker as a typed line.
func (u *consoleUI) PickFolder(start string) string {
	say("Type the folder The Isle Legacy should go in and press Enter (just Enter = no change). Now: " + start)
	fmt.Print("> ")
	s, _ := u.in.ReadString('\n')
	return strings.Trim(strings.TrimSpace(s), `"`)
}

func (u *consoleUI) Progress(title, line string, done, total int64) bool {
	if total > 0 {
		if done < u.lastDone[title] { // a second bar with the same title starts its steps again
			delete(u.last, title)
		}
		u.lastDone[title] = done
		pct := done * 20 / total // a line at every 5 %, whichever file is being copied
		if u.last[title] == pct+1 {
			return false
		}
		u.last[title] = pct + 1
		say(fmt.Sprintf("%s: %s  %d%%", title, line, done*100/total))
		return false
	}
	key := title + "|" + line // a wait of unknown length: each new line once
	if u.last[key] == 0 {
		u.last[key] = 1
		say(title + ": " + line)
	}
	return false
}

func (u *consoleUI) Close() {}

var _ ui = (*consoleUI)(nil)
