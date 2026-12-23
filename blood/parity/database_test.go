package parity

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Worktrees with a database of their own. Subtests and comments carry the names of the Go tests
// whose cases they are.

// server sets how the fake Postgres behaves.
func (f fixture) server(t *testing.T, name, value string) {
	t.Helper()
	f.write(t, "home/"+name, value, 0o600)
}

func (f fixture) unknob(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.dir, "home", name)); err != nil {
		t.Fatal(err)
	}
}

// fails runs bkit and checks that it exits with 1 and says why.
func (f fixture) fails(t *testing.T, why string, args ...string) string {
	t.Helper()
	r := f.run(t, f.bkit, "root", args...)
	if r.code != 1 || !strings.Contains(r.out+r.err, why) {
		t.Fatalf("bkit %v: exit %d, without %q\n%s%s", args, r.code, why, r.out, r.err)
	}
	return r.out + r.err
}

// table is one table of a worktree's record, such as `.database_identity`, or none.
func (f fixture) table(t *testing.T, name, sub string) string {
	t.Helper()
	head := "[worktrees." + name + sub + "]"
	var lines []string
	in := false
	for _, l := range strings.Split(f.read(t, "state/config.toml"), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "[") {
			in = l == head
		} else if in && l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// deferred makes a worktree with a reserved database name.
func deferred(t *testing.T, name string) fixture {
	t.Helper()
	f := repo(t)
	f.postgres(t)
	f.ok(t, f.bkit, "design", name, "--db", "none")
	return f
}

// owner makes a worktree that has a database, made by bkit.
func owner(t *testing.T, name string) fixture {
	t.Helper()
	f := repo(t)
	f.postgres(t)
	f.ok(t, f.bkit, "design", name, "--db", "empty")
	mustContain(t, f.databases(t), owned(name))
	return f
}

// finish gives a worktree work that has landed.
func (f fixture) finish(t *testing.T, name string) {
	t.Helper()
	dir := filepath.Join(f.dir, "root", name)
	f.commit(t, dir, "done-"+name+".txt", "work")
	f.push(t, dir, name)
	f.land(t, name)
}

// landedOwner is owner with work that has landed.
func landedOwner(t *testing.T, name string) fixture {
	t.Helper()
	f := owner(t, name)
	f.finish(t, name)
	return f
}

func (f fixture) dropped() bool { return strings.Contains(f.asked(), "DROP DATABASE") }

// Go Kit: RunDressExplicitDatabaseModes, NewWorkspaceDatabaseIsUnreadyUntilBound.
func TestDesignDatabaseLeavesWhatGoLeaves(t *testing.T) {
	for _, mode := range []string{"empty", "copy"} {
		t.Run(mode, func(t *testing.T) {
			name := wt + "own"
			var made, said, had [2]string
			for i := range 2 {
				f := repo(t)
				f.postgres(t)
				bin := []string{f.kit, f.bkit}[i]
				r := f.run(t, bin, "root", "design", name, "--non-interactive", "--json", "--db", mode)
				if r.code != 0 {
					t.Fatalf("%s: exit %d\n%s%s", filepath.Base(bin), r.code, r.out, r.err)
				}
				// Go Kit leaves out what is false.
				made[i] = strings.ReplaceAll(f.made(t, name), "database_deferred = false\n", "")
				made[i] += f.table(t, name, ".database_identity") + f.table(t, name, ".database_create_intent")
				had[i] = f.databases(t)
				var got map[string]any
				if err := json.Unmarshal([]byte(r.out), &got); err != nil {
					t.Fatal(err)
				}
				delete(got, "checkout_backend")
				text, _ := json.Marshal(got)
				said[i] = strings.ReplaceAll(string(text), f.dir, "DIR")
			}
			if made[0] != made[1] {
				t.Errorf("left behind\nkit:\n%s\nbkit:\n%s", made[0], made[1])
			}
			if said[0] != said[1] || had[0] != had[1] {
				t.Errorf("kit:  %s %s\nbkit: %s %s", said[0], had[0], said[1], had[1])
			}
			mustContain(t, made[1], "oid = 500")
			mustContain(t, made[1], owned(name))
		})
	}
	f := repo(t)
	f.postgres(t)
	var dry [2]map[string]any
	for i, bin := range []string{f.kit, f.bkit} {
		if err := json.Unmarshal([]byte(f.ok(t, bin, "design", wt+"dry", "--dry-run", "--json", "--db", "copy", "--allow-pg-dump")), &dry[i]); err != nil {
			t.Fatal(err)
		}
		delete(dry[i], "checkout_backend")
	}
	one, _ := json.Marshal(dry[0])
	two, _ := json.Marshal(dry[1])
	if string(one) != string(two) || f.databases(t) != "liftoff" {
		t.Errorf("dry run\nkit:  %s\nbkit: %s", one, two)
	}
	f.fails(t, "--db must be none, shared, empty, or copy", "design", wt+"dry", "--db", "some")
	f.fails(t, "requires --db copy", "design", wt+"dry", "--db", "empty", "--allow-pg-dump")
}

// Go Kit: RunDressExplicitExistingRecordNeverMutates, DatabaseIdentityPermissionFailurePreventsCreate.
func TestDesignRefusesBeforeItMakesAnything(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.postgres(t)
	name := wt + "taken"
	config := f.read(t, "state/config.toml")
	refuse := func(why, name string) {
		t.Helper()
		f.fails(t, why, "design", name, "--db", "copy")
		if (name != wt+"old" && f.exists("root/"+name)) || f.read(t, "state/config.toml") != config || strings.Contains(f.asked(), "CREATE") {
			t.Errorf("%s: it left something behind", why)
		}
	}
	f.database(t, owned(name), 7)
	refuse("already exists", name)
	refuse("already registered", wt+"old")
	refuse("too long", strings.Repeat("a", 56))
	f.server(t, "no-permission", "")
	refuse("pg_control_system", wt+"new")
	f.unknob(t, "no-permission")
	f.server(t, "server-down", "")
	refuse("Postgres did not answer", wt+"new")
}

// Go Kit: CreateDatabasePersistsIntentBeforeCommand.
func TestCreationIsRecordedBeforeItBegins(t *testing.T) {
	t.Parallel()
	name := wt + "early"
	f := owner(t, name)
	if err := os.Rename(filepath.Join(f.dir, "home/config-at-creation"), filepath.Join(f.dir, "state/config.toml")); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.table(t, name, ".database_create_intent"), `name = "`+owned(name)+`"`)
	mustContain(t, f.table(t, name, ".database_create_intent"), testCluster)
	mustContain(t, f.table(t, name, ""), "database_deferred = true")
	if strings.Contains(f.read(t, "state/config.toml"), "database_identity") {
		t.Error("it claimed the database before it was there")
	}
}

