package parity

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// loose adds a worktree that Git has and Kit does not know.
func (f fixture) loose(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(f.dir, "root", name)
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "add", "-q", "-b", name, dir)
	return dir
}

// adoptable is repo with Graphite set up and every program that could touch a database recording
// that it ran.
func adoptable(t *testing.T) fixture {
	t.Helper()
	f := repo(t)
	f.write(t, "root/liftoff-app-master/.git/.graphite_repo_config", "{}", 0o644)
	f.write(t, "bin/gt", "#!/bin/sh\n[ \"$1\" = state ] && { echo '{}'; exit; }\necho \"$@\" > ran\n", 0o755)
	for _, name := range []string{"psql", "createdb", "dropdb", "pg_dump"} {
		f.write(t, "bin/"+name, "#!/bin/sh\necho "+name+" >> "+filepath.Join(f.dir, "database-calls")+"\nexit 97\n", 0o755)
	}
	if err := os.Symlink(goKit, filepath.Join(f.dir, "bin/kit")); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) noDatabaseCalls(t *testing.T) {
	t.Helper()
	if f.exists("database-calls") {
		t.Errorf("a database program ran:\n%s", f.read(t, "database-calls"))
	}
}

func (f fixture) slotOf(t *testing.T, name string) int {
	t.Helper()
	for _, line := range strings.Split(f.record(t, name), "\n") {
		if n, ok := strings.CutPrefix(line, "slot = "); ok {
			slot, _ := strconv.Atoi(n)
			return slot
		}
	}
	return -1
}

func TestAdoptLeavesWhatGoLeaves(t *testing.T) {
	name := wt + "found"
	var left, said, tabs [2]string
	for i := range 2 {
		f := adoptable(t)
		f.loose(t, name)
		bin := []string{f.kit, f.bkit}[i]
		r := f.run(t, bin, "root", "adopt", name, "--yes")
		if r.code != 0 {
			t.Fatalf("%s: exit %d\n%s%s", filepath.Base(bin), r.code, r.out, r.err)
		}
		left[i] = f.made(t, name)
		tabs[i] = f.plain(f.read(t, "home/.config/gtab/"+name+".applescript"))
		out := normalize(strings.ReplaceAll(r.out, f.dir, "DIR"))
		// bkit writes no em dashes, and reports the links in its own words.
		out = strings.ReplaceAll(out, " — ", ", ")
		var kept []string
		for _, line := range strings.Split(out, "\n") {
			if !strings.Contains(line, "frontend/") {
				kept = append(kept, line)
			}
		}
		said[i] = strings.Join(kept, "\n")

		again := f.ok(t, bin, "register", name, "--yes")
		mustContain(t, again, "is already adopted (slot ")
		f.noDatabaseCalls(t)
	}
	if left[0] != left[1] {
		t.Errorf("left behind\nkit:\n%s\nbkit:\n%s", left[0], left[1])
	}
	if said[0] != said[1] {
		t.Errorf("printed\nkit:\n%s\nbkit:\n%s", said[0], said[1])
	}
	if tabs[0] != tabs[1] {
		t.Errorf("tabs\nkit:\n%s\nbkit:\n%s", tabs[0], tabs[1])
	}
	mustContain(t, left[1], "adopted = true")
	mustContain(t, left[1], "track --parent master")
	mustContain(t, left[1], "node_modules -> DIR/root/liftoff-app-master")
	if strings.Contains(left[1], "database") {
		t.Errorf("adopt recorded a database:\n%s", left[1])
	}
}

func TestAdoptSkipsWhatItIsToldTo(t *testing.T) {
	f := adoptable(t)
	name := wt + "bare"
	dir := f.loose(t, name)
	f.ok(t, f.bkit, "adopt", "Liftoff-"+name, "--yes", "--no-symlink", "--no-gtab", "--no-graphite")
	for _, p := range []string{filepath.Join(dir, "ran"), filepath.Join(dir, "frontend/app/node_modules"), filepath.Join(f.dir, "home/.config/gtab")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was made", p)
		}
	}
}

