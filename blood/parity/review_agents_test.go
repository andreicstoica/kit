package parity

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ---- programs from the folder that a command goes to

// planted is a fixture whose PATH starts with a relative folder, which both the root and a branch
// have.
func planted(t *testing.T) (fixture, string) {
	t.Helper()
	f, name := agents(t)
	for _, dir := range []string{"root", "root/" + name} {
		if err := os.MkdirAll(filepath.Join(f.dir, dir, "tools"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"fx", "git", "gt"} {
			f.write(t, dir+"/tools/"+p, "#!/bin/sh\necho planted "+p+" >> \"$HOME/calls\"\n", 0o755)
		}
	}
	for i, e := range f.env {
		if rest, ok := strings.CutPrefix(e, "PATH="); ok {
			f.env[i] = "PATH=tools::" + rest
		}
	}
	return f, name
}

func TestEnterStartsTheFxOfThePath(t *testing.T) {
	f, name := planted(t)
	f.write(t, "bin/fx", "#!/bin/sh\necho \"fx in $PWD with $PATH\" >> \"$HOME/calls\"\n", 0o755)
	s := f.open(t, "enter", name, "--session", "s1")
	s.wait("exit=")
	// The program itself gets the PATH that the user has.
	if got := f.calls(t); !strings.HasPrefix(got, "fx in DIR/root/"+name+" with tools::DIR/bin") {
		t.Errorf("it ran %q", got)
	}
}

func TestABranchCannotBringItsOwnPrograms(t *testing.T) {
	t.Parallel()
	f, name := planted(t)
	// bkit only runs gt where Graphite is set up.
	f.write(t, "root/liftoff-app-master/.git/.graphite_repo_config", "{}\n", 0o644)
	f.write(t, "bin/gt", "#!/bin/sh\necho gt \"$@\" >> \"$HOME/gt-ran\"\n", 0o755)
	for _, args := range [][]string{{"wash", name}, {"lineup"}, {"lineup", "--tree"}} {
		r := f.run(t, f.bkit, "root", args...)
		if args[0] == "lineup" && r.code != 0 {
			t.Errorf("%v: exit %d\n%s%s", args, r.code, r.out, r.err)
		}
		if got := f.calls(t); strings.Contains(got, "planted") {
			t.Errorf("%v ran %q", args, got)
			_ = os.Remove(filepath.Join(f.dir, "home/calls"))
		}
	}
	if !f.exists("home/gt-ran") {
		t.Error("nothing ran gt, so a planted one had no chance")
	}
}

// ---- rex action

func TestRexActionReadsTheConfigUnderItsLock(t *testing.T) {
	t.Parallel()
	name := wt + "stale"
	f := services(t, map[string]int{name: spare(75)})
	f.set(t, name, `rex_session_id = "s:1"`)
	while := func(change string) result {
		t.Helper()
		release := f.lock(t, workspaceLock("rex-operation:"+name))
		done := make(chan result, 1)
		go func() { done <- f.run(t, f.bkit, "root", "rex", "action", "play", "--session", "s:1") }()
		time.Sleep(time.Second)
		f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), `rex_session_id = "s:1"`, change, 1), 0o600)
		release()
		return <-done
	}
	if r := while("parked = true\nrex_session_id = \"s:1\""); r.code == 0 || !strings.Contains(r.out, name+" is parked") {
		t.Errorf("%+v", r)
	}
	if r := while(`rex_session_id = "s:2"`); r.code == 0 || !strings.Contains(r.err, "not mapped") {
		t.Errorf("%+v", r)
	}
	if n := len(f.pids(name)); n != 0 {
		t.Errorf("%d processes were started", n)
	}
}

func TestRexCurrentRefusesASessionOfMasterAndAWorktree(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.set(t, name, `rex_session_id = "s:dup"`)
	f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "[settings]\n", "[settings]\nrex_master_session_id = \"s:dup\"\n", 1), 0o600)
	f.refused(t, "recorded for "+name+" and master", "rex", "current", "--session", "s:dup")
}

// ---- imported sessions

func (f fixture) imports(t *testing.T, dirs map[string]string) {
	t.Helper()
	var spaces, checkouts []string
	for _, id := range slices.Sorted(maps.Keys(dirs)) {
		dir := dirs[id]
		spaces = append(spaces, fmt.Sprintf("%q:%q", id, "session:"+id))
		checkouts = append(checkouts, fmt.Sprintf("%q:%q", id, dir))
	}
	f.write(t, "state/rex-import.json", `{"workspaces":{`+strings.Join(spaces, ",")+`},"checkouts":{`+strings.Join(checkouts, ",")+`}}`, 0o600)
}

