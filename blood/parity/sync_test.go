package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const master = "root/liftoff-app-master"

// synced is a repository that Graphite knows, with a gt that does what `script` says and an
// alembic that notes its environment and connects to nothing.
func synced(t *testing.T, script string) fixture {
	t.Helper()
	f := repo(t)
	f.github(t)
	f.write(t, master+"/.git/.graphite_repo_config", "{}", 0o644)
	f.write(t, "bin/gt", "#!/bin/sh\necho \"$@\" >> \"$HOME/gt.log\"\n"+script+"\n", 0o755)
	f.write(t, "home/revision", "e58a3c2f9d10", 0o644)
	f.write(t, "venv/bin/alembic", `#!/bin/sh
echo "$PWD $*" >> "$HOME/alembic.log"
env > "$HOME/alembic.env"
case "$1" in
current) test -e "$HOME/noisy" && echo "INFO about (head)" >&2; cat "$HOME/revision" ;;
upgrade) test -e "$HOME/broken" && { echo "relation exists" >&2; exit 1; }; echo "Running upgrade fake -> head" ;;
esac
`, 0o755)
	// Go Kit looks for updates; this keeps it off the network.
	f.env = append(f.env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1")
	return f
}

func (f fixture) head(t *testing.T, rev string) string {
	t.Helper()
	return strings.TrimSpace(f.git(t, filepath.Join(f.dir, master), "rev-parse", rev))
}

// arrive puts one commit with a file on origin's master.
func (f fixture) arrive(t *testing.T, file string) {
	t.Helper()
	queue := filepath.Join(f.dir, "arrivals")
	if err := os.RemoveAll(queue); err != nil {
		t.Fatal(err)
	}
	f.git(t, f.dir, "clone", "-q", "origin.git", "arrivals")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(queue, file)), 0o755); err != nil {
		t.Fatal(err)
	}
	f.commit(t, queue, file, file)
	f.git(t, queue, "push", "-q", "origin", "HEAD:master")
}

const pull = "git fetch -q origin master && git merge -q --ff-only origin/master"