// Go Kit: CreationIdentityUncertaintyNeverClaimsOrDropsDatabase, UnverifiedDatabaseRollbackDoesNotInventOwnership,
// InterruptedCreationBlocksEveryCleanupPath, RunPlayDeferredDatabaseFailsBeforeAnySideEffects.
func TestUncertainDatabaseIsNeverUsedOrDropped(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"design", "provision"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			name := wt + "unsure"
			f := repo(t)
			f.postgres(t)
			f.github(t)
			args := []string{"design", name, "--db", "empty"}
			if by == "provision" {
				f.ok(t, f.bkit, "design", name, "--db", "none")
				args = []string{"db", name, "--mode", "empty"}
			}
			f.server(t, "connection-lost", "")
			f.fails(t, "never confirmed", args...)
			f.unknob(t, "connection-lost")
			if f.table(t, name, ".database_create_intent") == "" || f.table(t, name, ".database_identity") != "" {
				t.Fatalf("the record is wrong:\n%s", f.read(t, "state/config.toml"))
			}
			mustContain(t, f.table(t, name, ""), "database_deferred = true")

			dir := "root/" + name + "/backend"
			f.refuses(t, name, "never confirmed", dir)
			f.fails(t, "never confirmed", "db", name, "--mode", "copy")
			if r := f.run(t, f.bkit, "root", "play", name, "--only", "api"); r.code == 0 {
				t.Error("it started a backend")
			}
			folder := filepath.Join(f.dir, "root", name)
			f.commit(t, folder, "a.txt", "work")
			f.push(t, folder, name)
			f.land(t, name)
			f.pr(t, name, "MERGED", "1")
			if safe, doubted, out := f.washable(t); safe[name] || doubted[name] || !strings.Contains(out, "never confirmed") {
				t.Errorf("wash --merged offers it:\n%s", out)
			}
			f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
			f.fails(t, name+" is left alone: creating database", "reconcile", "--yes")
			f.refuses(t, name, "never confirmed", "run")
			if f.dropped() || !strings.Contains(f.databases(t), owned(name)) || f.table(t, name, ".database_create_intent") == "" {
				t.Error("it dropped or forgot the database")
			}
		})
	}
}