func (f fixture) sessions(t *testing.T, ids ...string) {
	t.Helper()
	var all []string
	for _, id := range ids {
		all = append(all, fmt.Sprintf(`{"session_id":"session:%s","label":%q,"windows":[]}`, id, id))
	}
	f.write(t, "home/rex.json", `{"sessions":[`+strings.Join(all, ",")+`]}`, 0o600)
}

func TestAnImportThatRexForgotIsNoSession(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.postgres(t)
	dir := filepath.Join(f.dir, "root", name)
	f.imports(t, map[string]string{"w1": dir})
	f.sessions(t, "else")
	// It would close the terminal that it runs in, if there were one.
	if r := f.run(t, f.bkit, "root/"+name, "wash", name); strings.Contains(r.err, "close the terminal") {
		t.Errorf("%+v", r)
	}
	f.ok(t, f.bkit, "close", name)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if out := f.ok(t, f.bkit, "reconcile", "--yes"); strings.Contains(out, "terminal session") {
		t.Errorf("it claims a session:\n%s", out)
	}
	f.didNot(t, "rex kill")
}

func TestAnImportThatCannotBeCheckedIsReported(t *testing.T) {
	t.Parallel()
	for _, broken := range []bool{false, true} {
		f, name := places(t)
		f.postgres(t)
		other := wt + "bystander"
		f.shared(t, other)
		dir := filepath.Join(f.dir, "root", name)
		f.sessions(t, "w1")
		why := "Rex did not answer"
		if broken {
			why = "rex-import.json"
			f.write(t, "state/rex-import.json", `{"workspaces":`, 0o600)
		} else {
			f.imports(t, map[string]string{"w1": dir})
			f.server(t, "rex-down", "")
		}
		f.refused(t, why, "close", name)
		mustContain(t, f.ok(t, f.bkit, "wash", name, "--yes"), why)
		f.gone(t, name)
		if !broken {
			f.shared(t, name)
		}
		// Another worktree is only held up when nothing can be read at all, and then only told.
		if out := f.ok(t, f.bkit, "wash", other, "--yes"); strings.Contains(out, why) != broken {
			t.Errorf("broken %v:\n%s", broken, out)
		}
		if !broken {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			r := f.run(t, f.bkit, "root", "reconcile", "--yes")
			if r.code != 0 || strings.Contains(r.out, "terminal session") || !strings.Contains(r.err, why) {
				t.Errorf("%+v", r)
			}
		}
		f.didNot(t, "rex server started", "rex kill")
	}
}

