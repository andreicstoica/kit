package parity

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// places is a fixture with one worktree and a fake of every program that can open it.
func places(t *testing.T) (fixture, string) {
	t.Helper()
	f := repo(t)
	name := wt + "place"
	f.shared(t, name)
	f.use(t, "rex")
	f.use(t, "herdr")
	for _, p := range []string{"open", "osascript", "code", "cursor", "zed"} {
		f.write(t, "bin/"+p, "#!/bin/sh\necho \""+p+" $*\" >> \"$HOME/calls\"\n", 0o755)
	}
	return f, name
}

// Kit's own command differs between the two: bkit's log viewer waits without a flag.
var ownCommand = regexp.MustCompile(`'[^'\n]*/b?kit[^/'\n]*' log '([^'\n]*)'( --wait)?`)

func (f fixture) plain(s string) string {
	s = ownCommand.ReplaceAllString(strings.ReplaceAll(s, f.dir, "DIR"), "KIT log '$1'")
	return strings.ReplaceAll(s, "bkit ", "kit ")
}

// calls is what the fake programs were asked to change, in order.
func (f fixture) calls(t *testing.T) string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(f.dir, "home/calls"))
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" && l != "rex ls" && !strings.HasPrefix(l, "rex snapshot") {
			out = append(out, l)
		}
	}
	return f.plain(strings.Join(out, "\n"))
}

func (f fixture) has(path string) string {
	data, _ := os.ReadFile(filepath.Join(f.dir, path))
	return string(data)
}

// editorsLast moves the editors to the end: they run on their own, so when they write varies.
func editorsLast(calls string) string {
	var rest, editors []string
	for _, l := range strings.Split(calls, "\n") {
		if word, _, _ := strings.Cut(l, " "); word == "code" || word == "cursor" || word == "zed" {
			editors = append(editors, l)
		} else {
			rest = append(rest, l)
		}
	}
	return strings.Join(append(rest, editors...), "\n")
}

// both runs the same commands with Go Kit and with bkit, each in its own fixture, and compares what
// they print, what they ask of the other programs and what they record. Returns bkit's side.
func both(t *testing.T, commands func(name string) [][]string) (fixture, string) {
	t.Helper()
	var sides [2]fixture
	var said [2]string
	var name string
	for i := range sides {
		f, n := places(t)
		sides[i], name = f, n
		bin := f.bkit
		if i == 0 {
			bin = f.kit
		}
		for _, args := range commands(n) {
			r := f.run(t, bin, "root", args...)
			said[i] += strings.Join(args, " ") + "\n" + normalize(f.plain(r.out)) + "\n"
			if r.code != 0 {
				t.Fatalf("%s %v: exit %d\n%s%s", filepath.Base(bin), args, r.code, r.out, r.err)
			}
		}
	}
	kit, bkit := sides[0], sides[1]
	for _, c := range []struct{ what, kit, bkit string }{
		{"output", said[0], said[1]},
		{"calls", editorsLast(kit.calls(t)), editorsLast(bkit.calls(t))},
		{"record", kit.plain(anySlot(kit.record(t, name))), bkit.plain(anySlot(bkit.record(t, name)))},
		{"Rex sessions", kit.has("home/rex.json"), bkit.has("home/rex.json")},
	} {
		if c.kit != c.bkit {
			t.Errorf("%s differs\n--- kit\n%s\n--- bkit\n%s", c.what, c.kit, c.bkit)
		}
	}
	return bkit, name
}

func TestOpenRexCreatesKitCommandTabsAndReuses(t *testing.T) {
	t.Parallel()
	f, name := both(t, func(name string) [][]string {
		return [][]string{
			{"open", name, "--rex"},
			{"open", name, "--rex"},
			{"focus", name, "--no-attach", "--layout", "detailed"},
			{"open", "master", "--rex"},
			// Go Kit forgets the layout when none is named; see TestReopeningKeepsTheLayout.
			{"focus", name, "--editor", "code", "--layout", "detailed"},
		}
	})
	record := f.record(t, name)
	mustContain(t, record, `rex_session_id = "session:`+name+`"`)
	mustContain(t, f.read(t, "state/config.toml"), `rex_master_session_id = "session:master"`)
	if n := strings.Count(f.calls(t), "rex create "+name+` ""`); n != 1 {
		t.Errorf("created %d times\n%s", n, f.calls(t))
	}
	mustContain(t, f.calls(t), `rex tab session:`+name+` "celery"`)
}

