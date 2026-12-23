package parity

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The cases in this file come from a review that found bkit deleting, or offering to delete, what
// it should have kept, and getting stuck where a second run should have finished.

// refuses runs wash and checks that it fails with why and leaves path alone.
func (f fixture) refuses(t *testing.T, name, why, path string) {
	t.Helper()
	r := f.run(t, f.bkit, "root", "wash", name, "--yes")
	if r.code != 1 || !strings.Contains(r.out+r.err, why) {
		t.Errorf("wash %s: exit %d, without %q\n%s%s", name, r.code, why, r.out, r.err)
	}
	if !f.exists(path) {
		t.Errorf("wash %s removed %s", name, path)
	}
}

// set adds lines to a worktree's record.
func (f fixture) set(t *testing.T, name, lines string) {
	t.Helper()
	head := "[worktrees." + name + "]\n"
	c := f.read(t, "state/config.toml")
	if !strings.Contains(c, head) {
		t.Fatalf("no record of %s in\n%s", name, c)
	}
	f.write(t, "state/config.toml", strings.Replace(c, head, head+lines+"\n", 1), 0o600)
}

func (f fixture) shared(t *testing.T, name string) string {
	t.Helper()
	f.ok(t, f.bkit, "design", name, "--db", "shared")
	return filepath.Join(f.dir, "root", name)
}

func TestWashNeverTakesAnotherWorktree(t *testing.T) {
	t.Parallel()
	f := repo(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	alpha, beta := wt+"alpha", wt+"beta"
	a := f.shared(t, alpha)
	f.ok(t, f.bkit, "design", beta, "--db", "none")
	f.git(t, master, "worktree", "remove", "--force", a)
	f.git(t, filepath.Join(f.dir, "root", beta), "checkout", "-q", alpha)

	// Beta has alpha's branch checked out, which does not make it alpha.
	f.refuses(t, alpha, "Postgres did not answer", "root/"+beta+"/backend")
	// Finishing alpha's cleanup leaves the branch that beta uses.
	f.set(t, alpha, "cleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = true }")
	f.ok(t, f.bkit, "wash", alpha, "--yes")
	if !f.exists("root/"+beta+"/backend") || !strings.Contains(f.branches(t), alpha+" ") {
		t.Error("it removed what beta uses")
	}
	mustContain(t, f.read(t, "state/config.toml"), beta)

	// A repository that someone put in a worktree's place.
	other := wt + "other"
	dir := f.shared(t, other)
	if err := os.Rename(dir, dir+"-was"); err != nil {
		t.Fatal(err)
	}
	f.git(t, f.dir, "init", "-q", dir)
	f.commit(t, dir, "secret.txt", "precious")
	f.refuses(t, other, "repository of its own", "root/"+other+"/secret.txt")
	if strings.Contains(f.record(t, other), "cleanup_pending") {
		t.Error("it began the cleanup")
	}
}

func TestWashDoesNotTrustACustomMerge(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "merge"
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, master, "config", "merge.ours.driver", "true")
	f.git(t, master, "config", "merge.default", "ours")
	f.commit(t, master, "a.txt", "one")
	f.git(t, master, "push", "-q", "origin", "HEAD:master")
	dir := f.shared(t, name)
	f.commit(t, dir, "a.txt", "unmerged work")
	f.commit(t, master, "a.txt", "another change")
	f.git(t, master, "push", "-q", "origin", "HEAD:master")
	f.refuses(t, name, "could not check", "root/"+name+"/a.txt")
}

func TestWashAsksPostgresAboutUnknownDatabases(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "env"
	f.shared(t, name)
	env := "root/" + name + "/backend/.env"
	f.write(t, env, "SQLALCHEMY_DATABASE_NAME=\n", 0o600)
	f.refuses(t, name, "Postgres did not answer", "root/"+name+"/backend")
	if err := os.Remove(filepath.Join(f.dir, env)); err != nil {
		t.Fatal(err)
	}
	f.refuses(t, name, "Postgres did not answer", "root/"+name+"/backend")

	// Postgres knows. The database outlives settings that no longer name it.
	f.postgres(t)
	f.database(t, owned(name), 7)
	f.refuses(t, name, "nothing proves that it belongs to", "root/"+name+"/backend")
	if err := os.Remove(filepath.Join(f.dir, "home/databases", owned(name))); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)

	// The names a-b and a_b lead to one database.
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+wt+"a_b]\nslot = 85\ndatabase_deferred = true\n", 0o600)
	r := f.run(t, f.bkit, "root", "design", wt+"a-b", "--db", "none")
	if r.code != 1 || !strings.Contains(r.out+r.err, "is reserved by worktree") || f.exists("root/"+wt+"a-b") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
}