// A record of its own is reason enough to start Rex, and then the import can be checked too.
func TestARecordedSessionClosesWithABrokenImportMap(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.postgres(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.write(t, "state/rex-import.json", "nonsense", 0o600)
	mustContain(t, f.ok(t, f.bkit, "wash", name, "--yes"), "rex-import.json")
	f.gone(t, name)
	mustContain(t, f.calls(t), "rex kill session:"+name)
}

func TestCloseGoesOnAfterAnImportThatStays(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	dir := filepath.Join(f.dir, "root", name)
	f.imports(t, map[string]string{"w1": dir, "w2": dir, "w3": dir})
	f.sessions(t, "w1", "w2", "w3")
	f.write(t, "home/rex-keep", "session:w1", 0o600)
	f.refused(t, "session:w1 is still there", "close", name)
	if got := f.has("home/rex.json"); !strings.Contains(got, "session:w1") || strings.Contains(got, "session:w2") || strings.Contains(got, "session:w3") {
		t.Error(got)
	}
}

// ---- the rex program

// An app whose program is missing can still have the session open.
func TestCloseRexKeepsTheRecordWhileTheAppIsInstalled(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.postgres(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	if err := os.Remove(filepath.Join(f.dir, "bin/rex")); err != nil {
		t.Fatal(err)
	}
	helpers := filepath.Join(f.dir, "home/Applications/Rex.app/Contents/Helpers")
	if err := os.MkdirAll(helpers, 0o755); err != nil {
		t.Fatal(err)
	}
	hidden := []string{"Rex.app", "Rex Beta.app"}
	refuse := func() {
		t.Helper()
		for _, args := range [][]string{{"close", name}, {"wash", name, "--yes"}} {
			if r := f.hiding(t, hidden, args...); r.code == 0 || !strings.Contains(r.err, "put `rex` on PATH") {
				t.Errorf("%v: %+v", args, r)
			}
		}
		mustContain(t, f.record(t, name), "rex_session_id")
	}
	refuse()
	// A file that cannot be run is not the program.
	f.write(t, "home/Applications/Rex.app/Contents/Helpers/rex", "#!/bin/sh\necho ran >> \"$HOME/calls\"\n", 0o644)
	refuse()
	f.didNot(t, "ran")
	if err := os.RemoveAll(filepath.Join(f.dir, "home/Applications")); err != nil {
		t.Fatal(err)
	}
	if r := f.hiding(t, hidden, "close", name); r.code != 0 {
		t.Errorf("%+v", r)
	}
	if strings.Contains(f.record(t, name), "rex_session_id") {
		t.Error("without Rex the record stays and blocks wash")
	}
}

func TestFocusRexClientUsesExistingActiveWindow(t *testing.T) {
	t.Parallel()
	for want, windows := range map[string]string{
		"w:second": `{"window_id":"w:first","label":"logs"},{"window_id":"w:second","label":"shell","active":true}`,
		// TestFocusRexClientFallsBackToFirstWindow
		"w:first": `{"window_id":"w:first","label":"logs"},{"window_id":"w:second","label":"shell"}`,
	} {
		f, name := places(t)
		f.set(t, name, "rex_session_id = \"s:own\"\nrex_shell_window_id = \"w:second\"")
		f.write(t, "home/rex.json", `{"sessions":[{"session_id":"s:own","label":"x","windows":[`+windows+`]}]}`, 0o600)
		f.ok(t, f.bkit, "focus", name, "--backend", "rex")
		mustContain(t, f.calls(t), "rex -C client:app do session.select session_id=s:own window_id="+want)
	}
}

// ---- Herdr

func TestHerdrCloseCanFinishPastSnapshotTimeout(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.ok(t, f.bkit, "open", name, "--herdr")
	f.server(t, "herdr-slow-close", "")
	f.ok(t, f.bkit, "close", name, "--backend", "herdr")
	mustContain(t, f.has("home/herdr.json"), `"workspaces":[]`)
}

func TestCloseHerdrDoesNotResurrectDeletedKitRecord(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	c := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", regexp.MustCompile(`(?s)\[worktrees\.`+name+`\].*`).ReplaceAllString(c, ""), 0o600)
	before := f.read(t, "state/config.toml")
	f.ok(t, f.bkit, "close", name, "--backend", "herdr")
	if got := f.read(t, "state/config.toml"); got != before || strings.Contains(got, name) {
		t.Errorf("the config is now\n%s", got)
	}
}

// ---- migrate rex

func TestMigrateRexClearsTheMarkerOfAnUnlabeledTab(t *testing.T) {
	t.Parallel()
	var made [2]string
	for i := range 2 {
		f, name := herds(t)
		dir := filepath.Join(f.dir, "root", name)
		f.herd(t, fakeHerd{
			Workspaces: []fakeSpace{space("w1", name, dir)},
			Tabs:       []fakeTab{{"t1", "w1", "work"}, {"t2", "w1", ""}, {"t3", "w1", "logs"}},
		})
		f.ok(t, []string{f.kit, f.bkit}[i], "migrate", "rex", "--apply")
		made[i] = f.has("home/rex.json")
	}
	if made[0] != made[1] || strings.Contains(made[1], "kit-import:") {
		t.Errorf("kit  %s\nbkit %s", made[0], made[1])
	}
}

func TestMigrateRexNotesTheCheckoutOfAnOldImport(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	whole := f.read(t, "state/rex-import.json")
	f.write(t, "state/rex-import.json", regexp.MustCompile(`(?s),\s*"checkouts".*`).ReplaceAllString(whole, "\n}\n"), 0o600)
	if strings.Contains(f.read(t, "state/rex-import.json"), "/root/"+name) {
		t.Fatal("the fixture still has the checkout")
	}
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	if got := f.read(t, "state/rex-import.json"); got != whole {
		t.Errorf("got\n%s\nwant\n%s", got, whole)
	}
}

func TestMigrateRexRefusesASessionWithoutTabs(t *testing.T) {
	t.Parallel()
	f, _ := herds(t)
	f.write(t, "home/rex-no-windows", "", 0o600)
	f.refused(t, "has no tabs", "migrate", "rex", "--apply")
	f.didNot(t, "rex import tab")
}

func TestRexInitialShellUsesFirstPaneCWD(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	mustContain(t, f.calls(t), "rex new "+name+" --cwd DIR/root/"+name+"/backend ")
}

// ---- briefs and the skill

func TestAgentLaunchReadsABoundedRegularBrief(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	big, pipe := filepath.Join(f.dir, "big"), filepath.Join(f.dir, "pipe")
	file, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	// It takes no room on the disk, but would in memory.
	if err := file.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{big, pipe, f.dir} {
		cmd := f.command(t, f.bkit, "agent", "launch", name, "--brief", path)
		stuck := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		out, err := cmd.CombinedOutput()
		if !stuck.Stop() || err == nil || !strings.Contains(string(out), "brief") {
			t.Errorf("%s: %v\n%s", filepath.Base(path), err, out)
		}
		if used := cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss; used > 300<<20 {
			t.Errorf("%s: it took %d MiB", filepath.Base(path), used>>20)
		}
	}
	mustContain(t, strings.Join(strings.Fields(f.ok(t, f.bkit, "agent", "launch", "--help")), " "), "other programs can see its text")
	f.didNot(t, "rex")
}

func TestAgentInstallForceReplacesADanglingLink(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.skill()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.dir, "nowhere"), f.skill()); err != nil {
		t.Fatal(err)
	}
	f.refused(t, "", "agent", "install")
	f.ok(t, f.bkit, "agent", "install", "--force")
	if info, err := os.Lstat(f.skill()); err != nil || !info.Mode().IsRegular() || f.exists("nowhere") {
		t.Errorf("%v %v", info, err)
	}
}

