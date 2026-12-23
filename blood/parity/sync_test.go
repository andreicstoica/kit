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
heads) cat "$HOME/heads" 2>/dev/null || cat "$HOME/revision" ;;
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
		prepare    func(t *testing.T, f fixture)
	}{
		{"new migration", "1 new migration(s) on master", nil, 0, func(t *testing.T, f fixture) { f.arrive(t, "backend/api/migrations/versions/a4b8_add.py") }},
		{"behind", "master DB behind head", nil, 0, func(*testing.T, fixture) {}},
		{"at head", "already at head", nil, 0, func(t *testing.T, f fixture) { f.write(t, "home/revision", "a4b8 (head)\n", 0o644) }},
		{"skipped", "skipped (--no-migrate)", []string{"--no-migrate"}, 0, func(*testing.T, fixture) {}},
		{"other branch", "master on side, want master", nil, 0, func(t *testing.T, f fixture) { f.git(t, filepath.Join(f.dir, master), "checkout", "-qb", "side") }},
		{"failure", "✗ master DB migration failed", nil, 1, func(t *testing.T, f fixture) { f.write(t, "home/broken", "", 0o644) }},
		{"feature database", "refusing alembic", nil, 1, func(t *testing.T, f fixture) {
			f.write(t, master+"/backend/.env", "SQLALCHEMY_DATABASE_NAME=liftoff_x\n", 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var outs []string
			for _, bkit := range []bool{false, true} {
				f := synced(t, "test \"$(git branch --show-current)\" = master || exit 0\n"+pull)
				c.prepare(t, f)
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
	f.env = append(f.env, "SQLALCHEMY_DATABASE_NAME=liftoff_x", "SQLALCHEMY_DATABASE_URL=postgres://prod", "SQLALCHEMY_DATABASE_URI=postgres://prod", "DATABASE_URL=postgres://prod", "environment=production",
		"database_url=postgres://prod", "sqlalchemy_database_url=postgres://prod", "SQLALCHEMY_DATABASE_HOST=prod", "sqlalchemy_database_name=liftoff_x")
	// A log line on stderr says nothing about the revision. Go Kit takes it for one.
	f.write(t, "home/noisy", "", 0o644)
	mustContain(t, f.ok(t, f.bkit, "sync", "--no-tear"), "Running upgrade fake -> head")
	env := f.read(t, "home/alembic.env")
	mustContain(t, env, "SQLALCHEMY_DATABASE_NAME=liftoff\n")
	mustContain(t, env, "environment=dev\n")
	if strings.Contains(env, "prod") || strings.Contains(env, "liftoff_x") || strings.Contains(env, "PG") {
		t.Errorf("another database got through:\n%s", env)
	}
	// The two questions are asked at once, and the upgrade waits for both.
	at := f.dir + "/" + master + "/backend "
	ran := strings.Replace(f.read(t, "home/alembic.log"), at+"heads\n", "", 1)
	if ran != at+"current\n"+at+"upgrade head\n" {
		t.Errorf("ran %q", ran)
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
		if bkit && f.exists("home/alembic.log") {
			t.Error("migrated although gt sync failed")
		}
		// Now nothing moves, and nothing says so.
		if r := f.run(t, bin, "root", "sync", "--no-tear"); r.code != 1 || strings.Contains(r.out, "fast-forwarded") {
			t.Errorf("%s: exit %d\n%s%s", filepath.Base(bin), r.code, r.out, r.err)
		}
	}
}

// The backend reads these files too, so an address in one wins over the name that bkit passes.
func TestSyncMigratesOnlyTheDatabaseOnThisMachine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, line, key string }{
		{"backend/.env", "DATABASE_URL=postgresql://me:hunter2@prod/other", "DATABASE_URL"},
		{".env", "DATABASE_URL=postgresql://me:hunter2@prod/liftoff", "DATABASE_URL"},
		{"backend/.env", "sqlalchemy_database_url='postgresql://me:hunter2@localhost/other'", "SQLALCHEMY_DATABASE_URL"},
		{".env", "SQLALCHEMY_DATABASE_URI=hunter2", "SQLALCHEMY_DATABASE_URI"},
		{"backend/.env", "SQLALCHEMY_DATABASE_HOST=hunter2.example", "SQLALCHEMY_DATABASE_HOST"},
		{"backend/.env", "SQLALCHEMY_DATABASE_HOST=localhost\nDATABASE_URL=postgresql://me:hunter2@localhost:5432/liftoff", ""},
	} {
		t.Run(c.line, func(t *testing.T) {
			t.Parallel()
			f := synced(t, pull)
			f.write(t, master+"/"+c.file, c.line+"\n", 0o600)
			r := f.run(t, f.bkit, "root", "sync", "--no-tear")
			if strings.Contains(r.out+r.err, "hunter2") {
				t.Errorf("%s: printed a secret:\n%s%s", c.line, r.out, r.err)
			}
			if c.key == "" {
				if r.code != 0 || !f.exists("home/alembic.log") {
					t.Errorf("%s: exit %d\n%s%s", c.line, r.code, r.out, r.err)
				}
			} else if r.code != 1 || !strings.Contains(r.err, "refusing alembic: "+c.key+" in master's "+c.file) || f.exists("home/alembic.log") {
				t.Errorf("%s: exit %d\n%s%s", c.line, r.code, r.out, r.err)
			}
		})
	}
}

// The migrations can have several heads, and the database must be at each of them.
func TestSyncMigratesUntilEveryHead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, current, heads string
		done                 bool
	}{
		{"empty", "", "aaa111 (head)\n", false},
		{"one behind", "aaa111 (head)\nbbb222\n", "aaa111 (head)\nccc333 (head)\n", false},
		{"one never seen", "aaa111 (head)\n", "aaa111 (head)\nccc333 (head)\n", false},
		{"both", "ccc333 (head)\naaa111 (head)\n", "aaa111 (head)\nccc333 (head)\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := synced(t, pull)
			f.write(t, "home/revision", c.current, 0o644)
			f.write(t, "home/heads", c.heads, 0o644)
			out := f.ok(t, f.bkit, "sync", "--no-tear")
			if strings.Contains(out, "already at head") != c.done || strings.Contains(f.read(t, "home/alembic.log"), "upgrade head") == c.done {
				t.Errorf("%s:\n%s", c.name, out)
			}
		})
	}
}

