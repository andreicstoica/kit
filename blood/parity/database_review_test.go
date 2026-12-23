package parity

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What a review of the databases found, and the Go tests that were still missing.

func TestALiveDatabaseIsNeverNothing(t *testing.T) {
	t.Parallel()
	name := wt + "live"
	keeps := func(t *testing.T, f fixture, why ...string) {
		t.Helper()
		for _, args := range [][]string{{"wash", name}, {"wash", name, "--yes"}} {
			out := f.fails(t, "Its database "+owned(name)+" is dropped, with everything in it.", args...)
			for _, w := range why {
				mustContain(t, out, w)
			}
			if strings.Contains(out, "nothing would be lost") {
				t.Errorf("it calls a database nothing:\n%s", out)
			}
		}
		if f.dropped() || !f.exists("root/"+name+"/backend") {
			t.Error("it began to remove it")
		}
	}
	t.Run("without commits", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		keeps(t, f, "no commits of its own show that the work is done")
		s := f.open(t, "wash", name)
		s.wait("no commits of its own")
		s.press("\r")
		s.wait("enter again")
		if f.dropped() {
			t.Fatal("one enter dropped it")
		}
		s.press("\r")
		s.wait("is washed")
		s.press("\r")
		s.end(0)
		f.gone(t, name)
	})
	t.Run("commits that change nothing", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.git(t, filepath.Join(f.dir, "root", name), "commit", "-q", "--allow-empty", "-m", "start")
		keeps(t, f, "no commits of its own show that the work is done")
	})
	t.Run("next to other losses", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.commit(t, filepath.Join(f.dir, "root", name), "a.txt", "work")
		f.write(t, "root/"+name+"/b.txt", "more", 0o644)
		keeps(t, f, "1 uncommitted change will be lost", "1 commit not in master", "database "+owned(name)+" will be dropped with everything in it")
	})
	t.Run("landed", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		out := f.fails(t, "its code has landed", "wash", name)
		mustContain(t, out, "Its database "+owned(name)+" is dropped, with everything in it.")
		if strings.Contains(out, "would be lost") {
			t.Error(out)
		}
		f.ok(t, f.bkit, "wash", name, "--yes")
		f.gone(t, name)
	})
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.github(t)
		// The pull request of an earlier branch with the same name.
		f.write(t, "prs", name+" MERGED 1 "+strings.Repeat("a", 40)+"\n", 0o644)
		if safe, doubted, out := f.washable(t); safe[name] || !doubted[name] || !strings.Contains(out, "will be dropped with everything in it") {
			t.Errorf("it would wash it:\n%s", out)
		}
		f.ok(t, f.bkit, "wash", "--merged", "--yes")
		if f.dropped() {
			t.Fatal("it dropped the database")
		}
		// The same commits in main and in the pull request leave no doubt.
		dir := filepath.Join(f.dir, "root", name)
		f.commit(t, dir, "a.txt", "work")
		f.git(t, dir, "push", "-q", "origin", "HEAD:master")
		f.write(t, "prs", "", 0o644)
		f.pr(t, name, "MERGED", "2")
		if safe, _, out := f.washable(t); !safe[name] {
			t.Errorf("it doubts a merged branch:\n%s", out)
		}
		f.ok(t, f.bkit, "wash", "--merged", "--yes")
		f.gone(t, name)
	})
}

// Two questions could be answered by two servers.
func TestARenamedDatabaseIsNotGone(t *testing.T) {
	t.Parallel()
	name := wt + "moved"
	f := owner(t, name)
	if err := os.Rename(filepath.Join(f.dir, "home/databases", owned(name)), filepath.Join(f.dir, "home/databases", owned(wt+"kept"))); err != nil {
		t.Fatal(err)
	}
	f.server(t, "next-cluster", "42")
	f.refuses(t, name, "was renamed", "root/"+name+"/backend")
}

var command = regexp.MustCompile("`bkit ([^`]*)`")

// follow runs the first command that a message names.
func (f fixture) follow(t *testing.T, message string, more ...string) string {
	t.Helper()
	m := command.FindStringSubmatch(message)
	if m == nil {
		t.Fatalf("it names no command:\n%s", message)
	}
	f.ok(t, f.bkit, append(strings.Fields(m[1]), more...)...)
	return m[1]
}