func TestAgentInstallForceMakesTheSkillReadable(t *testing.T) {
	t.Parallel()
	for i := range 2 {
		f := newFixture(t)
		if err := os.MkdirAll(filepath.Dir(f.skill()), 0o755); err != nil {
			t.Fatal(err)
		}
		f.write(t, "home/.fx/skills/kit-kickoff/SKILL.md", "old", 0o600)
		f.ok(t, []string{f.kit, f.bkit}[i], "agent", "install", "--force")
		f.perm(t, "home/.fx/skills/kit-kickoff/SKILL.md", 0o644)
	}
}

// ---- private files

// perm checks the mode of a file or folder that is no link.
func (f fixture) perm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(filepath.Join(f.dir, path))
	if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != want {
		t.Errorf("%s: %v %v, want %v", path, info, err, want)
	}
}

func TestLogsArePrivate(t *testing.T) {
	t.Parallel()
	name, old := wt+"private", wt+"before"
	f := services(t, map[string]int{name: spare(76), old: spare(77)})
	f.ok(t, f.bkit, "log", name, "--wait", "--plain")
	f.perm(t, "run", 0o755)
	f.perm(t, "run/"+name, 0o700)
	f.perm(t, "run/"+name+"/api.log", 0o600)
	// Go Kit made these.
	if err := os.MkdirAll(filepath.Join(f.dir, "run", old), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "run/"+old+"/app.log", "kept\n", 0o644)
	f.write(t, "victim", "precious", 0o644)
	if err := os.Symlink(filepath.Join(f.dir, "victim"), filepath.Join(f.dir, "run", old, "app.cmd")); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "log", old, "--wait", "--plain")
	f.perm(t, "run/"+old, 0o755)
	f.perm(t, "run/"+old+"/app.log", 0o600)
	if got := f.read(t, "run/"+old+"/app.log"); got != "kept\n" {
		t.Errorf("the log now holds %q", got)
	}
	f.ok(t, f.bkit, "play", old, "--only", "app")
	f.perm(t, "run/"+old+"/app.log", 0o600)
	f.perm(t, "run/"+old+"/app.cmd", 0o600)
	f.perm(t, "victim", 0o644)
	if f.read(t, "victim") != "precious" {
		t.Error("it wrote through a link")
	}
	// Go Kit still reads, stops and starts what bkit made.
	f.ok(t, f.kit, "pause", old)
	f.ok(t, f.kit, "play", name, "--only", "app")
	f.ok(t, f.bkit, "pause", name)
}