// Go Kit: TestNewMigrations and TestNewMigrationsSkipsNonFastForward.
func TestSyncListsNewMigrations(t *testing.T) {
	t.Parallel()
	const dir = "backend/api/migrations/versions/"
	list := regexp.MustCompile(`(?m)^\s*(\S+\.py)$`)
	names := func(out string) string {
		var all []string
		for _, m := range list.FindAllStringSubmatch(out, -1) {
			all = append(all, m[1])
		}
		return strings.Join(all, " ")
	}
	var f fixture
	fresh := func(script string) {
		f = synced(t, script)
		f.arrive(t, dir+"old.py")
		f.git(t, filepath.Join(f.dir, master), "pull", "-q", "--ff-only", "origin", "master")
	}
	fresh(pull)
	for _, file := range []string{dir + "new.py", dir + "__init__.py", dir + "notes.txt", "backend/api/other.py", "elsewhere/moved.py"} {
		f.arrive(t, file)
	}
	queue := filepath.Join(f.dir, "arrivals")
	f.commit(t, queue, dir+"old.py", "edited")
	f.git(t, queue, "push", "-q", "origin", "HEAD:master")
	if out := f.ok(t, f.bkit, "sync", "--no-tear"); names(out) != "new.py" {
		t.Errorf("got %q in\n%q", names(out), out)
	}

	fresh(pull)
	f.arrive(t, dir+"new.py")
	f.arrive(t, "elsewhere/moved.py")
	f.env = append(f.env, "KIT_ALEMBIC_VERSIONS_DIR=elsewhere")
	if got := names(f.ok(t, f.bkit, "sync", "--no-tear")); got != "moved.py" {
		t.Errorf("another folder: got %q", got)
	}

	fresh("git reset -q --hard master~1 && mkdir -p " + dir + " && touch " + dir + "other.py && git add backend && git commit -qm other && git push -qf origin master")
	if out := f.ok(t, f.bkit, "sync", "--no-tear"); names(out) != "" || !strings.Contains(out, "master DB behind head") {
		t.Errorf("listed files after a step that was not forward:\n%s", out)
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
			if c.name == "comparison fails" {
				// It asks again after a fetch.
				script := f.read(t, "bin/git")
				f.write(t, "bin/git", strings.Replace(script, `test -e "$HOME/git-failed" || `, "", 1), 0o755)
			}
			r := f.run(t, f.bkit, "root", "sync", "--no-tear")
			if r.code != 1 || !strings.Contains(r.err, "gt sync was not run: ") || !strings.Contains(r.err, c.want) {
				t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
			}
			if f.head(t, "master") != before || !f.exists(master+"/mine.txt") || f.exists("home/gt.log") {
				t.Error("the local commit was put at risk")
			}
			if f.exists("home/alembic.log") {
				t.Error("migrated a master that was not synced")
			}
			if c.fails != "" && !f.exists("home/git-failed") {
				t.Error("git never failed")
			}
		})
	}
}

