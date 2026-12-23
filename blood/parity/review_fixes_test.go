package parity

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// workspace writes Herdr's state: one workspace with one pane. An empty checkout is one that Herdr
// does not report.
func (f fixture) workspace(t *testing.T, id, label, checkout, cwd string) {
	t.Helper()
	f.write(t, "home/herdr.json", fmt.Sprintf(`{"next":9,"workspaces":[{"workspace_id":%q,"label":%q,"worktree":{"checkout_path":%q}}],"tabs":[],"panes":[{"pane_id":"p1","workspace_id":%q,"cwd":%q}]}`, id, label, checkout, id, cwd), 0o600)
}

func (f fixture) knob(t *testing.T, name string, on bool) {
	t.Helper()
	if on {
		f.write(t, "home/"+name, "", 0o600)
	} else if err := os.Remove(filepath.Join(f.dir, "home", name)); err != nil {
		t.Fatal(err)
	}
}

// hiding runs bkit where the given apps look as if they were not installed.
func (f fixture) hiding(t *testing.T, apps []string, args ...string) result {
	t.Helper()
	// ps is setuid, which a sandbox refuses to start.
	profile := `(version 1)(allow default)(allow process-exec (with no-sandbox) (literal "/bin/ps"))`
	for _, a := range apps {
		profile += fmt.Sprintf(`(deny file-read* (subpath "/Applications/%s"))`, a)
	}
	// Without the sandbox these tests would reach the real apps.
	for _, a := range apps {
		if r := f.run(t, "/usr/bin/sandbox-exec", "root", "-p", profile, "/bin/ls", "/Applications/"+a); r.code == 0 {
			t.Skipf("cannot hide %s", a)
		}
	}
	return f.run(t, "/usr/bin/sandbox-exec", "root", append([]string{"-p", profile, f.bkit}, args...)...)
}

func TestAnOldHerdrRecordNeedsProofToClose(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	dir := filepath.Join(f.dir, "root", name)
	f.set(t, name, `space = "`+name+`"`)
	f.workspace(t, "w99", "personal", "", dir+"/backend")
	f.refused(t, "nothing proves it", "close", name)
	f.refuses(t, name, "nothing proves it", "root/"+name)
	f.didNot(t, "herdr workspace close")
	mustContain(t, f.record(t, name), "space = ")

	// Herdr says that this one is another checkout's, so it is no reason to stop either.
	f.workspace(t, "w98", name, "/elsewhere", dir)
	f.ok(t, f.bkit, "close", name)
	f.didNot(t, "herdr workspace close")

	for _, c := range []struct{ label, checkout, cwd string }{{"x " + name, "", dir + "/backend"}, {"renamed", dir, "/"}} {
		f.set(t, name, `space = "`+name+`"`)
		f.workspace(t, "w1", c.label, c.checkout, c.cwd)
		f.ok(t, f.bkit, "close", name)
		if strings.Contains(f.has("home/herdr.json"), `"w1","label"`) || strings.Contains(f.record(t, name), "space = ") {
			t.Errorf("%+v was not closed: %s", c, f.has("home/herdr.json"))
		}
	}
}

func TestOpenHerdrNeedsARegisteredWorktree(t *testing.T) {
	t.Parallel()
	f, _ := places(t)
	name := wt + "unknown"
	f.loose(t, name)
	before := f.read(t, "state/config.toml")
	f.refused(t, "run `bkit adopt "+name+"` first", "focus", name, "--backend", "herdr", "--no-attach")
	if f.read(t, "state/config.toml") != before {
		t.Error("it wrote a record without a slot")
	}
	f.didNot(t, "herdr workspace create")
}

func TestWashDuringAnOpenLeavesNothing(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.knob(t, "herdr-slow-focus", true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.run(t, f.bkit, "root", "focus", name, "--backend", "herdr", "--no-attach")
	}()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(f.has("home/calls"), "focusing"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it never opened")
		}
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	<-done
	if strings.Contains(f.read(t, "state/config.toml"), name) || !strings.Contains(f.has("home/herdr.json"), `"workspaces":[]`) {
		t.Errorf("something came back\n%s\n%s", f.read(t, "state/config.toml"), f.has("home/herdr.json"))
	}
}

func TestOpenHerdrForAVanishedRecordClosesWhatItMade(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	config := f.read(t, "state/config.toml")
	without := strings.Replace(config, "[worktrees."+name+"]", "[worktrees."+wt+"other]", 1)
	f.write(t, "home/herdr-new-config", without, 0o600)
	f.refused(t, "no longer in the config", "focus", name, "--backend", "herdr", "--no-attach")
	mustContain(t, f.calls(t), "herdr workspace close")
	if f.read(t, "state/config.toml") != without || !strings.Contains(f.has("home/herdr.json"), `"workspaces":[]`) {
		t.Errorf("left behind\n%s\n%s", f.read(t, "state/config.toml"), f.has("home/herdr.json"))
	}
}