// Go Kit: OwnedDatabaseRejectsChangedClusterOrDatabase, OwnedDatabaseDropChecksIdentityInSameSession,
// RunWash_DisputedDBRetainsConfig, ReconcileOrphan_DisputedDBRetainsConfig.
func TestOwnedDatabaseHasToBeTheSameOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, why string
		change    func(t *testing.T, f fixture, db string)
	}{
		{"cluster", "another Postgres server", func(t *testing.T, f fixture, _ string) { f.server(t, "cluster", "42") }},
		{"database", "no longer the database", func(t *testing.T, f fixture, db string) { f.database(t, db, 999) }},
		{"renamed", "was renamed", func(t *testing.T, f fixture, db string) {
			if err := os.Rename(filepath.Join(f.dir, "home/databases", db), filepath.Join(f.dir, "home/databases/liftoff_zz_parity_other")); err != nil {
				t.Fatal(err)
			}
		}},
		{"permission", "pg_control_system", func(t *testing.T, f fixture, _ string) { f.server(t, "no-permission", "") }},
		{"incomplete", "is incomplete", func(t *testing.T, f fixture, _ string) {
			f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "oid = 500", "oid = 0", 1), 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			name := wt + "same"
			f := owner(t, name)
			c.change(t, f, owned(name))
			config, had := f.read(t, "state/config.toml"), f.databases(t)
			f.refuses(t, name, c.why, "root/"+name+"/backend")
			if f.read(t, "state/config.toml") != config {
				t.Error("wash began all the same")
			}
			f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
			f.fails(t, c.why, "reconcile", "--yes")
			if f.dropped() || f.databases(t) != had || f.read(t, "state/config.toml") != config {
				t.Error("something was dropped or forgotten")
			}
		})
	}
	t.Run("in the session that drops it", func(t *testing.T) {
		t.Parallel()
		name := wt + "swap"
		f := landedOwner(t, name)
		f.server(t, "swap-before-drop", owned(name))
		f.refuses(t, name, "ownership changed", "home/databases/"+owned(name))
		mustContain(t, f.table(t, name, ".database_identity"), "oid = 500")
		if !regexp.MustCompile(`psql DO '.* ;; DROP DATABASE`).MatchString(f.asked()) {
			t.Errorf("the check and the drop were not one call:\n%s", f.asked())
		}
	})
}

// Go Kit: RunDressCopyNeverFallsBackWithoutPermission.
func TestCopyNeverDumpsWithoutPermission(t *testing.T) {
	t.Parallel()
	name := wt + "copy"
	f := repo(t)
	f.postgres(t)
	f.server(t, "source-busy", "")
	out := f.fails(t, "--allow-pg-dump", "design", name, "--db", "copy")
	mustContain(t, out, "accessed by other users")
	mustContain(t, out, "bkit wash "+name)
	if strings.Contains(f.asked(), "pg_dump") || f.dropped() || f.databases(t) != "liftoff" {
		t.Errorf("it dumped, or dropped something:\n%s", f.asked())
	}
	// No database came to be, so there is nothing to be unsure about.
	if f.table(t, name, ".database_create_intent") != "" {
		t.Error("it still expects the database")
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)

	f.ok(t, f.bkit, "design", name, "--db", "copy", "--allow-pg-dump")
	mustContain(t, f.asked(), "pg_dump -w liftoff")
	mustContain(t, f.asked(), "restored 18 bytes")
	mustContain(t, f.table(t, name, ""), "database_deferred = false")
}

// A setup that fails after the database is there deletes nothing, and wash finishes.
// Go Kit: RunDress_FailAfterDB_RollsBackCleanly, RunDress_FailingDropdb_RetainsRecoveryRecord,
// CloneDBStopsOnRestoreError, CloneDBStopsProducerWhenRestoreFails.
func TestFailedDesignKeepsItsDatabaseUntilWash(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, why string }{{"restore", "vector"}, {"dump", "query failed"}, {"deps", "uv"}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			name := wt + "half"
			f := repo(t)
			f.postgres(t)
			f.server(t, "source-busy", "")
			switch c.name {
			case "restore":
				f.server(t, "restore-waits", "")
				f.server(t, "restore-fails", "")
				f.server(t, "dump-hangs", "")
			case "dump":
				f.server(t, "dump-fails", "")
			case "deps":
				f.write(t, "bin/uv", "#!/bin/sh\nexit 3\n", 0o755)
			}
			began := time.Now()
			f.fails(t, c.why, "design", name, "--db", "copy", "--allow-pg-dump", "--backend-deps")
			if time.Since(began) > 20*time.Second {
				t.Error("it waited for a dump that nobody reads")
			}
			if c.name == "restore" {
				pid, err := strconv.Atoi(f.read(t, "home/dump-pid"))
				if err != nil {
					t.Fatal(err)
				}
				for end := time.Now().Add(2 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("pg_dump goes on without a reader")
					}
				}
			}
			if f.dropped() || !strings.Contains(f.databases(t), owned(name)) {
				t.Fatal("it dropped the database")
			}
			mustContain(t, f.table(t, name, ""), "cleanup_pending = true")
			mustContain(t, f.table(t, name, ".cleanup"), "drop_db = true")
			if c.name != "deps" {
				mustContain(t, f.table(t, name, ""), "database_deferred = true")
			}

			f.server(t, "drop-fails", "")
			f.refuses(t, name, "Close what is still connected", "home/databases/"+owned(name))
			mustContain(t, f.table(t, name, ".database_identity"), testCluster)
			f.unknob(t, "drop-fails")
			f.ok(t, f.bkit, "wash", name, "--yes")
			f.gone(t, name)
			if f.databases(t) != "liftoff" {
				t.Errorf("left %s", f.databases(t))
			}
		})
	}
}