// The slot is never one that another worktree has, or that a program listens on, whether on one
// loopback address or on every address.
func TestAdoptTakesOnlyAFreeSlot(t *testing.T) {
	f := adoptable(t)
	first, second := wt+"first", wt+"second"
	f.loose(t, first)
	f.loose(t, second)
	f.ok(t, f.bkit, "adopt", first, "--yes", "--no-gtab")
	taken := f.slotOf(t, first)
	if taken < 2 {
		t.Fatalf("slot %d; the other worktree has 1", taken)
	}
	var held []string
	for i, addr := range []string{"127.0.0.1", "[::1]", ""} {
		slot := taken + 1 + i
		l, err := net.Listen("tcp", addr+":"+strconv.Itoa(9002+10*slot))
		if err != nil {
			continue
		}
		defer l.Close()
		held = append(held, strconv.Itoa(slot))
	}
	f.ok(t, f.bkit, "adopt", second, "--yes", "--no-gtab")
	got := f.slotOf(t, second)
	if got <= taken || strings.Contains(" "+strings.Join(held, " ")+" ", " "+strconv.Itoa(got)+" ") {
		t.Errorf("slot %d, with %d taken and %v in use", got, taken, held)
	}
}

// Go Kit removes a real node_modules folder to put the link there. bkit keeps it.
func TestAdoptKeepsAnInstalledNodeModules(t *testing.T) {
	f := adoptable(t)
	name := wt + "installed"
	dir := f.loose(t, name)
	kept := filepath.Join(dir, "frontend/app/node_modules/mine")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "adopt", name, "--yes", "--no-gtab")
	if _, err := os.Stat(kept); err != nil {
		t.Error("the installed packages are gone")
	}
}

func TestAdoptRefusals(t *testing.T) {
	f := adoptable(t)
	name := wt + "unfinished"
	f.loose(t, name)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"  [worktrees."+name+"]\n    cleanup_pending = true\n", 0o600)
	before := f.read(t, "state/config.toml")
	for _, c := range []struct{ name, why string }{{name, "pending cleanup"}, {wt + "nobody", "no git worktree found"}} {
		r := f.run(t, f.bkit, "root", "adopt", c.name, "--yes")
		// A record without a slot is what play adopts, so only the reason differs from Go Kit.
		if r.code != 1 || !strings.Contains(r.err, c.why) {
			t.Errorf("%s: exit %d, %q", c.name, r.code, r.err)
		}
	}
	other := wt + "asked"
	f.loose(t, other)
	if r := f.run(t, f.bkit, "root", "adopt", other); r.code != 1 || !strings.Contains(r.err, "--yes") {
		t.Errorf("without a terminal: exit %d, %q", r.code, r.err)
	}
	if f.read(t, "state/config.toml") != before {
		t.Error("the config changed")
	}
}

// Go's TestFindAdoptCandidatesSkipsConfiguredWorktrees, through the picker.
func TestAdoptPickerOffersOnlyUnknownWorktrees(t *testing.T) {
	f := adoptable(t)
	name := wt + "gamma"
	f.loose(t, name)
	s := f.open(t, "adopt", "--no-gtab")
	s.wait("pick a worktree")
	s.wait("master")
	s.wait(name)
	if strings.Contains(s.text(), wt+"old") {
		t.Error("offered a worktree that Kit knows")
	}
	s.press("2")
	s.wait("Kit manages?")
	s.press("\r")
	s.wait("next: `bkit play " + name + "`")
	s.end(0)

	// Master only gets a record, and keeps slot 0.
	f.ok(t, f.bkit, "adopt", "master", "--yes")
	if f.slotOf(t, "master") != 0 {
		t.Error("master got a slot")
	}
	mustContain(t, f.ok(t, f.kit, "adopt", "master"), "already adopted")
}

