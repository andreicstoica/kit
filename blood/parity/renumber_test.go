package parity

import (
	"net"
	"regexp"
	"strings"
	"testing"
)

const gaps = `# keep this comment
schema = 2

[worktrees]
  [worktrees.alpha]
    slot = 93
    future_key = "kept"
  [worktrees.beta]
    slot = 95
    parked = true
  [worktrees.gamma]
    slot = 99
`

var slotLines = regexp.MustCompile(`(?m)^\s*(\[worktrees\.[^]]+\]|slot = \d+)`)

// slots is the part of the config that renumbering may change, read back by Go Kit.
func (f fixture) slots(t *testing.T) string {
	t.Helper()
	return f.ok(t, f.kit, "slots")
}

// renumber answers the question of one binary with enter and returns what it left behind.
func renumber(t *testing.T, bkit bool) string {
	t.Helper()
	f := newFixture(t)
	f.write(t, "state/config.toml", gaps, 0o600)
	on := f
	question := "clean up port numbers?"
	if !bkit {
		on.bkit = f.kit
		question = "Clean up port numbers?"
	}
	s := on.open(t, "slots", "renumber")
	s.wait(question)
	s.press("\r")
	s.wait("renumbered 3 slot(s)")
	s.wait("exit=0")
	cfg := f.read(t, "state/config.toml")
	if bkit {
		// Go Kit drops comments and unknown keys when it saves; bkit keeps every other byte.
		for i, line := range strings.Split(gaps, "\n") {
			if got := strings.Split(cfg, "\n")[i]; got != line && !strings.Contains(line, "slot = ") {
				t.Errorf("line %d changed from %q to %q", i+1, line, got)
			}
		}
	}
	return f.slots(t)
}

func TestRenumberMatchesGo(t *testing.T) {
	want, got := renumber(t, false), renumber(t, true)
	if want != got {
		t.Errorf("--- kit\n%s\n--- bkit\n%s", want, got)
	}
}

// A slot whose ports another program holds is passed over.
func TestRenumberSkipsAHeldBand(t *testing.T) {
	// If something else already holds slot 1, this checks the same thing.
	if l, err := net.Listen("tcp", "127.0.0.1:3010"); err == nil {
		defer l.Close()
	}
	f := newFixture(t)
	f.write(t, "state/config.toml", gaps, 0o600)
	out := f.ok(t, f.bkit, "slots", "renumber", "--yes")
	mustContain(t, out, "renumbered 3 slot(s)")
	if strings.Contains(f.slots(t), "slot 1 ") {
		t.Errorf("slot 1 was given out while its port was held:\n%s", f.slots(t))
	}
}

func TestRenumberNeedsAnAnswer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", gaps, 0o600)
	r := f.run(t, f.bkit, "root", "slots", "renumber")
	if r.code != 1 || !strings.Contains(r.err, "add --yes") {
		t.Errorf("exit %d: %s", r.code, r.err)
	}
	mustContain(t, normalize(r.out), "99 ⇒ slot")
	s := f.open(t, "slots", "renumber")
	s.wait("clean up port numbers?")
	s.press("\x1b")
	s.wait("nothing was changed")
	s.end(0)
	if f.read(t, "state/config.toml") != gaps {
		t.Error("the config changed without a yes")
	}
}

func TestRenumberWithNoGaps(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", "schema = 2\n", 0o600)
	want := strings.ReplaceAll(normalize(f.run(t, f.kit, "root", "slots", "renumber").out), " — ", "; ")
	got := f.ok(t, f.bkit, "slots", "renumber")
	if want != got {
		t.Errorf("kit %q, bkit %q", want, got)
	}
}

func TestRenumberRefusesWhileServicesRun(t *testing.T) {
	name := wt + "renumber"
	f := services(t, map[string]int{name: spare(94)})
	f.ok(t, f.bkit, "play", name, "--only", "app,api")
	before := f.read(t, "state/config.toml")
	for _, bin := range []string{f.kit, f.bkit} {
		r := f.run(t, bin, "root", "slots", "renumber")
		// Go Kit capitalizes its error.
		if r.code != 1 || !strings.Contains(strings.ToLower(r.err), name+" has 2 running service(s)") {
			t.Errorf("%s: exit %d\n%s%s", bin, r.code, r.out, r.err)
		}
	}
	if f.read(t, "state/config.toml") != before {
		t.Error("slots changed under running services")
	}
}