func TestSyncMigratesMaster(t *testing.T) {
	t.Parallel()
	summary := func(out string) string {
		var keep []string
		for _, l := range strings.Split(normalize(out), "\n") {
			if strings.Contains(l, "master DB") && !strings.Contains(l, "behind") || strings.Contains(l, "feature DBs") {
				keep = append(keep, strings.TrimSpace(l))
			}
		}
		return strings.Join(keep, "\n")
	}
	for _, c := range []struct {
		name, want string
		args       []string
		code       int
		prepare    func(f fixture)
	}{
		{"new migration", "1 new migration(s) on master", nil, 0, func(f fixture) { f.arrive(t, "backend/api/migrations/versions/a4b8_add.py") }},
		{"behind", "master DB behind head", nil, 0, func(fixture) {}},
		{"at head", "already at head", nil, 0, func(f fixture) { f.write(t, "home/revision", "a4b8 (head)\n", 0o644) }},
		{"skipped", "skipped (--no-migrate)", []string{"--no-migrate"}, 0, func(fixture) {}},
		{"other branch", "master on side, want master", nil, 0, func(f fixture) { f.git(t, filepath.Join(f.dir, master), "checkout", "-qb", "side") }},
		{"failure", "✗ master DB migration failed", nil, 1, func(f fixture) { f.write(t, "home/broken", "", 0o644) }},
		{"feature database", "refusing alembic", nil, 1, func(f fixture) {
			f.write(t, master+"/backend/.env", "SQLALCHEMY_DATABASE_NAME=liftoff_x\n", 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var outs []string
			for _, bkit := range []bool{false, true} {
				f := synced(t, "test \"$(git branch --show-current)\" = master || exit 0\n"+pull)
				c.prepare(f)
				bin := f.kit
				if bkit {
					bin = f.bkit
				}
				r := f.run(t, bin, "root", append([]string{"sync", "--no-tear"}, c.args...)...)
				if r.code != c.code || !strings.Contains(r.out, c.want) {
					t.Errorf("%s: exit %d without %q\n%s%s", filepath.Base(bin), r.code, c.want, r.out, r.err)
				}
				if c.code == 0 {
					outs = append(outs, summary(r.out))
				}
				ran, _ := os.ReadFile(filepath.Join(f.dir, "home/alembic.log"))
				if (c.name == "feature database" || len(c.args) > 0 || c.name == "other branch") != (len(ran) == 0) {
					t.Errorf("alembic ran: %q", ran)
				}
			}
			if len(outs) == 2 && outs[0] != outs[1] {
				t.Errorf("--- kit\n%s\n--- bkit\n%s", outs[0], outs[1])
			}
		})
	}
}

// Whatever the shell or a worktree says, only master's own database is ever named.
func TestSyncNamesOnlyMastersDatabase(t *testing.T) {
	t.Parallel()
	f := synced(t, pull)
	f.env = append(f.env, "SQLALCHEMY_DATABASE_NAME=liftoff_x", "SQLALCHEMY_DATABASE_URL=postgres://prod", "SQLALCHEMY_DATABASE_URI=postgres://prod", "DATABASE_URL=postgres://prod", "environment=production")
	// A log line on stderr says nothing about the revision. Go Kit takes it for one.
	f.write(t, "home/noisy", "", 0o644)
	mustContain(t, f.ok(t, f.bkit, "sync", "--no-tear"), "Running upgrade fake -> head")
	env := f.read(t, "home/alembic.env")
	mustContain(t, env, "SQLALCHEMY_DATABASE_NAME=liftoff\n")
	mustContain(t, env, "environment=dev\n")
	if strings.Contains(env, "prod") || strings.Contains(env, "liftoff_x") {
		t.Errorf("another database got through:\n%s", env)
	}
	if got := f.read(t, "home/alembic.log"); got != f.dir+"/"+master+"/backend current\n"+f.dir+"/"+master+"/backend upgrade head\n" {
		t.Errorf("ran %q", got)
	}
}

// Graphite can be stuck. Master still catches up, and the failure is not hidden.
func TestSyncCatchesUpWhenGraphiteFails(t *testing.T) {
	t.Parallel()
	for _, bkit := range []bool{false, true} {
		f := synced(t, "echo boom >&2; exit 3")
		f.arrive(t, "new.txt")
		bin := f.kit
		if bkit {
			bin = f.bkit
		}
		r := f.run(t, bin, "root", "sync", "--no-tear")
		if r.code != 1 || !f.exists(master+"/new.txt") {
			t.Errorf("%s: exit %d\n%s%s", filepath.Base(bin), r.code, r.out, r.err)
		}
		mustContain(t, normalize(r.out), "fast-forwarded master to origin/master")
	}
}

// `gt sync` may replace a trunk that has commits of its own, so it must not run when there are any
// or when nobody can say. The first git command that contains `fails` fails, as on a bad network.
func TestSyncKeepsCommitsOnMaster(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, fails, want string
		theirs            bool
	}{
		{"diverged", "", "master has 1 commit that origin does not have", true},
		{"ahead", "", "master has 1 commit that origin does not have", false},
		{"fetch fails", "fetch origin", "origin/master could not be fetched", true},
		{"comparison fails", "rev-list --count refs/remotes", "git could not compare master", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := synced(t, "git fetch -q origin master && git reset -q --hard origin/master")
			if c.theirs {
				f.arrive(t, "theirs.txt")
			}
			f.commit(t, filepath.Join(f.dir, master), "mine.txt", "mine")
			before := f.head(t, "master")
			if c.fails != "" {
				f.failGit(t, c.fails)
			}
			r := f.run(t, f.bkit, "root", "sync", "--no-tear", "--no-migrate")
			if r.code != 1 || !strings.Contains(r.err, "gt sync was not run: ") || !strings.Contains(r.err, c.want) {
				t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
			}
			if f.head(t, "master") != before || !f.exists(master+"/mine.txt") || f.exists("home/gt.log") {
				t.Error("the local commit was put at risk")
			}
			if c.fails != "" && !f.exists("home/git-failed") {
				t.Error("git never failed")
			}
		})
	}
}

// failGit makes the first git command whose arguments contain `args` fail.
func (f fixture) failGit(t *testing.T, args string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "bin/git", `#!/bin/sh
case "$*" in *"`+args+`"*) test -e "$HOME/git-failed" || { touch "$HOME/git-failed"; exit 128; } ;; esac
exec "`+real+`" "$@"
`, 0o755)
}

// Whatever gt does to master, the commit it had is named.
func TestSyncSaysWhenMasterWentBack(t *testing.T) {
	t.Parallel()
	f := synced(t, "git reset -q --hard master~1")
	f.arrive(t, "one.txt")
	f.git(t, filepath.Join(f.dir, master), "pull", "-q", "--ff-only", "origin", "master")
	before := f.head(t, "master")
	out := f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate")
	way := "git branch master-before-sync " + before
	mustContain(t, out, "master no longer has its commit "+before+"; `"+way+"`")
	f.git(t, filepath.Join(f.dir, master), strings.Fields(way)[1:]...)

	forward := synced(t, pull)
	forward.arrive(t, "one.txt")
	if out := forward.ok(t, forward.bkit, "sync", "--no-tear", "--no-migrate"); strings.Contains(out, "no longer has") {
		t.Errorf("a step forward was reported:\n%s", out)
	}
}