// Go Kit: DBCommandProvisionsDeferredDatabase, ProvisionDatabaseModes, DBCommandNeverSilentlyDumps.
func TestDBCommand(t *testing.T) {
	t.Parallel()
	name := wt + "later"
	for _, mode := range []string{"empty", "copy"} {
		var said, had [2]string
		for i := range 2 {
			f := deferred(t, name)
			bin := []string{f.kit, f.bkit}[i]
			said[i] = normalize(f.ok(t, bin, "db", name, "--mode", mode))
			had[i] = strings.NewReplacer("database_deferred = false\n", "", f.dir, "DIR").Replace(anySlot(f.record(t, name))) + f.table(t, name, ".database_identity") + f.databases(t)
		}
		// Go Kit also tells how it copied.
		if !strings.HasSuffix(said[0], said[1]) || had[0] != had[1] {
			t.Errorf("%s\nkit:\n%s\n%s\nbkit:\n%s\n%s", mode, said[0], had[0], said[1], had[1])
		}
	}
	f := deferred(t, name)
	f.fails(t, "--mode empty or --mode copy", "db", name)
	f.fails(t, "--mode empty or --mode copy", "db", name, "--mode", "shared")
	f.fails(t, "requires --mode copy", "db", name, "--mode", "empty", "--allow-pg-dump")
	f.fails(t, "not registered", "db", wt+"ghost", "--mode", "empty")
	f.server(t, "source-busy", "")
	f.fails(t, "--allow-pg-dump", "db", name, "--mode", "copy")
	if strings.Contains(f.asked(), "pg_dump") {
		t.Error("it dumped without permission")
	}
	// The failure left nothing behind, so it can be repeated.
	f.ok(t, f.bkit, "db", name, "--mode", "copy", "--allow-pg-dump")
	f.fails(t, "already has a database", "db", name, "--mode", "empty")
}

// Go Kit: ProvisionDatabaseRefusesUnsafeTargets.
func TestDBCommandRefusesUnsafeTargets(t *testing.T) {
	t.Parallel()
	name := wt + "unsafe"
	env := "root/" + name + "/backend/.env"
	for _, c := range []struct {
		name, why string
		change    func(t *testing.T, f fixture)
	}{
		{"owned", "already has a database", func(t *testing.T, f fixture) { f.set(t, name, `database_name = "`+owned(name)+`"`) }},
		{"shared-env", "does not name", func(t *testing.T, f fixture) { f.write(t, env, "SQLALCHEMY_DATABASE_NAME=liftoff\n", 0o600) }},
		{"existing-db", "already exists", func(t *testing.T, f fixture) { f.database(t, owned(name), 7) }},
		{"not-deferred", "not created with a database of its own", func(t *testing.T, f fixture) {
			f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "database_deferred = true", "", 1), 0o600)
		}},
		{"cleanup-pending", "bkit wash", func(t *testing.T, f fixture) { f.set(t, name, "cleanup_pending = true") }},
		{"claimed-by-other", "reserved by " + wt + "old", func(t *testing.T, f fixture) { f.set(t, wt+"old", `database_name = "`+owned(name)+`"`) }},
		{"unknown-db-state", "Postgres did not answer", func(t *testing.T, f fixture) { f.server(t, "server-down", "") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := deferred(t, name)
			c.change(t, f)
			config, had := f.read(t, "state/config.toml"), f.databases(t)
			f.fails(t, c.why, "db", name, "--mode", "empty")
			if f.read(t, "state/config.toml") != config || f.databases(t) != had || strings.Contains(f.asked(), "CREATE") || f.dropped() {
				t.Error("it changed something")
			}
		})
	}
	t.Run("identifier-overflow", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.fails(t, "max 55 characters", "db", strings.Repeat("a", 56), "--mode", "empty")
	})
}