func TestAFailedHerdrOpenCanBeClosed(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.knob(t, "herdr-fail-focus", true)
	f.refused(t, "injected focus failure", "focus", name, "--backend", "herdr", "--no-attach")
	mustContain(t, f.record(t, name), "herdr_workspace_id")
	f.ok(t, f.bkit, "close", name)
	mustContain(t, f.has("home/herdr.json"), `"workspaces":[]`)
}

func TestCloseMasterInHerdr(t *testing.T) {
	t.Parallel()
	f, _ := both(t, func(string) [][]string {
		return [][]string{{"focus", "master", "--backend", "herdr", "--no-attach", "--layout", "default"}, {"close", "master", "--backend", "herdr"}}
	})
	mustContain(t, f.has("home/herdr.json"), `"workspaces":[]`)
	f.ok(t, f.bkit, "focus", "master", "--backend", "herdr", "--no-attach")
	f.ok(t, f.bkit, "close", "master")
	mustContain(t, f.has("home/herdr.json"), `"workspaces":[]`)

	// Someone's own workspace that is in master's folder just now.
	f.workspace(t, "w1", "personal", "", filepath.Join(f.dir, "root/liftoff-app-master/backend"))
	f.ok(t, f.bkit, "close", "master", "--backend", "herdr")
	mustContain(t, f.has("home/herdr.json"), "personal")

	// A stopped Herdr stops only those who use it.
	f.knob(t, "herdr-down", true)
	f.ok(t, f.bkit, "close", "master")
	f.refused(t, "herdr server", "close", "master", "--backend", "herdr")
}

func TestImportedSessionsGoWithTheirWorktree(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "bin/psql", "#!/bin/sh\nexit 0\n", 0o755)
	dir := filepath.Join(f.dir, "root", name)
	f.write(t, "state/rex-import.json", `{"workspaces":{"w1":"session:imp"},"checkouts":{"w1":"`+dir+`"}}`, 0o600)
	arrive := func() {
		t.Helper()
		f.write(t, "home/rex.json", `{"sessions":[{"session_id":"session:imp","label":"x","windows":[]},{"session_id":"session:else","label":"y","windows":[]}]}`, 0o600)
	}
	left := func(after string) {
		t.Helper()
		if s := f.has("home/rex.json"); strings.Contains(s, "session:imp") || !strings.Contains(s, "session:else") {
			t.Errorf("after %s: %s", after, s)
		}
	}
	arrive()
	f.ok(t, f.bkit, "close", name)
	left("close")
	arrive()
	f.ok(t, f.bkit, "wash", name, "--yes")
	left("wash")

	f.shared(t, name)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	arrive()
	mustContain(t, f.ok(t, f.bkit, "reconcile", "--yes"), "terminal session")
	left("reconcile")
}

func TestTheSimpleLayoutCanComeFromSettings(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.env = append(f.env, "KIT_WORKSPACE_LAYOUT=simple")
	f.ok(t, f.bkit, "open", name, "--rex")
	mustContain(t, f.calls(t), "rex simple "+name)
	f.didNot(t, "rex create")
}

func TestReopeningKeepsTheLayout(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "focus", name, "--no-attach", "--layout", "detailed")
	f.ok(t, f.bkit, "open", name, "--rex")
	mustContain(t, f.record(t, name), `rex_layout = "detailed"`)
	f.ok(t, f.bkit, "focus", name, "--backend", "herdr", "--no-attach", "--layout", "ai")
	f.ok(t, f.bkit, "focus", name, "--backend", "herdr", "--no-attach")
	mustContain(t, "\n"+f.record(t, name), "\nlayout = \"ai\"")
}

// The command that doctor and wash name must be one that goes on with the cleanup.
func TestUnfinishedCleanupsNameTheRightCommand(t *testing.T) {
	t.Parallel()
	f := repo(t)
	here := wt + "here"
	f.shared(t, here)
	f.set(t, here, "cleanup_pending = true\ncleanup = { drop_db = true }")
	add := "  [worktrees." + wt + "gone]\n    cleanup_pending = true\n"
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+add, 0o600)
	out := f.run(t, f.bkit, "root", "doctor").out
	mustContain(t, out, "kit wash "+here)
	mustContain(t, out, "bkit reconcile")
	if strings.Contains(out, "bkit wash "+wt) {
		t.Error(out)
	}
	f.refuses(t, here, "finish it with `kit wash "+here+"`", "root/"+here)
}

func TestWashSaysHowToGoOnWhenHerdrIsStopped(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "focus", name, "--backend", "herdr", "--no-attach")
	f.knob(t, "herdr-down", true)
	f.refuses(t, name, "start it with `herdr server`", "root/"+name)
	mustContain(t, f.record(t, name), "herdr_workspace_id")
	f.knob(t, "herdr-down", false)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	mustContain(t, f.has("home/herdr.json"), `"workspaces":[]`)
}