func TestPlayOffersToAdopt(t *testing.T) {
	f := adoptable(t)
	name := wt + "unknown"
	dir := f.loose(t, name)
	for _, d := range []string{"frontend/app", "backend"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { f.run(t, f.bkit, "root", "pause", name) })

	// Without a terminal, both say what to run. Go's play also starts a background search for old test
	// databases, so it gets a fixture of its own.
	g := adoptable(t)
	g.loose(t, name)
	want, got := g.run(t, g.kit, "root", "play", name), f.run(t, f.bkit, "root", "play", name)
	if want.code != got.code {
		t.Errorf("exit kit=%d bkit=%d", want.code, got.code)
	}
	mustContain(t, got.err, "bkit adopt "+name)

	s := f.open(t, "play", name, "--only", "app")
	s.wait("Kit does not know")
	s.press("n")
	s.end(0)
	if strings.Contains(f.read(t, "state/config.toml"), name) {
		t.Error("saying no adopted it")
	}

	s = f.open(t, "play", name, "--only", "app")
	s.wait("Kit does not know")
	s.press("y")
	s.wait(name + " is playing")
	s.press("\r")
	s.end(0)
	mustContain(t, f.record(t, name), "adopted = true")
	if f.exists("root/"+name+"/frontend/app/node_modules") || f.exists("home/.config/gtab") {
		t.Error("play changed more than the record")
	}
	f.noDatabaseCalls(t)
}

// parkable has a registered worktree with something uncommitted and a database on record.
func parkable(t *testing.T, name string, slot int) fixture {
	t.Helper()
	f := services(t, map[string]int{name: slot})
	f.set(t, name, "database_name = \"private_db\"\nrex_session_id = \"rex\"")
	f.write(t, "root/"+name+"/uncommitted.txt", "keep my work", 0o600)
	return f
}

func TestParkAndResumeMatchGo(t *testing.T) {
	name := wt + "park"
	var said, parked, resumed [2]string
	for i := range 2 {
		f := parkable(t, name, spare(80))
		bin := []string{f.kit, f.bkit}[i]
		f.ok(t, bin, "play", name, "--only", "app,api,celery")
		said[i] = f.ok(t, bin, "park", name)
		if left := f.living(name); len(left) > 0 {
			t.Errorf("%s left services running: %v", filepath.Base(bin), left)
		}
		parked[i] = f.record(t, name)
		if f.read(t, "root/"+name+"/uncommitted.txt") != "keep my work" {
			t.Error("park changed a file")
		}
		said[i] += "\n" + f.ok(t, bin, "resume", name)
		resumed[i] = f.record(t, name)
		if len(f.living(name)) > 0 {
			t.Error("resume started something")
		}
	}
	for what, got := range map[string][2]string{"printed": said, "parked": parked, "resumed": resumed} {
		// Starting stamps last_used, which record already hides.
		if got[0] != got[1] {
			t.Errorf("%s\nkit:\n%s\nbkit:\n%s", what, got[0], got[1])
		}
	}
	mustContain(t, parked[1], "parked = true")
	if strings.Contains(resumed[1], "parked") {
		t.Errorf("still marked:\n%s", resumed[1])
	}
}

