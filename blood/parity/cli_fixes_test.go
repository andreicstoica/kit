package parity

import (
	"os"
	"testing"

	"github.com/creack/pty"
)

func TestSwapKeepsItsNameOnTheLayoutPage(t *testing.T) {
	if _, err := os.Stat("/Applications/Ghostty.app"); err != nil {
		t.Skip("Ghostty is only offered where it is installed")
	}
	f, name := places(t)
	s := f.open(t, "swap", name)
	s.wait("where to open " + name)
	s.press("/ghostty\r\r")
	s.wait("tab layout")
	// Only changed cells are drawn, so a new size is what brings the whole title again.
	if err := pty.Setsize(s.tty, &pty.Winsize{Rows: 31, Cols: 111}); err != nil {
		t.Fatal(err)
	}
	s.wait("bkit swap · tab layout for " + name)
	s.press("\x1b")
	s.end(0)
}

func TestNoSlotNamesBkit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	out := f.run(t, f.bkit, "root", "links", "unknown").out
	mustContain(t, out, "Run `bkit design` or `bkit play`")
}