func TestWashKeepsWhatAnEarlierRunDecided(t *testing.T) {
	t.Parallel()
	f := repo(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")

	// Go Kit was told to keep the saved tabs.
	name := wt + "tabs"
	f.shared(t, name)
	if err := os.MkdirAll(filepath.Join(f.dir, "home/.config/gtab"), 0o755); err != nil {
		t.Fatal(err)
	}
	tabs := "home/.config/gtab/" + name + ".applescript"
	f.write(t, tabs, "", 0o644)
	f.set(t, name, "cleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = false }")
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	if !f.exists(tabs) {
		t.Error("it removed the saved tabs")
	}

	// No branch was checked out, so the one with the same name is not part of it. The first run
	// stops after the folder, because the config cannot be written.
	name = wt + "detached"
	dir := f.shared(t, name)
	f.commit(t, dir, "work.txt", "work")
	f.git(t, dir, "checkout", "-q", "--detach", "origin/master")
	f.write(t, "run/"+name+"/app.pid", "999999\n", 0o644)
	f.set(t, name, `rex_session_id = "abc"`)
	f.use(t, "rex")
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"abc","label":"x","windows":[]}]}`, 0o600)
	f.write(t, "home/rex-keep", "", 0o600)
	f.refuses(t, name, "Run `bkit wash", "root/"+name)
	f.git(t, master, "worktree", "remove", "--force", dir)
	c := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", strings.Replace(c, "rex_session_id = \"abc\"\n", "", 1), 0o600)
	f.ok(t, f.bkit, "wash", name, "--yes")
	mustContain(t, f.branches(t), name)
	if strings.Contains(f.read(t, "state/config.toml"), name) {
		t.Error("the config still has it")
	}
}

func TestWashIsNeverStuck(t *testing.T) {
	t.Parallel()
	f := repo(t)
	// No port slot, a dead process on record, and a folder among the logs with a link in it.
	name := wt + "stuck"
	f.shared(t, name)
	c := f.record(t, name)
	f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), c, strings.Replace(c, "slot = ", "slot = 0 # ", 1), 1), 0o600)
	f.write(t, "run/"+name+"/app.pid", "999999\n", 0o644)
	if err := os.MkdirAll(filepath.Join(f.dir, "run", name, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "run/"+name+"/nested/file", "", 0o644)
	if err := os.Symlink(filepath.Join(f.dir, "root/liftoff-app-master"), filepath.Join(f.dir, "run", name, "nested/link")); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)

	// A terminal session is no reason to refuse from a folder that only starts with the same name.
	name = wt + "fix"
	f.shared(t, name)
	f.shared(t, name+"-two")
	f.set(t, name, `rex_session_id = "abc"`)
	f.use(t, "rex")
	// Rex does not say whose pane this is.
	lost := f
	lost.env = append(slices.Clone(f.env), "REX_BLOCK=block:abc")
	f.knob(t, "rex-down", true)
	if r := lost.run(t, f.bkit, "root/"+name, "wash", name, "--yes"); r.code != 1 || !strings.Contains(r.out+r.err, "from outside") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	f.knob(t, "rex-down", false)
	if r := f.run(t, f.bkit, "root/"+name+"-two", "wash", name, "--yes"); r.code != 0 {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}

	// The pane belongs to a session, whichever folder it is in.
	name += "-two"
	f.set(t, name, `rex_session_id = "own"`)
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"own","label":"x","windows":[]},{"session_id":"other","label":"y","windows":[]}]}`, 0o600)
	inside := f
	inside.env = append(slices.Clone(f.env), "REX_BLOCK=block:own")
	if r := inside.run(t, f.bkit, "root", "wash", name, "--yes"); r.code != 1 || !strings.Contains(r.out+r.err, "from another session") || !f.exists("root/"+name) {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	f.didNot(t, "rex kill")
	outside := f
	outside.env = append(slices.Clone(f.env), "REX_BLOCK=block:other")
	outside.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	mustContain(t, f.calls(t), "rex kill own")
	f.shared(t, name)
	name = wt + "fix"

	// With the folder gone too, the record still says which session to close.
	name += "-two"
	f.set(t, name, "rex_session_id = \"abc\"\ncleanup = { drop_db = false, remove_gtab = true }")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"abc","label":"x","windows":[]}]}`, 0o600)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	mustContain(t, f.calls(t), "rex kill abc")

	// A name that `design` would not allow.
	name = wt + "v1.2_x"
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, master, "worktree", "add", "-q", filepath.Join(f.dir, "root", name), "-b", name)
	f.write(t, "root/"+name+"/backend/.env", "SQLALCHEMY_DATABASE_NAME=liftoff\n", 0o600)
	f.ok(t, f.bkit, "wash", name, "--yes")
	if f.exists("root/" + name) {
		t.Error("it is still there")
	}
}