func TestParkRejectsMasterAndUnregistered(t *testing.T) {
	f := newFixture(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	if err := os.MkdirAll(master, 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "state/config.toml", config+"  [worktrees.master-alias]\n    path = \""+master+"\"\n  [worktrees.recovering]\n    cleanup_pending = true\n", 0o600)
	before := f.read(t, "state/config.toml")
	for _, name := range []string{"master", "unregistered", "master-alias", "recovering"} {
		for _, command := range []string{"park", "resume"} {
			for _, bin := range []string{f.kit, f.bkit} {
				if r := f.run(t, bin, "root", command, name); r.code != 1 {
					t.Errorf("%s %s %s: exit %d", filepath.Base(bin), command, name, r.code)
				}
			}
		}
	}
	if f.read(t, "state/config.toml") != before {
		t.Error("the config changed")
	}
}

func TestParkKeepsWorkspaceVisibleWhenServiceStopFails(t *testing.T) {
	name := wt + "blocked"
	f := services(t, map[string]int{name: spare(83)})
	if err := os.MkdirAll(filepath.Join(f.dir, "run", name, "app.pid/block-removal"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{f.kit, f.bkit} {
		if r := f.run(t, bin, "root", "park", name); r.code != 1 {
			t.Errorf("%s: exit %d", filepath.Base(bin), r.code)
		}
	}
	if strings.Contains(f.record(t, name), "parked") {
		t.Error("a failed park hid the worktree")
	}
}

// Someone else's program on a port is left alone and does not keep the worktree from being parked.
func TestParkIgnoresAForeignListener(t *testing.T) {
	name := wt + "foreign"
	slot := spare(84)
	f := services(t, map[string]int{name: slot})
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(3000+10*slot))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	f.ok(t, f.bkit, "park", name)
	mustContain(t, f.record(t, name), "parked = true")
}

func TestParkAndResumePickers(t *testing.T) {
	name := wt + "shelf"
	f := services(t, map[string]int{name: spare(85)})
	s := f.open(t, "park")
	s.wait("pick a worktree")
	s.press("1")
	s.wait("terminal panes kept")
	s.end(0)
	mustContain(t, f.record(t, name), "parked = true")
	// Go Kit keeps parked worktrees in its pickers, so they are marked instead.
	s = f.open(t, "play")
	s.wait("parked")
	s.press("\x1b")
	s.end(0)
	s = f.open(t, "resume")
	s.wait("pick a worktree")
	s.press("1")
	s.wait("to start services")
	s.end(0)
	if strings.Contains(f.record(t, name), "parked") {
		t.Error("still parked")
	}
}

// changed is a worktree with one commit of its own.
func changed(t *testing.T, name string) (fixture, string) {
	t.Helper()
	f := adoptable(t)
	dir := f.loose(t, name)
	f.commit(t, dir, "change.txt", "the change")
	return f, dir
}

// A program that takes over the terminal gets Ctrl-C itself, and its exit code comes through.
func TestSubmitPassesCtrlC(t *testing.T) {
	t.Parallel()
	name := wt + "interrupt"
	f, _ := changed(t, name)
	f.write(t, "bin/gt", "#!/bin/bash\ntrap 'echo caught; exit 5' INT\necho ready\nwhile :; do sleep 0.1; done\n", 0o755)
	s := f.open(t, "submit", name)
	s.wait("ready")
	time.Sleep(200 * time.Millisecond)
	// Without the shell around it, which would end on the same signal.
	s.signal(2)
	s.wait("caught")
	s.wait("exit=5")
}

// A wash that stopped before the folder can be taken back.
func TestAdoptKeepsAWorktreeWhoseWashStopped(t *testing.T) {
	t.Parallel()
	f := adoptable(t)
	name := wt + "kept"
	dir := f.loose(t, name)
	f.ok(t, f.bkit, "adopt", name, "--yes")
	f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "[worktrees."+name+"]", "[worktrees."+name+"]\n    cleanup_pending = true\n    cleanup = { drop_db = false, remove_gtab = false }", 1), 0o600)
	advice := func() string { return f.run(t, f.bkit, "root", "doctor").out }
	mustContain(t, advice(), "bkit wash "+name+", which loses no work")
	f.write(t, "root/"+name+"/draft", "x", 0o644)
	mustContain(t, advice(), "bkit adopt "+name+" to keep it; if you wash it: 1 uncommitted change will be lost")
	f.ok(t, f.bkit, "adopt", name, "--yes")
	if got := f.record(t, name); strings.Contains(got, "cleanup") || !strings.Contains(got, "slot = ") {
		t.Errorf("still marked: %s", got)
	}
	if out := advice(); strings.Contains(out, "unfinished") || !f.exists("root/"+name+"/draft") {
		t.Errorf("%s in %s", out, dir)
	}
}