// Go Kit: ProvisionDatabaseRetainsRecoveryOnFailedCleanup.
func TestDBCommandUndoesAnUnfinishedCopy(t *testing.T) {
	t.Parallel()
	name := wt + "undo"
	f := deferred(t, name)
	f.server(t, "source-busy", "")
	f.server(t, "restore-fails", "")
	f.fails(t, "dropped again", "db", name, "--mode", "copy", "--allow-pg-dump")
	if f.databases(t) != "liftoff" || strings.Contains(f.table(t, name, ""), "database_name") || f.table(t, name, ".database_identity") != "" {
		t.Errorf("left %s and\n%s", f.databases(t), f.read(t, "state/config.toml"))
	}
	mustContain(t, f.table(t, name, ""), "database_deferred = true")

	f.server(t, "drop-fails", "")
	f.fails(t, "still recorded as its own", "db", name, "--mode", "copy", "--allow-pg-dump")
	mustContain(t, f.table(t, name, ""), "cleanup_pending = true")
	mustContain(t, f.table(t, name, ""), `database_name = "`+owned(name)+`"`)
	mustContain(t, f.table(t, name, ".database_identity"), testCluster)
	f.unknob(t, "drop-fails")
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	if f.databases(t) != "liftoff" {
		t.Errorf("left %s", f.databases(t))
	}
}

// The database goes only with work that is certainly in origin's master.
func TestDatabaseStaysWithWorkThatMayBeLost(t *testing.T) {
	t.Parallel()
	name := wt + "unlanded"
	f := owner(t, name)
	dir := filepath.Join(f.dir, "root", name)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.commit(t, dir, "a.txt", "work")
	keeps := func(why string) {
		t.Helper()
		f.fails(t, why, "wash", name, "--yes")
		if f.dropped() || !strings.Contains(f.databases(t), owned(name)) || strings.Contains(f.read(t, "state/config.toml"), "cleanup_pending") {
			t.Error("it began to remove it")
		}
	}
	keeps("not in master")
	// In the local master only.
	f.git(t, master, "merge", "-q", name)
	keeps("not certain that the work is in origin/master")
	f.git(t, master, "push", "-q", "origin", "HEAD:master")
	f.git(t, master, "remote", "set-url", "origin", "/nowhere")
	keeps("not certain that the work is in origin/master")
}

// waitFor blocks until the fake server has got as far as making this file.
func (f fixture) waitFor(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f.exists(path) {
			return
		}
	}
	t.Fatalf("%s never came to be; asked:\n%s", path, f.asked())
}

// Go Kit: DatabaseProvisionSerializesCleanup, ProvisionDatabaseSerializesConcurrentRequests,
// RunDressSerializesDatabasePolicies, WorkspaceLifecycleRejectsContention.
func TestDatabaseCommandsTakeTurns(t *testing.T) {
	t.Parallel()
	name := wt + "turns"
	f := deferred(t, name)
	f.server(t, "copy-waits", "")
	first := make(chan result, 1)
	go func() { first <- f.run(t, f.bkit, "root", "db", name, "--mode", "copy") }()
	f.waitFor(t, "home/copying")
	// Go Kit respects the lock too.
	if r := f.run(t, f.kit, "root", "db", name, "--mode", "empty"); r.code == 0 || !strings.Contains(r.out+r.err, "busy") {
		t.Errorf("Go Kit went ahead: %d\n%s%s", r.code, r.out, r.err)
	}
	second := make(chan result, 2)
	go func() { second <- f.run(t, f.bkit, "root", "db", name, "--mode", "empty") }()
	time.Sleep(500 * time.Millisecond)
	if n := strings.Count(f.asked(), "CREATE DATABASE"); n != 1 {
		t.Errorf("%d creations at once", n)
	}
	f.unknob(t, "copy-waits")
	if r := <-first; r.code != 0 {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if r := <-second; r.code != 1 || !strings.Contains(r.err, "already has a database") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if n := strings.Count(f.asked(), "CREATE DATABASE"); n != 1 || f.dropped() {
		t.Errorf("%d creations, or a drop", n)
	}
}

// Go Kit: ResolveCleanupDB_PersistedName, ResolveCleanupDBDeferredRetainedOwnershipStillCleans, DropDBMissingDatabase.
func TestWashDropsTheOwnDatabase(t *testing.T) {
	t.Parallel()
	name := wt + "drops"
	t.Run("last", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		mustContain(t, f.fails(t, "add --yes", "wash", name), "Its database "+owned(name)+" is dropped, with everything in it.")
		out := f.run(t, f.bkit, "root", "wash", name, "--yes")
		if out.code != 0 {
			t.Fatalf("exit %d\n%s%s", out.code, out.out, out.err)
		}
		mustContain(t, out.out, "dropped database "+owned(name))
		if strings.Index(out.err, "drop its database") < strings.Index(out.err, "delete the branch") {
			t.Errorf("the database went before the branch:\n%s", out.err)
		}
		f.gone(t, name)
		if f.databases(t) != "liftoff" {
			t.Errorf("left %s", f.databases(t))
		}
	})
	t.Run("already gone", func(t *testing.T) {
		t.Parallel()
		f := owner(t, name)
		f.unknob(t, "databases/"+owned(name))
		f.ok(t, f.bkit, "wash", name, "--yes")
		f.gone(t, name)
		if f.dropped() {
			t.Error("it dropped a database that was not there")
		}
	})
	t.Run("made by Go Kit", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.postgres(t)
		f.ok(t, f.kit, "design", name, "--non-interactive", "--db", "copy")
		f.finish(t, name)
		f.ok(t, f.bkit, "wash", name, "--yes")
		f.gone(t, name)
		if f.databases(t) != "liftoff" {
			t.Errorf("left %s", f.databases(t))
		}
	})
	t.Run("screen", func(t *testing.T) {
		t.Parallel()
		f := landedOwner(t, name)
		s := f.open(t, "wash", name)
		s.wait(owned(name))
		s.wait("is dropped, with everything in it")
		s.press("\r")
		s.wait("is washed")
		s.press("\r")
		s.end(0)
		f.gone(t, name)
	})
}