func TestHalfFinishedDatabasesNameACommandThatWorks(t *testing.T) {
	t.Parallel()
	name := wt + "half"
	t.Run("killed before the copy was complete", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "database_deferred = false", "database_deferred = true", 1), 0o600)
		mustContain(t, f.run(t, f.bkit, "root", "doctor").out, "unfinished: "+name)
		why := f.fails(t, "was never finished", "play", name, "--only", "api")
		if did := f.follow(t, why); did != "db "+name+" --mode empty" {
			t.Errorf("it named %s", did)
		}
		if n := strings.Count(f.asked(), "DROP DATABASE"); n != 1 || !strings.Contains(f.databases(t), owned(name)) {
			t.Errorf("%d drops, and %s", n, f.databases(t))
		}
		mustContain(t, f.table(t, name, ""), "database_deferred = false")
	})
	t.Run("someone else's database in its place", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "database_deferred = false", "database_deferred = true", 1), 0o600)
		f.database(t, owned(name), 999)
		f.fails(t, "ownership changed", "db", name, "--mode", "empty")
		mustContain(t, f.databases(t), owned(name))
		mustContain(t, f.table(t, name, ".database_identity"), "oid = 500")
	})
	t.Run("a failed design", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.postgres(t)
		f.server(t, "source-busy", "")
		f.server(t, "restore-fails", "")
		out := f.fails(t, "vector", "design", name, "--db", "copy", "--allow-pg-dump")
		mustContain(t, f.fails(t, "was never finished", "play", name, "--only", "api"), "`bkit wash "+name+"`")
		f.follow(t, out, "--yes")
		f.gone(t, name)
	})
	for _, by := range []string{"design", "db"} {
		t.Run("a lost server during "+by, func(t *testing.T) {
			t.Parallel()
			f := repo(t)
			f.postgres(t)
			args := []string{"design", name, "--db", "empty"}
			if by == "db" {
				f.ok(t, f.bkit, "design", name, "--db", "none")
				args = []string{"db", name, "--mode", "empty"}
			}
			f.server(t, "connection-lost", "")
			out := f.fails(t, "never confirmed", args...)
			if strings.Contains(out, "To remove it, run") {
				t.Errorf("it sends people to a command that refuses:\n%s", out)
			}
			mustContain(t, f.run(t, f.bkit, "root", "doctor").out, "remove database_create_intent of "+name)
			mustContain(t, f.fails(t, "never confirmed", "play", name, "--only", "api"), "drop it there if it exists")
			// What the message says.
			f.unknob(t, "databases/"+owned(name))
			c := regexp.MustCompile(`(?m)^\s*\[worktrees\.`+name+`\.database_create_intent\]\n(\s*\w+ = .*\n)*`).ReplaceAllString(f.read(t, "state/config.toml"), "")
			f.write(t, "state/config.toml", c, 0o600)
			if did := f.follow(t, out, "--yes"); did != "wash "+name {
				t.Errorf("it named %s", did)
			}
			f.gone(t, name)
		})
	}
	t.Run("a record that cannot be written", func(t *testing.T) {
		t.Parallel()
		f := deferred(t, name)
		state := filepath.Join(f.dir, "state")
		t.Cleanup(func() { _ = os.Chmod(state, 0o755) })
		f.server(t, "read-only-after", "")
		f.fails(t, "never confirmed", "db", name, "--mode", "empty")
		if err := os.Chmod(state, 0o755); err != nil {
			t.Fatal(err)
		}
		mustContain(t, f.table(t, name, ".database_create_intent"), owned(name))
	})
}

func TestDesignLeavesADatabaseThatOthersName(t *testing.T) {
	t.Parallel()
	name := wt + "claim"
	for _, mode := range []string{"empty", "none"} {
		f := repo(t)
		f.postgres(t)
		f.write(t, "root/liftoff-app-master/backend/.env", "SQLALCHEMY_DATABASE_NAME="+owned(name)+"\n", 0o600)
		f.fails(t, "is reserved by worktree master", "design", name, "--db", mode)
		if f.exists("root/"+name) || strings.Contains(f.asked(), "CREATE") {
			t.Error("it left something behind")
		}
	}
	// Without Git's list, nobody knows who else uses it.
	f := deferred(t, name)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "bin/git", "#!/bin/sh\n[ \"$3 $4\" = 'worktree list' ] && exit 1\nexec "+git+" \"$@\"\n", 0o755)
	f.fails(t, "cannot list the worktrees", "db", name, "--mode", "empty")
	if strings.Contains(f.asked(), "CREATE") {
		t.Error("it created the database all the same")
	}
}

