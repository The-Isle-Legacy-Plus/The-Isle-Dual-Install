package main

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func consoleWith(typed string) *consoleUI {
	return &consoleUI{in: bufio.NewReader(strings.NewReader(typed)), last: map[string]int64{}, lastDone: map[string]int64{}}
}

// An empty line in the terminal is not an answer: on the uninstall screen option 1 is "Delete it".
func TestConsoleEmptyEnterIsNotDelete(t *testing.T) {
	c := choice{Title: "Remove Legacy", Options: []string{"Delete it", "Keep it"}}
	if got := consoleWith("\n  \n2\n").Choose(c); got != 1 {
		t.Errorf("empty lines then 2: got option %d, want 1", got)
	}
	if got := consoleWith("\n").Choose(c); got != -1 {
		t.Errorf("an empty line, then nothing more: got option %d, want -1 (Close)", got)
	}
	if got := consoleWith("1\n").Choose(c); got != 0 {
		t.Errorf("1 typed: got option %d, want 0", got)
	}
}

// A copy reports every file; the terminal gets a line per 5 %, not a line per file.
func TestConsoleProgressLinePerFivePercent(t *testing.T) {
	u := consoleWith("")
	for i := int64(0); i <= 1000; i++ {
		u.Progress("Copying Legacy", "file"+strings.Repeat("x", int(i%7)), i, 1000)
	}
	if n := u.last["Copying Legacy"]; n != 21 {
		t.Errorf("last step %d, want 21 (100 %%)", n)
	}
	if len(u.last) != 1 {
		t.Errorf("%d progress keys, want 1 (one per title): %v", len(u.last), u.last)
	}
}

// printed returns what f writes to standard output.
func printed(t *testing.T, f func()) string {
	tmp, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	old := os.Stdout
	os.Stdout = tmp
	f()
	os.Stdout = old
	b, _ := os.ReadFile(tmp.Name())
	return string(b)
}

// A second bar with an earlier bar's title still shows its 100 % line: after a question, and when its count starts again.
func TestConsoleSecondBarSameTitleShowsItsEnd(t *testing.T) {
	u := consoleWith("1\n")
	full := func() {
		for i := int64(0); i <= 10; i++ {
			u.Progress("Copying", "file", i, 10)
		}
	}
	full()
	if out := printed(t, func() { u.Progress("Copying", "mods", 3, 3) }); !strings.Contains(out, "100%") {
		t.Errorf("a smaller second bar's end was dropped: %q", out)
	}
	full()
	u.Choose(choice{Title: "Next", Options: []string{"Go"}})
	if out := printed(t, func() { u.Progress("Copying", "file", 10, 10) }); !strings.Contains(out, "100%") {
		t.Errorf("a bar after a question lost its end: %q", out)
	}
}