// What gt takes away is named with the way back, and that way works.
func TestSyncSaysHowToUndoWhatGraphiteDoes(t *testing.T) {
	t.Parallel()
	f := synced(t, "git branch -qD merged; git reset -q --hard")
	dir := filepath.Join(f.dir, master)
	f.git(t, dir, "branch", "merged", f.commitOn(t, "merged.txt"))
	was := f.head(t, "merged")
	f.write(t, master+"/backend/requirements.txt", "unsaved\n", 0o644)
	out := f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate")
	mustContain(t, out, "merged was deleted; `git branch merged "+was+"` brings it back")
	f.git(t, dir, "branch", "merged", was)
	saved := regexp.MustCompile("git stash apply ([0-9a-f]{40})").FindStringSubmatch(out)
	if saved == nil {
		t.Fatalf("no way back to the uncommitted change:\n%s", out)
	}
	f.git(t, dir, "stash", "apply", saved[1])
	if got := f.read(t, master+"/backend/requirements.txt"); got != "unsaved\n" {
		t.Errorf("got %q", got)
	}
	if list := f.git(t, dir, "stash", "list"); list != "" {
		t.Errorf("sync used the user's stash: %s", list)
	}
}

// commitOn makes a commit that no branch has, and returns it.
func (f fixture) commitOn(t *testing.T, file string) string {
	t.Helper()
	dir := filepath.Join(f.dir, master)
	f.git(t, dir, "checkout", "-q", "--detach")
	f.commit(t, dir, file, file)
	id := f.head(t, "HEAD")
	f.git(t, dir, "checkout", "-q", "master")
	return id
}

func TestSyncLeavesGraphiteOutWhereItIsNotSetUp(t *testing.T) {
	t.Parallel()
	f := synced(t, "exit 1")
	if err := os.Remove(filepath.Join(f.dir, master, ".git/.graphite_repo_config")); err != nil {
		t.Fatal(err)
	}
	f.arrive(t, "new.txt")
	mustContain(t, f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate"), "is not set up for Graphite")
	if f.exists("home/gt.log") || !f.exists(master+"/new.txt") {
		t.Error("ran gt, or did not update master")
	}
}

// With the real gt, which has no account here: a stack, a conflict and dirty checkouts all stay.
// It runs only when asked for, because it starts a program that can reach Graphite.
func TestSyncWithRealGraphiteLosesNothing(t *testing.T) {
	if os.Getenv("KIT_TEST_REAL_GT_SYNC") == "" {
		t.Skip("set KIT_TEST_REAL_GT_SYNC=1 to run the real gt sync")
	}
	t.Parallel()
	f := synced(t, "")
	// gt waits a minute for a proxy that does not answer.
	f.env = slices.DeleteFunc(f.env, func(v string) bool { return strings.Contains(v, "_PROXY=") })
	f.graphite(t)
	dir := filepath.Join(f.dir, master)
	low, high, clash := wt+"low", wt+"high", wt+"clash"
	for _, b := range [][2]string{{low, "master"}, {high, low}, {clash, "master"}} {
		f.git(t, dir, "worktree", "add", "-q", filepath.Join(f.dir, "root", b[0]), "-b", b[0], b[1])
		file := b[0] + ".txt"
		if b[0] == clash {
			file = "same.txt"
		}
		f.commit(t, filepath.Join(f.dir, "root", b[0]), file, b[0])
		f.gt(t, "root/"+b[0], "track", "--parent", b[1])
	}
	f.arrive(t, "same.txt")
	f.write(t, "root/"+high+"/wip.txt", "wip\n", 0o644)
	f.write(t, master+"/backend/requirements.txt", "unsaved\n", 0o644)
	before := f.branches(t)
	r := f.run(t, f.bkit, "root", "sync", "--no-tear", "--no-migrate")
	if r.code != 1 || !strings.Contains(r.err, "gt sync --no-interactive failed") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if after := f.branches(t); after != before {
		t.Errorf("branches went from\n%sto\n%s", before, after)
	}
	if f.read(t, "root/"+high+"/wip.txt") != "wip\n" || f.read(t, master+"/backend/requirements.txt") != "unsaved\n" {
		t.Error("an uncommitted change is gone")
	}
}

func TestSyncOffersWhatHasLanded(t *testing.T) {
	name := wt + "landed"
	f := synced(t, pull)
	dir := f.feature(t, name)
	f.push(t, dir, name)
	f.pr(t, name, "MERGED", "7")
	f.land(t, name)
	out := f.ok(t, f.bkit, "sync", "--no-migrate")
	mustContain(t, out, "found 1 merged/closed worktree(s)")
	mustContain(t, out, "run `kit wash --merged`")
	if !f.exists("root/" + name) {
		t.Fatal("washed without being asked")
	}
	s := f.open(t, "sync", "--no-migrate")
	s.wait(name)
	s.press("\x1b")
	s.wait("exit=")
	if !f.exists("root/" + name) {
		t.Fatal("escape washed it")
	}
	if out := f.ok(t, f.bkit, "sync", "--no-migrate", "--no-tear"); strings.Contains(out, "merged/closed") {
		t.Error("--no-tear still looked")
	}
}
