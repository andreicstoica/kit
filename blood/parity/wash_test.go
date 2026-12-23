package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// feature creates a worktree with one commit of its own and returns its folder.
func (f fixture) feature(t *testing.T, name string) string {
	t.Helper()
	f.ok(t, f.bkit, "design", name, "--db", "shared")
	dir := filepath.Join(f.dir, "root", name)
	f.commit(t, dir, name+".txt", name)
	return dir
}

func (f fixture) commit(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git(t, dir, "add", file)
	f.git(t, dir, "commit", "-qm", "add "+file)
}

// land puts a branch on origin's master the way a merge queue does: as a new commit, after someone
// else's. Nothing in the local repository hears of it.
func (f fixture) land(t *testing.T, branch string) {
	t.Helper()
	queue := filepath.Join(f.dir, "queue")
	if err := os.RemoveAll(queue); err != nil {
		t.Fatal(err)
	}
	f.git(t, f.dir, "clone", "-q", "origin.git", "queue")
	f.commit(t, queue, "other-"+branch+".txt", "someone else")
	f.git(t, queue, "fetch", "-q", filepath.Join(f.dir, "root/liftoff-app-master"), branch)
	f.git(t, queue, "merge", "-q", "--squash", "FETCH_HEAD")
	f.git(t, queue, "commit", "-qm", "landed "+branch+" (#1)")
	f.git(t, queue, "push", "-q", "origin", "HEAD:master")
}

