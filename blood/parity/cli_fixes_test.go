package parity

import (
	"os"
	"strings"
	"testing"

	"github.com/creack/pty"
)

// deaf is the fixture with a bkit whose screens fail at the first key press: the terminal is its
// standard input, but opened for writing only, so reading it is refused.
func (f fixture) deaf(t *testing.T) fixture {
	t.Helper()
	f.write(t, "bin/deaf", "#!/bin/sh\nexec '"+f.bkit+"' \"$@\" 0>/dev/tty\n", 0o755)
	f.bkit = f.dir + "/bin/deaf"
	return f
}

func TestBrokenScreenDoesNotClaimSuccess(t *testing.T) {
	name := wt + "deaf"
	f := services(t, map[string]int{name: spare(96)})
	// An API that never listens, so that the start is certainly unfinished.
	if err := os.Remove(f.dir + "/venv/bin/uvicorn"); err != nil {
		t.Fatal(err)
	}
	f.write(t, "venv/bin/uvicorn", "#!/bin/sh\necho $$ >> pids\nexec /bin/sleep 120\n", 0o755)

	s := f.deaf(t).open(t, "play", name, "--only", "api")
	s.wait("ctrl+c")
	s.press("x")
	s.end(1)
	if strings.Contains(s.text(), "is playing") {
		t.Errorf("claimed success:\n%s", s.text())
	}
	mustContain(t, s.text(), "bkit play "+name+" did not finish")

	// A screen with nothing to print still says that it failed.
	s = f.deaf(t).open(t)
	s.wait("what do you want to do?")
	s.press("x")
	s.end(1)
	mustContain(t, s.text(), "the terminal stopped working")
}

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
