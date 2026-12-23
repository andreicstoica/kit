package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The cases that an independent review of `wash --merged`, `adopt` and `reconcile` found.

func TestMergedNeverTicksWorkThatOnlyLooksLanded(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	empty, undone, reused, private := wt+"empty", wt+"undone", wt+"reused", wt+"private"
	dir := f.shared(t, empty)
	f.git(t, dir, "commit", "-q", "--allow-empty", "-m", "notes for later")
	dir = f.shared(t, undone)
	f.commit(t, dir, "draft.txt", "first try")
	f.git(t, dir, "rm", "-q", "draft.txt")
	f.git(t, dir, "commit", "-qm", "undo it")
	// The same change reached master from somewhere else.
	f.feature(t, private)
	f.land(t, private)
	// A new worktree with the name of a branch that was merged long ago.
	f.push(t, f.feature(t, wt+"past"), wt+"past")
	f.pr(t, wt+"past", "MERGED", "42")
	f.write(t, "prs", strings.ReplaceAll(f.read(t, "prs"), wt+"past", reused), 0o644)
	f.shared(t, reused)

	safe, doubted, out := f.washable(t)
	for _, n := range []string{empty, undone, reused, private} {
		if safe[n] {
			t.Errorf("%s is ticked\n%s", n, out)
		}
	}
	if !doubted[reused] {
		t.Errorf("%s is not listed\n%s", reused, out)
	}
	f.run(t, f.bkit, "root", "wash", "--merged", "--yes")
	for _, n := range []string{empty, undone, reused, private} {
		if !f.exists("root/" + n + "/backend") {
			t.Errorf("%s is gone", n)
		}
	}
}

func TestAdoptKeepsThePlaceInAStack(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.graphite(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	low, high := wt+"base", wt+"child"
	for _, b := range [][2]string{{low, "master"}, {high, low}} {
		dir := filepath.Join(f.dir, "root", b[0])
		f.git(t, master, "worktree", "add", "-q", dir, "-b", b[0], b[1])
		f.commit(t, dir, b[0]+".txt", b[0])
		f.gt(t, "root/"+b[0], "track", "--parent", b[1])
	}
	f.ok(t, f.bkit, "adopt", high, "--yes", "--no-symlink", "--no-gtab")
	if got := strings.TrimSpace(f.gt(t, "root/"+high, "parent")); got != low {
		t.Errorf("its parent is now %q", got)
	}
}

func TestReconcileFindsAMovedWorktree(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.write(t, "bin/psql", "#!/bin/sh\n", 0o755)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	name := wt + "orig"
	dir := f.shared(t, name)
	f.git(t, master, "worktree", "move", dir, dir+"-renamed")
	if err := os.RemoveAll(dir + "-renamed"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.ok(t, f.bkit, "reconcile", "--yes"), "Git record")
	if list := f.git(t, master, "worktree", "list"); strings.Contains(list, name) {
		t.Errorf("Git still lists it\n%s", list)
	}
}

// The system gives old PIDs to new programs.
func TestWashIsNotBlockedByAReusedPID(t *testing.T) {
	t.Parallel()
	f := repo(t)
	other := exec.Command("/bin/sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Process.Kill(); other.Wait() })
	pid := strconv.Itoa(other.Process.Pid) + "\n"
	slotless, stray := wt+"slotless", wt+"stray"
	f.shared(t, slotless)
	f.shared(t, stray)
	var kept []string
	in := false
	for _, line := range strings.Split(f.read(t, "state/config.toml"), "\n") {
		if strings.Contains(line, "[") {
			in = strings.Contains(line, slotless+"]")
		}
		if !in || !strings.Contains(line, "slot =") {
			kept = append(kept, line)
		}
	}
	f.write(t, "state/config.toml", strings.Join(kept, "\n"), 0o600)
	f.write(t, "run/"+slotless+"/app.pid", pid, 0o600)
	f.write(t, "run/"+stray+"/stray.pid", pid, 0o600)
	for _, n := range []string{slotless, stray} {
		f.ok(t, f.bkit, "wash", n, "--yes")
		f.gone(t, n)
	}
	if err := exec.Command("/bin/kill", "-0", strings.TrimSpace(pid)).Run(); err != nil {
		t.Error("it stopped a program that is not Kit's")
	}
}

func TestOddNamesInTheConfig(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.write(t, "bin/psql", "#!/bin/sh\n", 0o755)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees.\"zz\\\"odd\"]\nslot = 71\n", 0o600)
	f.ok(t, f.bkit, "reconcile", "--yes")
	if strings.Contains(f.read(t, "state/config.toml"), "odd") {
		t.Error("the record is still there")
	}
}