// Go Kit: LegacyDatabaseDropCompatibility. A record from before Kit kept IDs has only a name, so a
// person has to agree.
func TestWashAsksTwiceAboutANameOnly(t *testing.T) {
	t.Parallel()
	name := wt + "legacy"
	f := repo(t)
	f.postgres(t)
	f.shared(t, name)
	f.set(t, name, `database_name = "`+owned(name)+`"`)
	f.database(t, owned(name), 7)
	f.refuses(t, name, "only its name says", "home/databases/"+owned(name))
	s := f.open(t, "wash", name)
	s.wait("only its name says")
	s.press("\r")
	s.wait("enter again")
	// It fails on the way, and by then the record is precise.
	f.server(t, "drop-fails", "")
	s.press("\r")
	s.wait("not completely washed")
	s.press("\r")
	s.end(1)
	mustContain(t, f.table(t, name, ".database_identity"), "oid = 7")
	f.unknob(t, "drop-fails")
	f.database(t, owned(name), 8)
	f.refuses(t, name, "no longer the database", "home/databases/"+owned(name))
	f.database(t, owned(name), 7)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	if f.databases(t) != "liftoff" {
		t.Errorf("left %s", f.databases(t))
	}
}

// Go Kit: OwnedDBName_RefusesCollision and the ResolveCleanupDB tests.
func TestWashNeverTakesADatabaseThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	name := wt + "whose"
	env := "root/" + name + "/backend/.env"
	for _, c := range []struct {
		name string
		// why is empty when the worktree goes and the database stays.
		why    string
		change func(t *testing.T, f fixture)
	}{
		{"RefusesCollision", "also claimed by " + wt + "old", func(t *testing.T, f fixture) {
			f.set(t, wt+"old", `database_name = "`+owned(name)+`"`)
		}},
		{"used by a checkout that Kit does not know", "also claimed by " + wt + "hand", func(t *testing.T, f fixture) {
			dir := filepath.Join(f.dir, "root", wt+"hand")
			f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "add", "-q", dir, "-b", wt+"hand")
			f.write(t, "root/"+wt+"hand/backend/.env", "SQLALCHEMY_DATABASE_NAME="+owned(name)+"\n", 0o600)
		}},
		{"used by master", "also claimed by master", func(t *testing.T, f fixture) {
			f.write(t, "root/liftoff-app-master/backend/.env", "SQLALCHEMY_DATABASE_NAME="+owned(name)+"\n", 0o600)
		}},
		{"RefusesUnprovenGuess", "nothing proves", func(t *testing.T, f fixture) {
			f.forget(t, name)
			f.unknob(t, "../"+env)
		}},
		{"RefusesSharedDatabase", "not a worktree's own database", func(t *testing.T, f fixture) {
			f.write(t, "state/config.toml", strings.NewReplacer(`"`+owned(name)+`"`, `"liftoff"`, "oid = 500", "oid = 100").Replace(f.read(t, "state/config.toml")), 0o600)
		}},
		{"EnvMismatchSkips, RunWash_SkipsDropWhenEnvPointsElsewhere", "", func(t *testing.T, f fixture) {
			f.forget(t, name)
			f.write(t, env, "SQLALCHEMY_DATABASE_NAME=liftoff\n", 0o600)
		}},
		{"EnvWithoutDBKeySkips", "", func(t *testing.T, f fixture) {
			f.forget(t, name)
			f.write(t, env, "SECRET=1\n", 0o600)
		}},
		{"DeferredNeverClaimsExistingTarget", "", func(t *testing.T, f fixture) {
			f.forget(t, name)
			f.set(t, name, "database_deferred = true")
		}},
		{"an earlier cleanup keeps it", "", func(t *testing.T, f fixture) {
			f.set(t, name, "cleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = true }")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := owner(t, name)
			c.change(t, f)
			if c.why != "" {
				config := f.read(t, "state/config.toml")
				f.refuses(t, name, c.why, "root/"+name+"/backend")
				if f.read(t, "state/config.toml") != config {
					t.Error("it began all the same")
				}
			} else {
				f.ok(t, f.bkit, "wash", name, "--yes")
				f.gone(t, name)
			}
			if f.dropped() || !strings.Contains(f.databases(t), owned(name)) {
				t.Error("it dropped the database")
			}
		})
	}
}