// slowRemoval makes Git wait before it removes a folder, until home/removing-waits is gone.
func (f fixture) slowRemoval(t *testing.T) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.server(t, "removal-waits", "")
	f.write(t, "bin/git", `#!/bin/sh
if [ "$1 $2" = 'worktree remove' ]; then
	touch "$HOME/removing"
	while [ -e "$HOME/removal-waits" ]; do sleep 0.01; done
fi
exec `+git+` "$@"
`, 0o755)
}

func TestCtrlCStopsBetweenTwoSteps(t *testing.T) {
	t.Parallel()
	name := wt + "break"
	// interrupted sends a signal once `at` is there, lets the step end, and returns what bkit said.
	interrupted := func(t *testing.T, f fixture, at, waits string, args ...string) string {
		t.Helper()
		if why := f.exposed(); why != "" {
			t.Fatal(why)
		}
		var said strings.Builder
		cmd := exec.Command(f.bkit, args...)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = filepath.Join(f.dir, "root"), f.env, &said, &said
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		f.waitFor(t, "home/"+at)
		_ = cmd.Process.Signal(syscall.SIGINT)
		time.Sleep(200 * time.Millisecond)
		f.unknob(t, waits)
		_ = cmd.Wait()
		if cmd.ProcessState.ExitCode() != 1 {
			t.Errorf("exit %d\n%s", cmd.ProcessState.ExitCode(), said.String())
		}
		mustContain(t, said.String(), "stopped")
		return said.String()
	}
	kept := func(t *testing.T, f fixture) {
		t.Helper()
		if f.exists("root/"+name) || f.dropped() || !strings.Contains(f.databases(t), owned(name)) {
			t.Error("it did not stop after the folder")
		}
	}
	t.Run("wash", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		f.slowRemoval(t)
		out := interrupted(t, f, "removing", "removal-waits", "wash", name, "--yes")
		kept(t, f)
		f.follow(t, out, "--yes")
		f.gone(t, name)
	})
	t.Run("wash --merged", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		f.github(t)
		f.pr(t, name, "MERGED", "1")
		other := wt + "next"
		f.shared(t, other)
		f.finish(t, other)
		f.pr(t, other, "MERGED", "2")
		f.slowRemoval(t)
		out := interrupted(t, f, "removing", "removal-waits", "wash", "--merged", "--yes")
		kept(t, f)
		if !f.exists("root/" + other) {
			t.Error("it went on with the next one")
		}
		mustContain(t, out, "`bkit wash "+name+"`")
		mustContain(t, out, "run `bkit wash --merged --yes` again")
		f.ok(t, f.bkit, "wash", name, "--yes")
		f.gone(t, name)
	})
	t.Run("reconcile", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		if err := os.RemoveAll(filepath.Join(f.dir, "root", name)); err != nil {
			t.Fatal(err)
		}
		f.slowRemoval(t)
		out := interrupted(t, f, "removing", "removal-waits", "reconcile", "--yes")
		kept(t, f)
		f.follow(t, out, "--yes")
		if f.databases(t) != "liftoff" || strings.Contains(f.read(t, "state/config.toml"), name) {
			t.Error("the second run did not finish")
		}
	})
	t.Run("a drop that has begun ends", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		f.server(t, "drop-waits", "")
		out := interrupted(t, f, "dropping", "drop-waits", "wash", name, "--yes")
		if f.databases(t) != "liftoff" || !strings.Contains(f.read(t, "state/config.toml"), name) {
			t.Error("it cut the drop short, or forgot the worktree")
		}
		f.follow(t, out, "--yes")
		f.gone(t, name)
	})
}

func TestKeepingADatabaseWorksAsTheMessageSays(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.postgres(t)
	name := wt + "v1.x"
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "add", "-q", filepath.Join(f.dir, "root", name), "-b", name)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees.\""+name+"\"]\nslot = 86\ndatabase_name = \""+owned(name)+"\"\ndatabase_identity = { cluster_id = \""+testCluster+"\", oid = 7 }\n", 0o600)
	f.database(t, owned(name), 8)
	out := f.fails(t, "no longer the database", "wash", name, "--yes")
	m := regexp.MustCompile(`set (drop_db = false) under (\[.*?\]) in`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no way out:\n%s", out)
	}
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n"+m[2]+"\n"+m[1]+"\n", 0o600)
	f.follow(t, out, "--yes")
	f.gone(t, name)
	if f.dropped() || !strings.Contains(f.databases(t), owned(name)) {
		t.Error("it dropped the database")
	}
}