func TestWashWithoutRexInstalled(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	if err := os.Remove(filepath.Join(f.dir, "bin/rex")); err != nil {
		t.Fatal(err)
	}
	if r := f.hiding(t, []string{"Rex.app", "Rex Beta.app"}, "wash", name, "--yes"); r.code != 0 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	f.gone(t, name)
}

func TestLineupKnowsAReusedPID(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	other := exec.Command("/bin/sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	f.write(t, "run/alpha/celery.pid", strconv.Itoa(other.Process.Pid)+"\n", 0o644)
	for _, args := range [][]string{{"lineup"}, {"lineup", "--tree"}} {
		out := f.ok(t, f.bkit, args...)
		if strings.Contains(out, "celery") || strings.Contains(out, "1/5") {
			t.Errorf("%v takes a stranger for celery:\n%s", args, out)
		}
	}
}

func TestLineupShowsARealWorker(t *testing.T) {
	f := repo(t)
	name := wt + "worker"
	f.shared(t, name)
	f.ok(t, f.bkit, "play", name, "--only", "celery")
	out := f.ok(t, f.bkit, "lineup")
	mustContain(t, out, "1/5")
	mustContain(t, out, "celery: "+name+" (pid ")
	f.ok(t, f.bkit, "pause", name)
}

func TestLineupAsksForTheRecordedDatabase(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.set(t, "alpha", `database_name = "liftoff_custom"`)
	f.write(t, "bin/psql", "#!/bin/sh\necho liftoff_custom\n", 0o755)
	// Only psql is asked, so pg_dump does not matter.
	if err := os.Remove(filepath.Join(f.dir, "bin/pg_dump")); err != nil {
		t.Fatal(err)
	}
	out := normalize(f.ok(t, f.bkit, "lineup", "--tree"))
	mustContain(t, out, "● db liftoff_custom")
	mustContain(t, out, "◇ db shared from master")

	f.write(t, "bin/psql", "#!/bin/sh\nexit 2\n", 0o755)
	out = normalize(f.ok(t, f.bkit, "lineup", "--tree"))
	mustContain(t, out, "? db unknown")
	if strings.Contains(out, "shared from master") {
		t.Errorf("it guessed:\n%s", out)
	}
}

func TestLineupScreenForgetsADroppedDatabase(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/psql", "#!/bin/sh\necho liftoff_alpha\n", 0o755)
	s := f.open(t, "lineup", "--tree")
	s.wait("liftoff_alpha")
	f.write(t, "bin/psql", "#!/bin/sh\necho asked >> \"$HOME/psql\"\n", 0o755)
	s.press("r")
	for end := time.Now().Add(10 * time.Second); f.has("home/psql") == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it did not ask again")
		}
	}
	time.Sleep(500 * time.Millisecond)
	before := len(s.text())
	s.press("\x1b")
	s.end(0)
	// The tree that stays behind when the screen closes.
	left := s.text()[before:]
	mustContain(t, left, "shared from master")
	if strings.Contains(left, "liftoff_alpha") {
		t.Errorf("it still shows the dropped database:\n%s", left)
	}
}

func TestLineupAgentsTellsAll(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/rex", `#!/bin/sh
echo '{"sessions":[{"session_id":"rex-alpha","label":"alpha","windows":[],"detached_blocks":[{"program_status":{"records":[{"state":"done","app":"claude"}]}}]}]}'
`, 0o755)
	mustContain(t, normalize(f.ok(t, f.bkit, "lineup", "--agents")), "alpha │ (no tab) │ claude │ done")
	f.write(t, "bin/rex", "#!/bin/sh\necho '{\"error\":\"daemon crashed\"}'\n", 0o755)
	f.refused(t, "daemon crashed", "lineup", "--agents")
}

func TestDoctorAsksForHerdrOnlyWhenChosen(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	if err := os.Remove(filepath.Join(f.dir, "bin/herdr")); err != nil {
		t.Fatal(err)
	}
	if out := normalize(f.run(t, f.bkit, "root", "doctor").out); strings.Contains(out, "need Herdr") {
		t.Errorf("Rex is in use, yet:\n%s", out)
	}
	f.env = append(f.env, "KIT_WORKSPACE_BACKEND=herdr")
	mustContain(t, f.run(t, f.bkit, "root", "doctor").out, "need Herdr")
}

func TestDoctorSaysWhereGhosttyIs(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	app := filepath.Join(f.dir, "home/Applications/Ghostty.app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	mustContain(t, normalize(f.hiding(t, []string{"Ghostty.app"}, "doctor").out), "ghostty "+app)
}
