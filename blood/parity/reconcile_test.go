package parity

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The cases of Go Kit's reconcile_test.go and reconcile_detection_test.go.

// orphaned makes worktrees that were removed by hand, next to ones that only look like it.
func orphaned(t *testing.T) fixture {
	t.Helper()
	f := repo(t)
	// Go Kit asks Postgres only where pg_dump is, and the fixture's blocked stubs would fail it.
	f.write(t, "bin/psql", "#!/bin/sh\nexit 0\n", 0o755)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	lost := f.feature(t, wt+"lost")
	pruned := f.shared(t, wt+"pruned")
	moved := f.shared(t, wt+"moved")
	locked := f.shared(t, wt+"locked")
	f.git(t, master, "worktree", "move", moved, moved+"-elsewhere")
	f.git(t, master, "worktree", "lock", locked)
	f.write(t, "run/"+wt+"lost/app.log", "x\n", 0o644)
	if err := os.MkdirAll(filepath.Join(f.dir, "home/.config/gtab"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "home/.config/gtab/"+wt+"lost.applescript", "", 0o644)
	for _, d := range []string{lost, locked} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	f.git(t, master, "worktree", "remove", "--force", pruned)
	// The fixture's own record has a folder but no worktree.
	if err := os.RemoveAll(filepath.Join(f.dir, "root", wt+"old")); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) leftovers(t *testing.T) string {
	t.Helper()
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	out := f.git(t, master, "worktree", "list", "--porcelain") + f.git(t, master, "for-each-ref", "--format=%(refname)", "refs/heads")
	for _, dir := range []string{"run", "home/.config/gtab"} {
		entries, err := os.ReadDir(filepath.Join(f.dir, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			out += dir + "/" + e.Name() + "\n"
		}
	}
	// Go Kit sorts the records when it saves; bkit keeps their order.
	var records []string
	for _, line := range strings.Split(f.read(t, "state/config.toml"), "\n") {
		if strings.Contains(line, "[worktrees.") {
			records = append(records, strings.TrimSpace(line))
		}
	}
	slices.Sort(records)
	out += strings.Join(records, "\n")
	return stampedHead.ReplaceAllString(strings.ReplaceAll(out, f.dir, "DIR"), "HEAD")
}

// Go Kit: FindOrphanedWorktrees_DetectsMissingCheckout, PreservesMovedAndLockedCheckouts and
// ReconcileOrphan_RemovesMissingGitRecordKeepsBranch.
func TestReconcileLeavesWhatGoLeaves(t *testing.T) {
	t.Parallel()
	var said, left [2]string
	for i := range 2 {
		f := orphaned(t)
		bin := f.kit
		if i == 1 {
			bin = f.bkit
		}
		r := f.run(t, bin, "root", "reconcile", "--yes")
		if r.code != 0 {
			t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
		}
		said[i], left[i] = normalize(r.out), f.leftovers(t)
		// Old records of the fixture have no worktree either.
		if i == 1 {
			mustContain(t, f.branches(t), wt+"lost ")
			mustContain(t, f.run(t, bin, "root", "reconcile").out, "no orphaned kit records")
		}
	}
	if left[0] != left[1] {
		t.Errorf("left behind\nkit:\n%s\nbkit:\n%s", left[0], left[1])
	}
	// bkit reports the progress of a step on stderr.
	var kit []string
	for _, line := range strings.Split(said[0], "\n") {
		if !strings.Contains(line, ": ") {
			kit = append(kit, line)
		}
	}
	if got := strings.Join(kit, "\n"); got != said[1] {
		t.Errorf("output\n--- kit\n%s\n--- bkit\n%s", got, said[1])
	}
	mustContain(t, said[1], wt+"lost [config, Git record, gtab, run state]")
	for _, n := range []string{"moved", "locked"} {
		mustContain(t, left[1], "[worktrees."+wt+n+"]")
	}
}

// Go Kit: FindOrphanedWorktreesDatabaseFailurePreservesOwnership.
func TestReconcileNeverForgetsADatabase(t *testing.T) {
	t.Parallel()
	f := orphaned(t)
	// A record whose folder is there stays, even when Git does not know it.
	if err := os.MkdirAll(filepath.Join(f.dir, "root", wt+"old"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Without --yes a script changes nothing.
	before := f.leftovers(t)
	if r := f.run(t, f.bkit, "root", "reconcile"); r.code != 1 || f.leftovers(t) != before {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	// One has a database by its record, one by what Postgres says, and one has a session
	// that cannot be closed.
	f.set(t, wt+"lost", `database_name = "liftoff_x"`)
	f.set(t, wt+"pruned", `rex_session_id = "abc"`)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+wt+"named]\nslot = 70\n", 0o600)
	db := "liftoff_" + strings.ReplaceAll(wt+"named", "-", "_")
	f.write(t, "bin/psql", "#!/bin/sh\ncase \"$*\" in *\"'"+db+"'\"*) echo "+db+";; esac\n", 0o755)
	r := f.run(t, f.bkit, "root", "reconcile", "--yes")
	if r.code != 1 {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	out := normalize(r.out)
	mustContain(t, out, wt+"lost is left alone: it has a database")
	mustContain(t, out, wt+"named is left alone: it has a database")
	mustContain(t, out, wt+"pruned: close Rex:")
	f.record(t, wt+"old")
	for _, n := range []string{"lost", "named", "pruned"} {
		f.record(t, wt+n)
	}
	if !f.exists("run/"+wt+"lost") || !strings.Contains(f.leftovers(t), wt+"lost\n") {
		t.Error("it removed part of a record that it keeps")
	}

	// Postgres cannot say, so the record stays and the command fails.
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+wt+"asks]\nslot = 71\n", 0o600)
	f.write(t, "bin/psql", "#!/bin/sh\nexit 2\n", 0o755)
	r = f.run(t, f.bkit, "root", "reconcile", "--yes")
	if r.code != 1 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	mustContain(t, r.out+r.err, "start Postgres")
	f.record(t, wt+"asks")

	// Git cannot list the worktrees, which must not look like all of them being gone.
	config := f.read(t, "state/config.toml")
	f.write(t, "bin/git", "#!/bin/sh\nexit 1\n", 0o755)
	if r := f.run(t, f.bkit, "root", "reconcile", "--yes"); r.code != 1 || f.read(t, "state/config.toml") != config {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
}

// A service that outlived its folder is stopped before the record goes.
func TestReconcileClosesALeftoverSession(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.write(t, "bin/psql", "#!/bin/sh\n", 0o755)
	f.ok(t, f.bkit, "open", name, "--rex")
	if err := os.RemoveAll(filepath.Join(f.dir, "root", name)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.ok(t, f.bkit, "reconcile", "--yes"), "terminal session")
	mustContain(t, f.calls(t), "rex kill session:"+name)
	if strings.Contains(f.read(t, "state/config.toml"), "[worktrees."+name+"]") {
		t.Error("it kept the record")
	}
}

func TestReconcileStopsWhatStillRuns(t *testing.T) {
	f := repo(t)
	f.write(t, "bin/psql", "#!/bin/sh\nexit 0\n", 0o755)
	name := wt + "live"
	dir := f.shared(t, name)
	f.ok(t, f.bkit, "play", name, "--only", "celery")
	if len(f.living(name)) == 0 {
		t.Fatal("nothing runs")
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "reconcile", "--yes")
	if left := f.living(name); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
	if strings.Contains(f.read(t, "state/config.toml"), name) || f.exists("run/"+name) {
		t.Error("something is left of it")
	}
	mustContain(t, f.branches(t), name)
}