// graphite swaps the fake gt for the real one, with its own home folder.
func (f fixture) graphite(t *testing.T) {
	t.Helper()
	gt, err := exec.LookPath("gt")
	if err != nil {
		t.Skip("gt is not installed")
	}
	if err := os.Remove(filepath.Join(f.dir, "bin/gt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gt, filepath.Join(f.dir, "bin/gt")); err != nil {
		t.Fatal(err)
	}
	f.gt(t, "root/liftoff-app-master", "init", "--trunk", "master")
}

func (f fixture) gt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(filepath.Join(f.dir, "bin/gt"), append(args, "--no-interactive")...)
	cmd.Dir, cmd.Env = filepath.Join(f.dir, dir), f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gt %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (f fixture) exists(path string) bool {
	_, err := os.Lstat(filepath.Join(f.dir, path))
	return err == nil
}

func (f fixture) branches(t *testing.T) string {
	t.Helper()
	return f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")
}

// gone checks that nothing is left of a worktree, and that master lost nothing.
func (f fixture) gone(t *testing.T, name string) {
	t.Helper()
	for _, p := range []string{"root/" + name, "run/" + name} {
		if f.exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	if strings.Contains(f.branches(t), name+" ") {
		t.Errorf("branch %s is still there", name)
	}
	if strings.Contains(f.read(t, "state/config.toml"), name) {
		t.Errorf("the config still has %s", name)
	}
	if !f.exists("root/liftoff-app-master/frontend/app/node_modules/x") {
		t.Error("master's node_modules lost its contents")
	}
	mustContain(t, f.read(t, "state/config.toml"), wt+"old")
	f.ok(t, f.kit, "slots")
}

func TestWashAfterAMergeQueue(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.graphite(t)
	low, mid, high, loose := wt+"low", wt+"mid", wt+"high", wt+"loose"
	f.feature(t, low)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	stack := func(name, on string) {
		f.git(t, master, "worktree", "add", "-q", filepath.Join(f.dir, "root", name), "-b", name, on)
		f.commit(t, filepath.Join(f.dir, "root", name), name+".txt", name)
		f.gt(t, "root/"+name, "track", "--parent", on)
	}
	stack(mid, low)
	stack(high, mid)
	stack(loose, low)
	f.git(t, master, "worktree", "remove", filepath.Join(f.dir, "root", loose))

	// Before it lands, washing would lose work.
	if r := f.run(t, f.bkit, "root", "wash", low, "--yes"); r.code != 1 || !strings.Contains(r.out, "1 commit not in master") {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	f.land(t, low)
	before := f.branches(t)
	out := f.ok(t, f.bkit, "wash", low, "--yes")
	mustContain(t, out, "Restacked "+loose)
	f.gone(t, low)

	// Graphite forgot the branch, and the rest of the stack moved down without new commits.
	if log := f.gt(t, "root/liftoff-app-master", "log", "short"); strings.Contains(log, low) || !strings.Contains(log, mid) {
		t.Errorf("Graphite lists\n%s", log)
	}
	for name, parent := range map[string]string{mid: "master", high: mid} {
		if got := strings.TrimSpace(f.gt(t, "root/"+name, "parent")); got != parent {
			t.Errorf("the parent of %s is %q", name, got)
		}
		for _, line := range strings.Split(before, "\n") {
			if strings.HasPrefix(line, name+" ") {
				mustContain(t, f.branches(t), line)
			}
		}
	}

	// A restack then drops the commit that landed under another ID.
	f.git(t, master, "merge", "-q", "--ff-only", "origin/master")
	f.gt(t, "root/"+mid, "restack")
	if n := strings.TrimSpace(f.git(t, master, "rev-list", "--count", "origin/master.."+mid)); n != "1" {
		t.Errorf("%s has %s commits of its own after a restack", mid, n)
	}
}

func TestWashKeepsUnsavedWork(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "late"
	dir := f.feature(t, name)
	f.land(t, name)
	state, tips := f.read(t, "state/config.toml"), f.branches(t)
	refuse := func(why string) {
		t.Helper()
		r := f.run(t, f.bkit, "root", "wash", name, "--yes")
		if r.code != 1 || !strings.Contains(r.out+r.err, why) {
			t.Fatalf("exit %d, without %q\n%s", r.code, why, r.out)
		}
		if f.read(t, "state/config.toml") != state {
			t.Error("the config changed")
		}
	}
	// A file that was never added, and then a commit made after the merge.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	refuse("1 uncommitted change will be lost")
	if f.branches(t) != tips {
		t.Error("a branch changed")
	}
	f.commit(t, dir, "notes.txt", "after the merge")
	refuse("not in master")

	// Without --yes nothing happens either way.
	f.git(t, dir, "reset", "-q", "--hard", "HEAD~1")
	if r := f.run(t, f.bkit, "root", "wash", name); r.code != 1 || !f.exists("root/"+name) {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
}

func TestWashLeavesWhatGoLeaves(t *testing.T) {
	name := wt + "gone"
	var left [2]string
	for i := range 2 {
		f := repo(t)
		f.ok(t, f.bkit, "design", name, "--db", "shared")
		if err := os.MkdirAll(filepath.Join(f.dir, "home/.config/gtab"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.write(t, "home/.config/gtab/"+name+".applescript", "", 0o644)
		f.write(t, "home/.config/gtab/other.applescript", "", 0o644)
		// The name that layouts had before.
		f.write(t, "home/.config/gtab/liftoff-"+name+".applescript", "", 0o644)
		f.write(t, "run/"+name+"/app.log", "x\n", 0o644)
		if i == 0 {
			f.postgres(t)
			k := f
			k.bkit = f.kit
			k.env = append(k.env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1")
			s := k.open(t, "wash", name)
			s.wait("enter wash workspace")
			s.press("\r")
			s.wait("washed.")
			s.press("\r")
			s.end(0)
		} else {
			f.ok(t, f.bkit, "wash", name, "--yes")
		}
		f.gone(t, name)
		if f.exists("home/.config/gtab/liftoff-" + name + ".applescript") {
			t.Errorf("run %d left the old layout behind", i)
		}
		for _, dir := range []string{"root", "run", "home/.config/gtab"} {
			entries, err := os.ReadDir(filepath.Join(f.dir, dir))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				left[i] += dir + "/" + e.Name() + "\n"
			}
		}
		left[i] += f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "list", "--porcelain")
		left[i] = strings.ReplaceAll(left[i], f.dir, "DIR")
	}
	cut := func(s string) string { return stampedHead.ReplaceAllString(s, "HEAD") }
	if cut(left[0]) != cut(left[1]) {
		t.Errorf("left behind\nkit:\n%s\nbkit:\n%s", left[0], left[1])
	}
}

func TestWashRefusesWhatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "mine"
	dir := f.feature(t, name)
	f.land(t, name)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	refuse := func(name, why string) {
		t.Helper()
		r := f.run(t, f.bkit, "root", "wash", name, "--yes")
		if r.code != 1 || !strings.Contains(r.out+r.err, why) {
			t.Errorf("wash %s: exit %d, without %q\n%s%s", name, r.code, why, r.out, r.err)
		}
		if !f.exists("root/"+wt+"mine/backend") || !f.exists("root/liftoff-app-master/backend") {
			t.Fatal("it removed a folder")
		}
	}
	refuse("master", "master checkout")
	refuse(wt+"ghost", "not found")

	config := f.read(t, "state/config.toml")
	record := func(line string) {
		f.write(t, "state/config.toml", strings.Replace(config, "[worktrees."+name+"]\n", "[worktrees."+name+"]\n"+line+"\n", 1), 0o644)
	}
	f.postgres(t)
	// Another worktree's, master's, and one that has nothing to do with Kit.
	record(`database_name = "` + owned(wt+"old") + `"`)
	refuse(name, "also claimed by "+wt+"old")
	for _, db := range []string{"liftoff", "postgres"} {
		record(`database_name = "` + db + `"`)
		refuse(name, "not a worktree's own database")
	}
	f.write(t, "state/config.toml", config, 0o644)

	env := f.read(t, "root/"+name+"/backend/.env")
	f.write(t, "root/"+name+"/backend/.env", "SQLALCHEMY_DATABASE_NAME=liftoff_"+strings.ReplaceAll(name, "-", "_")+"\n", 0o600)
	f.database(t, owned(name), 7)
	refuse(name, "only its name says that it belongs")
	f.write(t, "home/server-down", "", 0o600)
	refuse(name, "Postgres did not answer")
	if err := os.Remove(filepath.Join(f.dir, "home/server-down")); err != nil {
		t.Fatal(err)
	}
	f.write(t, "root/"+name+"/backend/.env", env, 0o600)

	f.git(t, master, "worktree", "lock", dir)
	refuse(name, "is locked")
	f.git(t, master, "worktree", "unlock", dir)

	// A folder that Git does not know, and one whose record names another worktree's folder.
	if err := os.MkdirAll(filepath.Join(f.dir, "root", wt+"plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	refuse(wt+"plain", "does not know it")
	f.write(t, "state/config.toml", config+"\n[worktrees."+wt+"thief]\nslot = 9\npath = \""+dir+"\"\n", 0o644)
	refuse(wt+"thief", "belongs to "+name)
	f.write(t, "state/config.toml", config, 0o644)

	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
}

func TestWashCanBeFinishedLater(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "twice"
	f.ok(t, f.bkit, "design", name, "--db", "shared")
	config := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", strings.Replace(config, "[worktrees."+name+"]\n", "[worktrees."+name+"]\nrex_session_id = \"abc\"\n", 1), 0o644)
	f.use(t, "rex")
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"abc","label":"x","windows":[]}]}`, 0o600)

	// The terminal session does not close, so the folder must stay.
	f.write(t, "home/rex-keep", "", 0o600)
	if r := f.run(t, f.bkit, "root", "wash", name, "--yes"); r.code != 1 || !f.exists("root/"+name+"/backend") {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, f.record(t, name), "cleanup_pending = true")
	// Closing it for real also forgets it.
	if err := os.Remove(filepath.Join(f.dir, "home/rex-keep")); err != nil {
		t.Fatal(err)
	}

	// Then the branch cannot be deleted. The folder is already gone.
	lock := "root/liftoff-app-master/.git/refs/heads/" + name + ".lock"
	f.write(t, lock, "", 0o644)
	if r := f.run(t, f.bkit, "root", "wash", name, "--yes"); r.code != 1 || f.exists("root/"+name) {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, f.record(t, name), "cleanup_pending = true")
	mustContain(t, f.branches(t), name)
	if err := os.Remove(filepath.Join(f.dir, lock)); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	mustContain(t, f.calls(t), "rex kill abc")
}

func TestWashScreen(t *testing.T) {
	f := repo(t)
	name := wt + "form"
	dir := f.feature(t, name)
	f.ok(t, f.bkit, "play", name, "--only", "app,celery")
	if len(f.living(name)) == 0 {
		t.Fatal("nothing runs")
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// Leaving at the question changes nothing.
	s := f.open(t, "wash", name)
	s.wait("notes.txt")
	s.press("\r")
	s.wait("for good.")
	s.press("\x1b")
	s.end(0)
	mustContain(t, s.text(), "nothing was removed")
	if len(f.living(name)) == 0 || !f.exists("root/"+name+"/notes.txt") {
		t.Fatal("it removed something")
	}

	s = f.open(t)
	s.wait("what do you want to do?")
	s.press("8")
	s.wait("pick a worktree")
	s.press("/form\r\r")
	s.wait("1 commit not in master")
	s.press("\r")
	s.wait("for good.")
	s.press("\r")
	s.wait("is washed")
	s.press("\r")
	s.end(0)
	mustContain(t, s.text(), "git branch "+name)
	f.gone(t, name)
	if left := f.living(name); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
}