// forget removes what a record says about the database.
func (f fixture) forget(t *testing.T, name string) {
	t.Helper()
	c := f.read(t, "state/config.toml")
	for _, gone := range []string{
		`(?m)^\s*database_name = "` + owned(name) + `"\n`,
		`(?m)^\s*database_deferred = \w+\n`,
		`(?m)^\s*\[worktrees\.` + name + `\.database_identity\]\n\s*cluster_id.*\n\s*oid.*\n`,
	} {
		c = regexp.MustCompile(gone).ReplaceAllString(c, "")
	}
	if strings.Contains(c, "database_") {
		t.Fatalf("still there:\n%s", c)
	}
	f.write(t, "state/config.toml", c, 0o600)
}

// Go Kit: RunWash_WorktreeRemovalFailureKeepsLaterResources.
func TestWashKeepsTheDatabaseWhenTheFolderStays(t *testing.T) {
	t.Parallel()
	name := wt + "stuck"
	f := landedOwner(t, name)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "bin/git", "#!/bin/sh\n[ \"$1 $2\" = 'worktree remove' ] && { echo 'cannot remove' >&2; exit 1; }\nexec "+git+" \"$@\"\n", 0o755)
	f.refuses(t, name, "cannot remove", "root/"+name+"/backend")
	if f.dropped() || !strings.Contains(f.branches(t), name+" ") {
		t.Error("it went on after the folder stayed")
	}
	f.unknob(t, "../bin/git")
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
}

// Whatever ends bkit in the middle of the drop, each Kit can finish the job.
func TestInterruptedDropIsFinishedByEitherKit(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"bkit wash", "bkit reconcile", "kit reconcile"} {
		for _, landed := range []bool{true, false} {
			t.Run(by+map[bool]string{true: " after the drop", false: " before the drop"}[landed], func(t *testing.T) {
				t.Parallel()
				name := wt + "cut"
				f := landedOwner(t, name)
				f.server(t, "drop-waits", "")
				if !landed {
					f.server(t, "drop-fails", "")
				}
				cmd := exec.Command(f.bkit, "wash", name, "--yes")
				cmd.Dir, cmd.Env = f.dir, f.env
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				f.waitFor(t, "home/dropping")
				_ = cmd.Process.Signal(syscall.SIGKILL)
				_ = cmd.Wait()
				// The server goes on without bkit.
				f.unknob(t, "drop-waits")
				time.Sleep(200 * time.Millisecond)
				if !landed {
					f.unknob(t, "drop-fails")
				}
				if strings.Contains(f.databases(t), owned(name)) == landed {
					t.Fatalf("the fixture is wrong: %s", f.databases(t))
				}
				mustContain(t, f.table(t, name, ".cleanup"), "drop_db = true")
				mustContain(t, f.table(t, name, ".database_identity"), "oid = 500")
				switch by {
				case "bkit wash":
					f.ok(t, f.bkit, "wash", name, "--yes")
				case "bkit reconcile":
					f.ok(t, f.bkit, "reconcile", "--yes")
				case "kit reconcile":
					f.ok(t, f.kit, "reconcile", "--yes")
				}
				// Go Kit's reconcile also takes the fixture's record without a worktree, which gone expects.
				if strings.Contains(f.read(t, "state/config.toml"), name) || f.exists("run/"+name) {
					t.Error("something is left")
				}
				if f.databases(t) != "liftoff" {
					t.Errorf("left %s", f.databases(t))
				}
			})
		}
	}
}

// Go Kit: ReconcilePreservesResourcesExcludedFromFailedWash, and the resources that both name.
func TestReconcileDropsTheOwnDatabase(t *testing.T) {
	t.Parallel()
	name := wt + "orphan"
	remove := func(f fixture) {
		f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
	}
	for _, kit := range []bool{true, false} {
		f := owner(t, name)
		remove(f)
		bin := f.bkit
		if kit {
			bin = f.kit
		} else {
			mustContain(t, f.fails(t, "add --yes", "reconcile"), "Its database "+owned(name)+" is dropped")
		}
		mustContain(t, normalize(f.ok(t, bin, "reconcile", "--yes")), name+" [config, db, run state]")
		if f.databases(t) != "liftoff" || !strings.Contains(f.branches(t), name+" ") {
			t.Errorf("left %s", f.databases(t))
		}
	}
	f := owner(t, name)
	remove(f)
	f.set(t, name, "cleanup_pending = true\ncleanup = { drop_db = false, remove_gtab = false }")
	f.ok(t, f.bkit, "reconcile", "--yes")
	if f.dropped() || !strings.Contains(f.databases(t), owned(name)) {
		t.Error("it dropped a database that an earlier wash was told to keep")
	}
}

