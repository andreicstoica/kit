package parity

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// age makes a run folder and everything in it look untouched for that long.
func (f fixture) age(t *testing.T, name string, by time.Duration, files ...string) {
	t.Helper()
	dir := filepath.Join(f.dir, "run", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-by)
	for _, n := range append(files, "") {
		if n != "" {
			f.write(t, "run/"+name+"/"+n, "1", 0o600)
		}
		if err := os.Chtimes(filepath.Join(dir, n), when, when); err != nil {
			t.Fatal(err)
		}
	}
}

const month = 31 * 24 * time.Hour

// Go Kit: SweepOldRunDirs.
func TestTidyTakesOnlyOldLogs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.age(t, wt+"old", month, "api.log")
	f.age(t, wt+"empty", month)
	f.age(t, wt+"recent", 29*24*time.Hour, "api.log")
	f.age(t, wt+"mixed", month, "api.log")
	f.write(t, "run/"+wt+"mixed/app.log", "new", 0o600)
	// Writing to a file changes neither its folder nor the one above.
	f.age(t, wt+"deep/sub", month, "app.log")
	f.age(t, wt+"deep", month)
	f.write(t, "run/"+wt+"deep/sub/app.log", "new", 0o600)
	f.age(t, ".rex-design", month, "x")
	f.age(t, "idle-monitor", month, "idle.log")
	f.age(t, wt+"alive", month, "api.pid")
	f.write(t, "run/"+wt+"alive/api.pid", strconv.Itoa(os.Getpid()), 0o600)
	f.age(t, wt+"alive", month)
	if err := os.Chtimes(filepath.Join(f.dir, "run", wt+"alive", "api.pid"), time.Now().Add(-month), time.Now().Add(-month)); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	f.write(t, "keep", "", 0o600)
	if err := os.Symlink(elsewhere, filepath.Join(f.dir, "run", wt+"link")); err != nil {
		t.Fatal(err)
	}
	// The stand-in for psql fails, which must not stop the rest.
	r := f.run(t, f.bkit, "root", "tidy")
	if r.code != 1 || !strings.Contains(r.err, "add --yes") || !strings.Contains(r.out, "Databases were not looked at") {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if !f.exists("run/" + wt + "old") {
		t.Fatal("it removed something without being asked")
	}
	f.ok(t, f.bkit, "tidy", "--yes")
	for name, stays := range map[string]bool{wt + "old": false, wt + "empty": false, wt + "recent": true, wt + "mixed": true, wt + "deep": true, ".rex-design": true, "idle-monitor": true, wt + "alive": true, wt + "link": true} {
		if f.exists("run/"+name) != stays {
			t.Errorf("%s: should stay: %v", name, stays)
		}
	}
	mustContain(t, f.ok(t, f.bkit, "tidy"), "nothing to tidy")
}

// Go Kit: SweepOldTestDBs.
func TestTidyTakesOnlyOldTestDatabases(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	f := s.repo(t)
	old := time.Now().Add(-25 * time.Hour)
	add := func(name string, aged bool) {
		t.Helper()
		s.sql(t, "postgres", `CREATE DATABASE `+name)
		if aged {
			oid := s.sql(t, "postgres", `SELECT oid FROM pg_database WHERE datname = '`+name+`'`)
			// Everything written so far has to be in the files before they can look old.
			s.sql(t, name, `CREATE TABLE notes (what text)`)
			s.sql(t, "postgres", `CHECKPOINT`)
			dir := filepath.Join(s.dir, "data/base", oid)
			files, err := filepath.Glob(dir + "/*")
			if err != nil || len(files) == 0 {
				t.Fatal("no files", err)
			}
			for _, p := range append(files, dir) {
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, n := range []string{"liftoff_test_db", "liftoff_e2e_a", "liftoff_x_test_db", "liftoff_test_db_visited", "liftoff_test_db_named", "liftoff_eval", "liftoff_contact", "liftoff_test_dbx", "liftoff_test_db_written", "liftoff_zz_parity_my_test_db"} {
		add(n, true)
	}
	add("liftoff_test_db_new", false)
	// One belongs to a worktree whose name ends like that, and one is what a checkout uses.
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+wt+"my-test-db]\nslot = 42\n", 0o600)
	f.write(t, "root/liftoff-app-master/backend/.env", "SQLALCHEMY_DATABASE_NAME=liftoff_test_db_named\n", 0o600)
	s.sql(t, "liftoff_test_db_written", `INSERT INTO notes VALUES ('today')`)
	leave := s.connect(t, "liftoff_test_db_visited")
	defer leave()
	all := s.databases(t)

	r := f.run(t, f.bkit, "root", "tidy")
	if r.code != 1 || s.databases(t) != all {
		t.Fatalf("exit %d, and now %s\n%s%s", r.code, s.databases(t), r.out, r.err)
	}
	// What Postgres still holds in memory shows only once it is asked to write it down.
	for _, n := range []string{"liftoff_test_db ", "liftoff_e2e_a ", "liftoff_x_test_db "} {
		mustContain(t, r.out, "  "+n)
		all = strings.Replace(all+" ", n, "", 1)
	}
	f.ok(t, f.bkit, "tidy", "--yes")
	if got := s.databases(t); got != strings.TrimSpace(all) {
		t.Errorf("left %s\nwant %s", got, all)
	}
}

func TestMonitorTidiesOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	f := launchd(t)
	agent := func() string { return f.read(t, "home/"+ownAgent) }
	f.ok(t, f.bkit, "idle", "enable")
	if strings.Contains(agent(), "--tidy") {
		t.Fatal("the monitor removes things that nobody agreed to")
	}
	mustContain(t, f.ok(t, f.bkit, "idle", "enable", "--tidy"), "once a day it also removes")
	mustContain(t, agent(), "<string>--tidy</string>")
	if r := f.run(t, f.bkit, "root", "idle", "--tidy"); r.code != 1 {
		t.Errorf("exit %d", r.code)
	}

	g := repo(t)
	g.age(t, wt+"stale", month, "api.log")
	g.ok(t, g.bkit, "idle", "--apply")
	if !g.exists("run/" + wt + "stale") {
		t.Fatal("removed without --tidy")
	}
	for _, wrong := range [][]string{{"--after", "1m"}, {"--json"}} {
		if r := g.run(t, g.bkit, "root", append([]string{"idle", "--apply", "--tidy"}, wrong...)...); r.code != 1 || r.out != "" || !g.exists("run/"+wt+"stale") {
			t.Errorf("%v: exit %d\n%s%s", wrong, r.code, r.out, r.err)
		}
	}
	out := g.run(t, g.bkit, "root", "idle", "--apply", "--tidy").out
	mustContain(t, out, "removed the logs of "+wt+"stale")
	mustContain(t, out, "databases were not looked at")
	// Once a day, whatever came of it.
	g.age(t, wt+"stale", month, "api.log")
	if out := g.run(t, g.bkit, "root", "idle", "--apply", "--tidy").out; out != "" || !g.exists("run/"+wt+"stale") {
		t.Errorf("tidied again: %s", out)
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(g.dir, "run/idle-monitor/tidied"), yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	g.run(t, g.bkit, "root", "idle", "--apply", "--tidy")
	if g.exists("run/" + wt + "stale") {
		t.Error("not tidied the next day")
	}
}