func TestCloseRexKillsOnlyTheSavedSession(t *testing.T) {
	t.Parallel()
	f, name := both(t, func(name string) [][]string {
		return [][]string{{"open", name, "--rex"}, {"open", "master", "--rex"}, {"close", name}, {"close", "master", "--backend", "rex"}, {"close", name}}
	})
	if got := f.has("home/rex.json"); got != `{"sessions":[]}` {
		t.Error(got)
	}
	if strings.Contains(f.record(t, name), "rex_") || strings.Contains(f.read(t, "state/config.toml"), "rex_master") {
		t.Error(f.read(t, "state/config.toml"))
	}
}

func TestOpenSimpleRexLayout(t *testing.T) {
	t.Parallel()
	f, _ := both(t, func(name string) [][]string {
		return [][]string{{"open", name, "--rex", "--layout", "simple"}, {"open", name, "--rex", "--layout", "simple"}}
	})
	mustContain(t, f.calls(t), "rex simple")
}

// refused runs a command that must fail and say why.
func (f fixture) refused(t *testing.T, why string, args ...string) {
	t.Helper()
	r := f.run(t, f.bkit, "root", args...)
	if r.code == 0 || !strings.Contains(r.out+r.err, why) {
		t.Errorf("%v: exit %d, without %q\n%s%s", args, r.code, why, r.out, r.err)
	}
}

func (f fixture) didNot(t *testing.T, what ...string) {
	t.Helper()
	calls := f.calls(t)
	for _, w := range what {
		if strings.Contains(calls, w) {
			t.Errorf("it ran %q:\n%s", w, calls)
		}
	}
}

func TestOpenRexRejectsLabelCollisionWithoutAdopting(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	theirs := `{"sessions":[{"session_id":"session:theirs","label":"` + name + `","windows":[]}]}`
	f.write(t, "home/rex.json", theirs, 0o600)
	f.refused(t, "unrelated session", "open", name, "--rex")
	// Without a mapping, closing never falls back to the label.
	f.ok(t, f.bkit, "close", name)
	f.didNot(t, "rex create", "rex tab", "rex kill")
	if f.has("home/rex.json") != theirs || strings.Contains(f.record(t, name), "rex_session_id") {
		t.Error("the session was adopted or changed")
	}
}

func TestOpenRexRejectsBadInputBeforeTheCLI(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.refused(t, "unknown terminal layout", "open", name, "--rex", "--layout", "nope")
	config := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", "nonsense [", 0o600)
	f.refused(t, "parse", "open", name, "--rex")
	f.refused(t, "parse", "close", name)
	f.write(t, "state/config.toml", config, 0o600)
	f.didNot(t, "rex")
}

func TestOpenRexCreationIsRetryable(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "home/rex-fail-create", "", 0o600)
	f.refused(t, "injected create failure", "open", name, "--rex")
	if strings.Contains(f.record(t, name), "rex_session_id") {
		t.Error("it recorded a session that does not exist")
	}
	if err := os.Remove(filepath.Join(f.dir, "home/rex-fail-create")); err != nil {
		t.Fatal(err)
	}
	f.write(t, "home/rex-no-app", "", 0o600)
	// The session is kept when only showing it fails.
	f.refused(t, "open the Rex app", "open", name, "--rex")
	mustContain(t, f.record(t, name), "rex_session_id")
}

func TestConcurrentRexOpensCreateOneSession(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "home/rex-slow-create", "", 0o600)
	var done sync.WaitGroup
	for range 2 {
		done.Add(1)
		go func() {
			defer done.Done()
			if r := f.run(t, f.bkit, "root", "open", name, "--rex"); r.code != 0 {
				t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
			}
		}()
	}
	done.Wait()
	if n := strings.Count(f.calls(t), "rex create "+name+` ""`); n != 1 {
		t.Errorf("created %d times\n%s", n, f.calls(t))
	}
}