func TestMergedDropsTheOwnDatabase(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.postgres(t)
	f.github(t)
	name := wt + "merged"
	f.ok(t, f.bkit, "design", name, "--db", "empty")
	dir := filepath.Join(f.dir, "root", name)
	f.commit(t, dir, "a.txt", "work")
	f.push(t, dir, name)
	f.land(t, name)
	f.pr(t, name, "MERGED", "1")
	mustContain(t, f.fails(t, "add --yes", "wash", "--merged"), "Its database "+owned(name)+" is dropped")
	s := f.open(t, "wash", "--merged")
	s.wait("[x] ")
	s.wait(name)
	s.press("\r")
	s.wait(owned(name))
	s.press("\r")
	s.wait("is washed")
	s.wait("dropped database " + owned(name))
	s.press("\r")
	s.end(0)
	f.gone(t, name)
	if f.databases(t) != "liftoff" {
		t.Errorf("left %s", f.databases(t))
	}
}

// The form offers a copy after master's database, shows how far it is, and can stop it.
func TestDesignFormCopies(t *testing.T) {
	t.Parallel()
	name := wt + "form"
	start := func(t *testing.T, f fixture) *screen {
		s := f.open(t, "design", name)
		s.wait("give it a database of its own")
		s.press("\x1b[B\x1b[B\x1b[B\x1b[B ")
		s.wait("copy of master's database")
		s.press("\r")
		return s
	}
	t.Run("finishes", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.postgres(t)
		f.server(t, "copy-waits", "")
		s := start(t, f)
		// First only the size, then the size again, further to the right.
		s.wait("6.0 GB")
		s.wait("6.0 GB")
		f.unknob(t, "copy-waits")
		s.wait("is ready")
		s.press("\r")
		s.end(0)
		mustContain(t, f.table(t, name, ".database_identity"), "oid = 500")
	})
	t.Run("stops", func(t *testing.T) {
		t.Parallel()
		f := repo(t)
		f.postgres(t)
		f.server(t, "copy-waits", "")
		s := start(t, f)
		f.waitFor(t, "home/copying")
		s.press("\x03")
		s.end(1)
		f.stopped(t, name)
		f.ok(t, f.bkit, "wash", name, "--yes")
		f.gone(t, name)
	})
}

// stopped checks that the server was told to cancel, and that nothing is left in doubt.
func (f fixture) stopped(t *testing.T, name string) {
	t.Helper()
	mustContain(t, f.asked(), "cancelled by SIGINT")
	if f.databases(t) != "liftoff" || f.dropped() || strings.Contains(f.asked(), "pg_dump") || f.table(t, name, ".database_create_intent") != "" {
		t.Errorf("left %s and\n%s", f.databases(t), f.read(t, "state/config.toml"))
	}
	mustContain(t, f.table(t, name, ""), "database_deferred = true")
}

func TestCtrlCCancelsACopy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		by   string
		sig  syscall.Signal
		deaf bool
	}{{"design", syscall.SIGINT, false}, {"db", syscall.SIGTERM, false}, {"db", syscall.SIGINT, true}} {
		label := c.by
		if c.deaf {
			label += " without an answer"
		}
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			name := wt + "signal"
			f := repo(t)
			f.postgres(t)
			args := []string{"design", name, "--db", "copy", "--allow-pg-dump"}
			if c.by == "db" {
				f.ok(t, f.bkit, "design", name, "--db", "none")
				args = []string{"db", name, "--mode", "copy", "--allow-pg-dump"}
			}
			f.server(t, "copy-waits", "")
			if c.deaf {
				f.server(t, "deaf", "")
			}
			var said strings.Builder
			cmd := exec.Command(f.bkit, args...)
			cmd.Dir, cmd.Env, cmd.Stderr = f.dir, f.env, &said
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			f.waitFor(t, "home/copying")
			// Time for the first line of progress.
			time.Sleep(300 * time.Millisecond)
			_ = cmd.Process.Signal(c.sig)
			_ = cmd.Wait()
			if cmd.ProcessState.ExitCode() != 1 {
				t.Errorf("exit %d", cmd.ProcessState.ExitCode())
			}
			mustContain(t, said.String(), "GB")
			mustContain(t, said.String(), "stopped")
			if c.deaf {
				// Postgres may still be at it, so nobody may guess.
				mustContain(t, said.String(), "never confirmed")
				mustContain(t, f.table(t, name, ".database_create_intent"), owned(name))
				return
			}
			f.stopped(t, name)
		})
	}
}