func TestAnUnprovenDatabaseStaysUnprovenUntilTheFolderGoes(t *testing.T) {
	t.Parallel()
	name := wt + "doubt"
	f := repo(t)
	f.postgres(t)
	f.shared(t, name)
	f.set(t, name, `database_name = "`+owned(name)+`"`)
	f.database(t, owned(name), 7)
	// A step before the folder fails.
	locked := filepath.Join(f.dir, "run", name, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	s := f.open(t, "wash", name)
	s.wait("only its name says")
	s.press("\r")
	s.wait("enter again")
	s.press("\r")
	s.wait("not completely washed")
	s.press("\r")
	s.end(1)
	if f.table(t, name, ".database_identity") != "" {
		t.Error("the record now claims the database")
	}
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	f.refuses(t, name, "only its name says", "root/"+name+"/backend")
}

func TestADatabaseNameCannotEndTheCheck(t *testing.T) {
	t.Parallel()
	name := wt + "quote"
	f := landedOwner(t, name)
	odd := owned(name) + "$kit$ it"
	if err := os.Rename(filepath.Join(f.dir, "home/databases", owned(name)), filepath.Join(f.dir, "home/databases", odd)); err != nil {
		t.Fatal(err)
	}
	f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), `"`+owned(name)+`"`, `"`+odd+`"`, 1), 0o600)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	if f.databases(t) != "liftoff" {
		t.Errorf("left %s", f.databases(t))
	}
}

// Go Kit: RunPlayDeferredDatabaseFailsBeforeAnySideEffects, RunPlayDeferredDatabaseAllowsFrontendOnly.
func TestPlayWaitsForTheDatabase(t *testing.T) {
	t.Parallel()
	name := wt + "waits"
	f := deferred(t, name)
	for _, s := range []string{"api", "admin-be", "mcp", "celery", "beat"} {
		f.fails(t, "bkit db "+name, "play", name, "--only", "app,"+s)
	}
	if f.exists("bin/rabbitmqctl.log") || len(f.living(name)) != 0 {
		t.Error("it touched the broker or started something")
	}
	f.ok(t, f.bkit, "play", name, "--only", "app")
	f.ok(t, f.bkit, "pause", name)
}

// Go Kit: CreationIdentityUncertaintyNeverClaimsOrDropsDatabase, DatabaseIdentityPermissionFailurePreventsCreate.
func TestNoIdentityNoClaim(t *testing.T) {
	t.Parallel()
	name := wt + "blind"
	for _, by := range []string{"design", "db"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			f := repo(t)
			f.postgres(t)
			args := []string{"design", name, "--db", "empty"}
			if by == "db" {
				f.ok(t, f.bkit, "design", name, "--db", "none")
				args = []string{"db", name, "--mode", "empty"}
				config := f.read(t, "state/config.toml")
				f.server(t, "no-permission", "")
				f.fails(t, "needs a role that may run pg_control_system()", args...)
				if f.read(t, "state/config.toml") != config || strings.Contains(f.asked(), "CREATE") {
					t.Error("it began without knowing the server")
				}
				f.unknob(t, "no-permission")
			}
			f.server(t, "no-permission-after", "")
			f.fails(t, "never confirmed", args...)
			f.unknob(t, "no-permission")
			if f.table(t, name, ".database_create_intent") == "" || f.table(t, name, ".database_identity") != "" || strings.Contains(f.table(t, name, ""), "database_name") {
				t.Errorf("the record is wrong:\n%s", f.read(t, "state/config.toml"))
			}
			if f.dropped() || !strings.Contains(f.databases(t), owned(name)) || !f.exists("root/"+name+"/backend") {
				t.Error("it dropped or removed something")
			}
		})
	}
}