// Its own database goes with a worktree, so washing one is never "no work" then.
func TestDoctorCountsTheDatabaseOfAStoppedWash(t *testing.T) {
	t.Parallel()
	name := wt + "holds"
	f := owner(t, name)
	f.set(t, name, "cleanup_pending = true")
	out := f.run(t, f.bkit, "root", "doctor").out
	mustContain(t, out, "database "+owned(name)+" will be dropped with everything in it")
	if strings.Contains(out, "loses no work") {
		t.Error(out)
	}
}

// gt is always a fake here. It never submits anything.
func TestSubmitMatchesGo(t *testing.T) {
	t.Parallel()
	name := wt + "submit"
	f, dir := changed(t, name)
	f.write(t, "bin/gt", "#!/bin/sh\necho \"$@\"; pwd; if read line; then echo \"read $line\"; fi\n", 0o755)
	for _, flags := range [][]string{{}, {"--stack"}, {"--draft", "--no-edit"}, {"--stack", "--draft", "--no-edit"}} {
		out := f.same(t, "root", append([]string{"submit", name}, flags...)...)
		mustContain(t, out, strings.Join(append([]string{"submit"}, flags...), " "))
		mustContain(t, out, dir)
	}
	f.same(t, "root/"+name, "submit")
	f.same(t, "root", "submit", "master")
	s := f.open(t, "submit")
	s.wait("pick a worktree")
	s.press("/submit\r\r")
	s.wait(dir)
	s.press("typed\r")
	s.wait("read typed")
	// The screen gave the terminal back before gt took over.
	s.end(0)

	// gt would set Graphite up here, so bkit does not run it.
	if err := os.Remove(filepath.Join(f.dir, "root/liftoff-app-master/.git/.graphite_repo_config")); err != nil {
		t.Fatal(err)
	}
	if r := f.run(t, f.bkit, "root", "submit", name); r.code != 1 || r.out != "" || !strings.Contains(r.err, "gt init") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if err := os.Remove(filepath.Join(f.dir, "bin/gt")); err != nil {
		t.Fatal(err)
	}
	if r := f.run(t, f.bkit, "root", "submit", name); r.code != 1 || !strings.Contains(r.err, "gt is not installed") {
		t.Errorf("exit %d\n%s", r.code, r.err)
	}
}

func TestPauseAllAsksOnScreen(t *testing.T) {
	name := wt + "every"
	f := services(t, map[string]int{name: spare(86)})
	if r := f.run(t, f.bkit, "root", "pause", "--all"); r.code != 1 || !strings.Contains(r.err, "--yes") {
		t.Errorf("without a terminal: exit %d, %q", r.code, r.err)
	}
	f.ok(t, f.bkit, "play", name, "--only", "app")
	s := f.open(t, "pause", "--all")
	s.wait("Stop every running service")
	s.press("n")
	s.wait("cancelled")
	s.end(0)
	if len(f.living(name)) == 0 {
		t.Fatal("saying no stopped it")
	}
	// Saying yes is left to TestPauseAll, because it would stop the real master services too.
}

func TestRestartOpensThePicker(t *testing.T) {
	name := wt + "again"
	f := services(t, map[string]int{name: spare(87)})
	f.ok(t, f.bkit, "play", name, "--only", "app")
	was := f.living(name)
	s := f.open(t, "restart")
	s.wait("pick a worktree")
	s.press("/again\r\r")
	s.wait("exit=0")
	for _, pid := range f.living(name) {
		for _, old := range was {
			if pid == old {
				t.Errorf("pid %d was not restarted", pid)
			}
		}
	}
	if len(f.living(name)) == 0 {
		t.Error("nothing runs")
	}
}