// Only a master that seems to be ahead is worth a fetch before gt, which fetches by itself.
func TestSyncFetchesFirstOnlyWhenMasterSeemsAhead(t *testing.T) {
	t.Parallel()
	f := synced(t, pull)
	f.git(t, filepath.Join(f.dir, master), "fetch", "-q", "origin", "master")
	f.arrive(t, "theirs.txt")
	f.failGit(t, "fetch origin")
	f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate")
	if f.exists("home/git-failed") || !f.exists("home/gt.log") {
		t.Error("it fetched before gt did")
	}

	// Pushed from here, but the last fetch was before that.
	f = synced(t, pull)
	dir := filepath.Join(f.dir, master)
	old := f.head(t, "master")
	f.commit(t, dir, "mine.txt", "mine")
	f.git(t, dir, "push", "-q", "origin", "master")
	f.git(t, dir, "update-ref", "refs/remotes/origin/master", old)
	f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate")
	if !f.exists("home/gt.log") {
		t.Error("refused although origin has the commit")
	}
}

// Origin can drop a commit that master got from it. Its migration must not reach the database.
func TestSyncDoesNotMigrateWhatOriginDropped(t *testing.T) {
	t.Parallel()
	f := synced(t, "git fetch -q origin master")
	dir := filepath.Join(f.dir, master)
	if err := os.MkdirAll(filepath.Join(dir, "backend/api/migrations/versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.commit(t, dir, "backend/api/migrations/versions/a4b8_add.py", "add")
	f.git(t, dir, "push", "-q", "origin", "master")
	f.git(t, filepath.Join(f.dir, "origin.git"), "update-ref", "refs/heads/master", f.head(t, "master~1"))
	r := f.run(t, f.bkit, "root", "sync", "--no-tear")
	if r.code != 1 || !strings.Contains(r.err, "master still has 1 commit that origin does not have") || f.exists("home/alembic.log") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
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

// The same file is still modified afterwards, but not in the same way.
func TestSyncSeesThatAnUncommittedChangeWasReplaced(t *testing.T) {
	t.Parallel()
	const file = master + "/backend/requirements.txt"
	for script, lost := range map[string]bool{"echo other > backend/requirements.txt": true, pull: false} {
		f := synced(t, script)
		f.arrive(t, "theirs.txt")
		f.write(t, file, "unsaved\n", 0o644)
		out := f.ok(t, f.bkit, "sync", "--no-tear", "--no-migrate")
		if strings.Contains(out, "git stash apply ") != lost {
			t.Errorf("%s:\n%s", script, out)
		}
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
func TestSyncWithRealGraphiteLosesNothing(t *testing.T) {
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
	t.Parallel()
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

// A worktree that bkit cannot wash is no reason to run `wash --merged`.
func TestSyncDoesNotCountWhatCannotBeWashed(t *testing.T) {
	t.Parallel()
	f := synced(t, pull)
	dir := filepath.Join(f.dir, master)
	f.git(t, dir, "checkout", "-qb", "side")
	f.git(t, dir, "worktree", "add", "-q", filepath.Join(f.dir, "root", wt+"holds"), "master")
	out := f.ok(t, f.bkit, "sync", "--no-migrate")
	mustContain(t, out, wt+"holds has master checked out, which kit never deletes")
	if strings.Contains(out, "merged/closed") || strings.Contains(out, "--merged") {
		t.Errorf("offered to wash it:\n%s", out)
	}
}

// What is left of other worktrees is still offered for cleaning when a wash fails.
func TestSyncGoesOnAfterAFailedWash(t *testing.T) {
	t.Parallel()
	name := wt + "landed"
	f := synced(t, pull)
	dir := f.feature(t, name)
	f.push(t, dir, name)
	f.pr(t, name, "MERGED", "7")
	f.land(t, name)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+wt+"lost]\nslot = 59\n", 0o600)
	// Without an answer about databases, reconcile would leave the record alone and not ask.
	f.postgres(t)
	f.failGit(t, "worktree remove")
	s := f.open(t, "sync", "--no-migrate")
	s.wait(name)
	s.press("\r")
	s.wait("Branches on GitHub stay.")
	s.press("\r")
	s.wait("not completely washed")
	s.press("\r")
	s.wait(wt + "lost")
	s.wait("[y/N]")
	s.press("n\r")
	s.end(1)
	mustContain(t, s.text(), "wash --merged did not finish")
}