func TestWashAndTheRestOfTheStack(t *testing.T) {
	t.Parallel()
	f := repo(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")

	// Asking gt anything sets it up, so a repository without Graphite must not be asked.
	plain := wt + "plain"
	f.write(t, "bin/gt", "#!/bin/sh\ntouch "+f.dir+"/asked\n", 0o755)
	f.ok(t, f.bkit, "design", plain, "--db", "shared", "--no-graphite")
	f.ok(t, f.bkit, "wash", plain, "--yes")
	f.gone(t, plain)
	if f.exists("asked") {
		t.Error("it ran gt in a repository without Graphite")
	}

	f.graphite(t)
	low, held, above, free, top := wt+"low", wt+"held", wt+"above", wt+"free", wt+"top"
	f.feature(t, low)
	for _, b := range [][2]string{{held, low}, {above, held}, {free, low}, {top, free}} {
		dir := filepath.Join(f.dir, "root", b[0])
		f.git(t, master, "worktree", "add", "-q", dir, "-b", b[0], b[1])
		f.commit(t, dir, b[0]+".txt", b[0])
		f.gt(t, "root/"+b[0], "track", "--parent", b[1])
	}
	for _, b := range []string{above, free, top} {
		f.git(t, master, "worktree", "remove", filepath.Join(f.dir, "root", b))
	}
	f.git(t, master, "checkout", "-q", "-b", "elsewhere")
	f.land(t, low)

	// The folder went in an earlier run. The plan still names the stack, and only the branches that
	// Graphite will rewrite.
	f.git(t, master, "worktree", "remove", "--force", filepath.Join(f.dir, "root", low))
	f.set(t, low, "cleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = true }")
	r := f.run(t, f.bkit, "root", "wash", low)
	mustContain(t, r.out, "It also restacks "+free+", "+top+",")
	if strings.Contains(r.out, above) {
		t.Errorf("it names a branch that Graphite leaves alone\n%s", r.out)
	}
	f.ok(t, f.bkit, "wash", low, "--yes")
	f.gone(t, low)
	// The restacked branches sit on the main that has the landed work.
	if files := f.git(t, master, "ls-tree", "-r", "--name-only", top); !strings.Contains(files, low+".txt") || !strings.Contains(files, free+".txt") {
		t.Errorf("%s has\n%s", top, files)
	}

	// Graphite fails while the folder is already gone. Git finishes, and bkit says what is left.
	f.git(t, master, "worktree", "remove", "--force", filepath.Join(f.dir, "root", held))
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+held+"]\nbranch = \""+held+"\"\npath = \""+filepath.Join(f.dir, "root", held)+"\"\ncleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = true }\n", 0o600)
	f.land(t, held)
	if err := os.Remove(filepath.Join(f.dir, "bin/gt")); err != nil {
		t.Fatal(err)
	}
	f.write(t, "bin/gt", "#!/bin/sh\nexit 1\n", 0o755)
	mustContain(t, f.ok(t, f.bkit, "wash", held, "--yes"), "Graphite may still list "+held)
	f.gone(t, held)
}

// Closing the session ends the wash, so it comes after everything else, and not after a failure.
func TestWashFromInsideItsOwnSession(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.use(t, "rex")
	name := wt + "within"
	f.shared(t, name)
	f.set(t, name, `rex_session_id = "own"`)
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"own","label":"x","windows":[]},{"session_id":"other","label":"y","windows":[]}]}`, 0o600)
	f.env = append(f.env, "REX_BLOCK=block:own")
	f.write(t, "bin/osascript", "#!/bin/sh\necho \"notified $*\" >> \"$HOME/calls\"\n", 0o755)

	f.write(t, "home/rex-fail-panes", "", 0o600)
	s := f.open(t, "wash", name)
	s.wait("this one at the very end")
	s.press("\r")
	s.wait("enter exit")
	s.press("\r")
	s.end(1)
	// Said once more after the screen, as the error, and nothing beside it.
	if _, after, _ := strings.Cut(s.text(), "ERROR"); !strings.Contains(after, "was not completely washed") || strings.Contains(s.text(), "did not finish") {
		t.Errorf("%s", s.text())
	}
	f.didNot(t, "rex kill")
	if !f.exists("root/" + name) {
		t.Fatal("the folder went although a step before it failed")
	}

	s = f.open(t, "wash", name)
	s.wait("this one at the very end")
	s.press("\r")
	s.wait("enter close this session")
	f.gone(t, name)
	f.didNot(t, "rex kill")
	s.press("\r")
	s.end(0)
	calls := f.calls(t)
	panes, told, kill := strings.LastIndex(calls, "rex other panes block:own"), strings.Index(calls, "washed "+name), strings.Index(calls, "rex kill own")
	if panes < 0 || told < panes || kill < told || strings.Contains(calls, "kill other") {
		t.Errorf("out of order:\n%s", calls)
	}
}