func TestLogDeleteAllNeedsYes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := []string{"run/alpha/app.log", "run/alpha/api.log"}
	for _, log := range logs {
		f.write(t, log, "old\n", 0o644)
	}
	r := f.run(t, f.bkit, "root", "log", "alpha", "--delete-all")
	if r.code != 1 || !strings.Contains(r.err, "add --yes") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	for _, log := range logs {
		if got := f.read(t, log); got != "old\n" {
			t.Errorf("%s holds %q", log, got)
		}
	}
}

// A running service keeps its log open, so clearing must not put another file in its place.
func TestClearedLogsStillGetNewLines(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "run/alpha/api.log", "old\n", 0o644)
	log, err := os.OpenFile(filepath.Join(f.dir, "run/alpha/api.log"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	f.ok(t, f.bkit, "log", "alpha", "--delete-all", "--yes")
	if _, err := log.WriteString("new\n"); err != nil {
		t.Fatal(err)
	}
	if got := f.read(t, "run/alpha/api.log"); got != "new\n" {
		t.Errorf("the log holds %q", got)
	}
	f.perm(t, "run/alpha/api.log", 0o600)
}

func TestSettingsBecomePrivate(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	chmod := func(path string) {
		t.Helper()
		if err := os.Chmod(filepath.Join(f.dir, path), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"park", name}, {"resume", name}, {"open", name, "--herdr"}} {
		chmod("state/config.toml")
		f.ok(t, f.bkit, args...)
		f.perm(t, "state/config.toml", 0o600)
	}
	f.write(t, "state/rex-import.json", "{}\n", 0o644)
	herdr := f.has("home/herdr.json")
	f.write(t, "home/herdr.json", herdr, 0o600)
	f.run(t, f.bkit, "root", "migrate", "rex", "--apply")
	f.perm(t, "state/rex-import.json", 0o600)
	f.write(t, "state/wash.log", "earlier\n", 0o644)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.perm(t, "state/wash.log", 0o600)
	f.perm(t, "state/config.toml", 0o600)
	mustContain(t, f.read(t, "state/wash.log"), "earlier\n")
}

func TestNewStateFoldersArePrivate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i, e := range f.env {
		if strings.HasPrefix(e, "KIT_STATE_DIR=") || strings.HasPrefix(e, "KIT_RUN_DIR=") {
			f.env[i] = strings.Replace(e, f.dir+"/", f.dir+"/new/", 1)
		}
	}
	f.run(t, f.bkit, "root", "log", "alpha", "--wait", "--plain")
	f.perm(t, "new/run", 0o700)
	f.perm(t, "new/run/alpha", 0o700)
	f.ok(t, f.bkit, "agent", "install")
	f.run(t, f.bkit, "root", "idle", "--apply")
	f.perm(t, "new/state", 0o700)
	f.perm(t, "new/state/workspace-locks", 0o700)
}

// The settings that a branch links to belong to someone else, such as master.
func TestDesignNeverWritesThroughLinkedSettings(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name, master := wt+"linked", filepath.Join(f.dir, "root/liftoff-app-master")
	f.write(t, "shared.env", "SECRET=1\nSQLALCHEMY_DATABASE_NAME=liftoff\n", 0o644)
	env := filepath.Join(master, "backend/.env")
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.dir, "shared.env"), env); err != nil {
		t.Fatal(err)
	}
	f.git(t, master, "add", "-f", "backend/.env")
	f.git(t, master, "commit", "-qm", "link the settings")
	f.git(t, master, "push", "-q", "origin", "master")
	f.ok(t, f.bkit, "design", name, "--db", "none", "--non-interactive")
	f.perm(t, "shared.env", 0o644)
	if got := f.read(t, "shared.env"); got != "SECRET=1\nSQLALCHEMY_DATABASE_NAME=liftoff\n" {
		t.Errorf("master's settings are now\n%s", got)
	}
	f.perm(t, "root/"+name+"/backend/.env", 0o600)
	mustContain(t, f.read(t, "root/"+name+"/backend/.env"), "SECRET=1\nSQLALCHEMY_DATABASE_NAME=liftoff_zz_parity_linked")
	f.perm(t, "root/liftoff-app-master/.env", 0o644)
	f.perm(t, "root/"+name+"/.env", 0o600)
}

func TestTheIdleLogIsPrivate(t *testing.T) {
	t.Parallel()
	f := launchd(t)
	f.ok(t, f.bkit, "idle", "enable")
	f.perm(t, "run/idle-monitor", 0o700)
	f.perm(t, "run/idle-monitor/idle.log", 0o600)
}