// Go Kit: RunDressSerializesDatabasePolicies, DatabaseProvisionSerializesCleanup.
func TestNothingCutsIntoACreation(t *testing.T) {
	t.Parallel()
	name := wt + "during"
	t.Run("design", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.postgres(t)
		f.server(t, "copy-waits", "")
		first, second := make(chan result, 1), make(chan result, 1)
		go func() { first <- f.run(t, f.bkit, "root", "design", name, "--db", "copy") }()
		f.waitFor(t, "home/copying")
		go func() { second <- f.run(t, f.bkit, "root", "design", name, "--db", "empty") }()
		time.Sleep(300 * time.Millisecond)
		f.unknob(t, "copy-waits")
		if r := <-first; r.code != 0 {
			t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
		}
		if r := <-second; r.code != 1 || !strings.Contains(r.err, "already registered") {
			t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
		}
		if n := strings.Count(f.asked(), "CREATE DATABASE"); n != 1 || f.dropped() || strings.Contains(f.table(t, name, ""), "cleanup_pending") {
			t.Errorf("%d creations, a drop, or a mark", n)
		}
	})
	for _, by := range []string{"wash", "reconcile"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			f := deferred(t, name)
			f.server(t, "copy-waits", "")
			made := make(chan result, 1)
			go func() { made <- f.run(t, f.bkit, "root", "db", name, "--mode", "copy") }()
			f.waitFor(t, "home/copying")
			args := []string{"wash", name, "--yes"}
			if by == "reconcile" {
				args = []string{"reconcile", "--yes"}
				if err := os.RemoveAll(filepath.Join(f.dir, "root", name)); err != nil {
					t.Fatal(err)
				}
			}
			f.fails(t, "never confirmed", args...)
			f.unknob(t, "copy-waits")
			<-made
			if by == "wash" {
				f.finish(t, name)
			}
			f.ok(t, f.bkit, args...)
			if strings.Contains(f.read(t, "state/config.toml"), name) || strings.Count(f.asked(), "DROP DATABASE") != 1 || f.databases(t) != "liftoff" {
				t.Errorf("left %s and\n%s", f.databases(t), f.read(t, "state/config.toml"))
			}
		})
	}
}

// Go Kit: WorkspaceLifecycleRejectsContention. The second lock is for names that lead to one database.
func TestEveryCommandRespectsBothLocks(t *testing.T) {
	t.Parallel()
	name := wt + "held"
	for _, key := range []string{"database:" + name, "own-database:" + owned(name)} {
		for _, by := range []string{"design", "db", "wash", "reconcile"} {
			t.Run(by+" "+key, func(t *testing.T) {
				t.Parallel()
				f := repo(t)
				f.postgres(t)
				args := []string{"design", name, "--db", "none"}
				if by != "design" {
					f.ok(t, f.bkit, args...)
				}
				switch by {
				case "db":
					args = []string{"db", name, "--mode", "empty"}
				case "wash":
					args = []string{"wash", name, "--yes"}
				case "reconcile":
					args = []string{"reconcile", "--yes"}
					if err := os.RemoveAll(filepath.Join(f.dir, "root", name)); err != nil {
						t.Fatal(err)
					}
				}
				path := fmt.Sprintf("state/workspace-locks/%x.lock", sha256.Sum256([]byte(key)))
				if err := os.MkdirAll(filepath.Join(f.dir, "state/workspace-locks"), 0o755); err != nil {
					t.Fatal(err)
				}
				lock, err := os.OpenFile(filepath.Join(f.dir, path), os.O_CREATE|os.O_RDWR, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
				config := f.read(t, "state/config.toml")
				f.fails(t, "busy", args...)
				if f.read(t, "state/config.toml") != config || strings.Contains(f.asked(), "CREATE") || f.dropped() {
					t.Error("it changed something")
				}
			})
		}
	}
}

// Go Kit: RunWash_RejectsChangedCandidate, RunWash_MissingCheckoutRejectsMovedBranch.
func TestWashRefusesWhatChangedAfterTheLook(t *testing.T) {
	t.Parallel()
	name := wt + "changed"
	for _, change := range []string{"commit", "untracked", "moved branch"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			f := landedOwner(t, name)
			dir := filepath.Join(f.dir, "root", name)
			if change == "moved branch" {
				f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", dir)
			}
			s := f.open(t, "wash", name)
			s.wait("is dropped, with everything in it")
			switch change {
			case "commit":
				f.commit(t, dir, "late.txt", "late")
			case "untracked":
				f.write(t, "root/"+name+"/late.txt", "late", 0o644)
			case "moved branch":
				f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "branch", "-f", name, "master")
			}
			s.press("\r")
			s.wait("has changed since you looked at it")
			s.press("\r")
			s.end(1)
			if f.dropped() || !strings.Contains(f.branches(t), name+" ") || (change != "moved branch" && !f.exists("root/"+name+"/late.txt")) || strings.Contains(f.table(t, name, ""), "cleanup_pending") {
				t.Error("it removed something")
			}
		})
	}
}