func TestOpenRexAddsMissingTabsAndKeepsManualOnes(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"session:mine","label":"renamed","windows":[{"window_id":"w1","label":"agent's title"},{"window_id":"w2","label":"notes"}]}]}`, 0o600)
	f.set(t, name, "rex_session_id = \"session:mine\"\nrex_shell_window_id = \"w1\"")
	f.ok(t, f.bkit, "open", name, "--rex")
	mustContain(t, f.calls(t), `rex tab session:mine "logs"`)
	f.didNot(t, `rex tab session:mine ""`, "rex create", "rex kill")
	mustContain(t, f.has("home/rex.json"), "notes")
}

func TestCloseKeepsTheRecordUntilTheSessionIsGone(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.ok(t, f.bkit, "open", name, "--herdr")
	f.write(t, "home/rex-keep", "", 0o600)
	f.write(t, "home/herdr-keep", "", 0o600)
	f.refused(t, "still there", "close", name)
	mustContain(t, f.record(t, name), "rex_session_id")
	mustContain(t, f.record(t, name), "herdr_workspace_id")

	// Without Herdr its record goes, or it would block `wash` forever. Go Kit does the same.
	f.write(t, "bin/herdr-gone", "", 0o600)
	if err := os.Rename(filepath.Join(f.dir, "bin/herdr"), filepath.Join(f.dir, "bin/herdr-gone")); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "close", name, "--backend", "herdr")
	if strings.Contains(f.record(t, name), "herdr_workspace_id") {
		t.Error("it kept a record that nothing can clean")
	}
	mustContain(t, f.record(t, name), "rex_session_id")
}

func TestSessionsOfAnotherWorktreeAreLeftAlone(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	other := wt + "other"
	f.shared(t, other)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.set(t, other, `rex_session_id = "session:`+name+`"`)
	f.refused(t, "both record", "close", other)
	f.refused(t, "both record", "open", other, "--rex")
	f.refused(t, "both record", "close", name)
	f.didNot(t, "rex kill", "rex tab")
}

func TestCloseRexCleansImportedSessionsByCheckout(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	dir := filepath.Join(f.dir, "root", name)
	f.write(t, "state/rex-import.json", `{"workspaces":{"w1":"session:imported","w2":"session:else"},"checkouts":{"w1":"`+dir+`","w2":"/elsewhere"}}`, 0o600)
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"session:imported","label":"x","windows":[]},{"session_id":"session:else","label":"y","windows":[]}]}`, 0o600)
	f.ok(t, f.bkit, "close", name, "--backend", "rex")
	mustContain(t, f.calls(t), "rex kill session:imported")
	f.didNot(t, "rex kill session:else")
}

// A session outlives the folder, and can still be closed by its record.
func TestCloseWithoutTheFolder(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
	f.ok(t, f.bkit, "close", name)
	mustContain(t, f.calls(t), "rex kill session:"+name)
}

func TestOpenInEditors(t *testing.T) {
	t.Parallel()
	f, name := both(t, func(name string) [][]string {
		return [][]string{
			{"open", name, "-e", "zed"},
			{"open", name, "--editor", "VS Code"},
			{"swap", name, "-e", "cursor"},
			{"gtab", "master", "--editor", "code"},
		}
	})
	mustContain(t, f.calls(t), "zed DIR/root/"+name)
	mustContain(t, f.calls(t), "code DIR/root/liftoff-app-master")

	f.refused(t, "not on PATH", "open", name, "-e", "nothing")
	f.refused(t, "choose one open target", "open", name, "-e", "zed", "--rex")
	f.refused(t, "which worktree", "open", "--rex")
	f.refused(t, "choose one of", "focus", name, "--cursor", "--editor", "zed")
}

// An app that is installed without its command opens with `open -a`.
func TestOpenInAnAppBundle(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/Applications/Cursor.app"); err == nil {
		t.Skip("the real Cursor.app comes first")
	}
	f, name := both(t, func(name string) [][]string { return nil })
	if err := os.Remove(filepath.Join(f.dir, "bin/cursor")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "home/Applications/Cursor.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "open", name, "-e", "cursor")
	mustContain(t, f.calls(t), "open -a Cursor.app DIR/root/"+name)
}

func TestOpenHerdr(t *testing.T) {
	t.Parallel()
	f, name := both(t, func(name string) [][]string {
		return [][]string{
			{"focus", name, "--backend", "herdr", "--no-attach", "--layout", "detailed"},
			{"focus", name, "--backend", "herdr", "--no-attach"},
			{"open", name, "--herdr"},
			{"close", name, "--backend", "herdr"},
			{"close", name},
		}
	})
	mustContain(t, f.calls(t), "herdr workspace close")
	mustContain(t, f.calls(t), "herdr --session default")
	if strings.Contains(f.record(t, name), "herdr_workspace_id") {
		t.Error(f.record(t, name))
	}
}

func TestHerdrLabelsAloneProveNothing(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "home/herdr.json", `{"next":5,"workspaces":[{"workspace_id":"w1","label":"`+name+`"}],"tabs":[],"panes":[]}`, 0o600)
	f.refused(t, "does not belong", "focus", name, "--backend", "herdr", "--no-attach")
	f.ok(t, f.bkit, "close", name)
	// A record with a stale ID never permits closing the workspace that took the label.
	f.set(t, name, "space = \""+name+"\"\nherdr_workspace_id = \"gone\"")
	f.ok(t, f.bkit, "close", name)
	f.didNot(t, "herdr workspace close", "herdr workspace create", "herdr tab")
}

func TestSwapWorkspaceWritesTheGhosttyLayout(t *testing.T) {
	t.Parallel()
	for _, extra := range [][]string{nil, {"--detailed"}} {
		var scripts [2]string
		var name string
		f, _ := both(t, func(n string) [][]string {
			name = n
			return [][]string{append([]string{"swap", n, "--workspace"}, extra...)}
		})
		scripts[1] = f.plain(f.has("home/.config/gtab/" + name + ".applescript"))
		g, n := places(t)
		g.ok(t, g.kit, append([]string{"swap", n, "-w"}, extra...)...)
		scripts[0] = g.plain(g.has("home/.config/gtab/" + n + ".applescript"))
		if scripts[0] != scripts[1] || scripts[1] == "" {
			t.Errorf("scripts differ\n--- kit\n%s\n--- bkit\n%s", scripts[0], scripts[1])
		}
		mustContain(t, f.calls(t), "osascript DIR/home/.config/gtab/")
	}
}

func TestOpenScreen(t *testing.T) {
	f, name := places(t)
	s := f.open(t, "open", name)
	s.wait("where to open " + name)
	s.wait("Rex workspace")
	s.press("\x1b")
	s.end(0)
	f.didNot(t, "rex", "zed", "open")

	// Without a name, outside a worktree: pick one, then a place.
	s = f.open(t, "close")
	s.wait("pick a worktree")
	s.press("1")
	s.end(0)
	mustContain(t, s.text(), "closed managed terminal workspaces")
}

// After `design`, one key opens the new worktree in Rex with its simple layout.
func TestDesignOffersToOpen(t *testing.T) {
	f := repo(t)
	f.use(t, "rex")
	name := wt + "born"
	s := f.open(t, "design", name)
	s.wait("create a worktree")
	s.press("\r")
	s.wait("is ready")
	s.press("o")
	s.end(0)
	mustContain(t, s.text(), "opened "+name+" in Rex")
	mustContain(t, f.calls(t), "rex simple "+name)
}

// Go Kit puts editors first. Here terminal workspaces lead, and `$KIT_EDITOR` leads the editors.
func TestKitEditorLeadsTheEditors(t *testing.T) {
	f, name := places(t)
	f.use(t, "rex")
	f.write(t, "bin/myed", "#!/bin/sh\necho \"myed $*\" >> \"$HOME/calls\"\n", 0o755)
	f.env = append(f.env, "KIT_EDITOR=myed")
	s := f.open(t, "open", name)
	s.wait("open in Zed")
	text := s.text()
	rex, mine, zed := strings.Index(text, "Rex workspace"), strings.Index(text, "from $KIT_EDITOR"), strings.Index(text, "open in Zed")
	if rex < 0 || rex > mine || mine > zed {
		t.Errorf("want Rex, then $KIT_EDITOR, then Zed:\n%s", text)
	}
	s.press("/myed\r\r")
	s.end(0)
	mustContain(t, f.calls(t), "myed "+filepath.Join("DIR/root", name))
}

func TestWorkspaceBackendSelection(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	env := f.env
	herdr := func(bin string) {
		t.Helper()
		if r := f.run(t, bin, "root", "focus", name, "--no-attach", "--layout", "default"); r.code != 0 || !strings.Contains(r.out, "in Herdr") {
			t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
		}
	}
	f.env = append(env, "KIT_WORKSPACE_BACKEND=herdr")
	herdr(f.bkit)
	f.env = env
	// The name `kit-herdr` overrides a saved choice of Rex.
	config := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", strings.Replace(config, "[settings]\n", "[settings]\nworkspace_backend = \"rex\"\n", 1), 0o600)
	link := filepath.Join(f.dir, "bin/kit-herdr")
	if err := os.Symlink(f.bkit, link); err != nil {
		t.Fatal(err)
	}
	herdr(link)
	// A config that cannot be read never picks a backend.
	f.write(t, "state/config.toml", "nonsense [", 0o600)
	f.refused(t, "parse", "focus", name)
	f.write(t, "state/config.toml", strings.Replace(config, "[settings]\n", "[settings]\nworkspace_backend = \"typo\"\n", 1), 0o600)
	f.refused(t, "unknown workspace backend", "focus", "master")
	f.didNot(t, "rex")
}
