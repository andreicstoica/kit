package parity

// The database commands against a Postgres server of our own. The stand-in in postgres_test.go only
// knows the statements it was taught; this one says whether Postgres accepts them.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type server struct {
	// programs is where psql and the others are, and dir is where the server keeps its files and socket.
	programs, dir string
}

// exposed is fixture.exposed for a fixture that may reach this server, and no other.
func (s *server) exposed(f fixture, env map[string]string) string {
	if env["PGHOST"] != s.dir || env["PGPORT"] != "5432" {
		return "PGHOST and PGPORT are not the test server's"
	}
	for k := range env {
		if strings.HasPrefix(k, "PG") && !slices.Contains([]string{"PGHOST", "PGPORT", "PGUSER"}, k) {
			return k + " is set"
		}
	}
	if first := filepath.SplitList(env["PATH"])[0]; first != filepath.Join(f.dir, "bin") {
		return "PATH begins with " + first
	}
	return ""
}

// startPostgres runs a server that listens on a socket in a new folder and on no port.
func startPostgres(t *testing.T) *server {
	t.Helper()
	programs := ""
	for _, dir := range []string{"/opt/homebrew/opt/postgresql@17/bin", "/opt/homebrew/opt/postgresql@18/bin", "/usr/lib/postgresql/17/bin"} {
		if _, err := os.Stat(filepath.Join(dir, "initdb")); err == nil {
			programs = dir
			break
		}
	}
	if programs == "" {
		t.Skip("Postgres is not installed")
	}
	// The path of a socket may have about 100 characters, which t.TempDir exceeds.
	dir, err := os.MkdirTemp("/tmp", "zzpg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &server{programs: programs, dir: dir}
	data := filepath.Join(dir, "data")
	s.must(t, "initdb", "-D", data, "-U", "tester", "-A", "trust", "-N", "--locale=C", "-E", "UTF8")
	s.must(t, "pg_ctl", "-D", data, "-l", filepath.Join(dir, "log"), "-w", "-o", "-c listen_addresses='' -c unix_socket_directories='"+dir+"' -c port=5432 -c fsync=off", "start")
	t.Cleanup(func() { s.must(t, "pg_ctl", "-D", data, "-w", "-m", "immediate", "stop") })
	s.sql(t, "postgres", `CREATE DATABASE liftoff`)
	s.sql(t, "liftoff", `CREATE TABLE people AS SELECT n AS id, 'person ' || n AS name FROM generate_series(1, 1000) n`)
	t.Cleanup(func() {
		if got := s.sql(t, "liftoff", people); got != whole {
			t.Errorf("master's data is now %q", got)
		}
	})
	return s
}

func (s *server) must(t *testing.T, program string, args ...string) string {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.programs, program), args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + s.dir, "LC_ALL=C"}
	// pg_ctl leaves the server its output, so a pipe would never end.
	out, err := os.Create(filepath.Join(s.dir, "said"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	said, _ := os.ReadFile(out.Name())
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", program, args, err, said)
	}
	return strings.TrimSpace(string(said))
}

func (s *server) sql(t *testing.T, db, statement string) string {
	t.Helper()
	return s.must(t, "psql", "-h", s.dir, "-p", "5432", "-U", "tester", "-d", db, "-XAtqc", statement)
}

func (s *server) databases(t *testing.T) string {
	t.Helper()
	return strings.ReplaceAll(s.sql(t, "postgres", `SELECT datname FROM pg_database WHERE datname LIKE 'liftoff%' ORDER BY 1`), "\n", " ")
}

// files counts the database folders on disk, to see what a cancelled copy leaves.
func (s *server) files(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.dir, "data/base"))
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// connect keeps a session open to db until the returned function is called.
func (s *server) connect(t *testing.T, db string) func() {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.programs, "psql"), "-h", s.dir, "-p", "5432", "-U", "tester", "-d", db, "-Xq")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sessions := func() string {
		return s.sql(t, "postgres", `SELECT count(*) FROM pg_stat_activity WHERE datname = '`+db+`'`)
	}
	for i := 0; sessions() == "0"; i++ {
		if i > 100 {
			t.Fatal("no session with " + db)
		}
		time.Sleep(20 * time.Millisecond)
	}
	closed := false
	leave := func() {
		if closed {
			return
		}
		closed = true
		_ = in.Close()
		_ = cmd.Wait()
		for i := 0; sessions() != "0" && i < 100; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Cleanup(leave)
	return leave
}

func (s *server) repo(t *testing.T) fixture {
	t.Helper()
	f := repo(t)
	for _, p := range []string{"createdb", "psql", "pg_dump"} {
		f.write(t, "bin/"+p, "#!/bin/sh\nexec '"+filepath.Join(s.programs, p)+"' \"$@\"\n", 0o755)
	}
	f.env = slices.DeleteFunc(f.env, func(kv string) bool { return strings.HasPrefix(kv, "PG") })
	f.env = append(f.env, "PGHOST="+s.dir, "PGPORT=5432", "PGUSER=tester")
	f.real = s
	return f
}

const (
	people = `SELECT count(*) || ' ' || max(name) FROM people`
	whole  = "1000 person 999"
)

// recorded fails unless the config names the database that Postgres has.
func (s *server) recorded(t *testing.T, f fixture, name string) {
	t.Helper()
	cluster, oid, _ := strings.Cut(s.sql(t, "postgres", `SELECT system_identifier || ' ' || (SELECT oid FROM pg_database WHERE datname = '`+owned(name)+`') FROM pg_control_system()`), " ")
	got := f.table(t, name, ".database_identity")
	if oid == "" || !strings.Contains(got, `cluster_id = "`+cluster+`"`) || !strings.Contains(got, "oid = "+oid) {
		t.Errorf("Postgres has %s of %s, and the record says\n%s", oid, cluster, got)
	}
}

func TestRealPostgresCopy(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	name, f := wt+"copied", s.repo(t)
	f.ok(t, f.bkit, "design", name, "--db", "copy")
	if got := s.sql(t, owned(name), people); got != whole {
		t.Errorf("the copy holds %q", got)
	}
	s.recorded(t, f, name)
	s.sql(t, owned(name), `DELETE FROM people`)
	f.finish(t, name)
	f.ok(t, f.bkit, "wash", name, "--yes")
	if got := s.databases(t); got != "liftoff" {
		t.Errorf("left: %s", got)
	}
	f.gone(t, name)
}

func TestRealPostgresEmpty(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	name, f := wt+"empty", s.repo(t)
	f.ok(t, f.bkit, "design", name, "--db", "empty")
	s.recorded(t, f, name)
	if got := s.sql(t, owned(name), `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'`); got != "0" {
		t.Errorf("%s tables", got)
	}
	f.finish(t, name)
	// Go Kit has no wash without questions, but its reconcile finishes one.
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "remove", "--force", filepath.Join(f.dir, "root", name))
	if r := f.run(t, f.kit, "root", "reconcile", "--yes"); r.code != 0 || s.databases(t) != "liftoff" {
		t.Errorf("Go Kit's reconcile: exit %d, left %s\n%s%s", r.code, s.databases(t), r.out, r.err)
	}
	other := wt + "bygo"
	if r := f.run(t, f.kit, "root", "design", other, "--non-interactive", "--db", "empty"); r.code != 0 {
		t.Fatalf("Go Kit's design: exit %d\n%s%s", r.code, r.out, r.err)
	}
	s.recorded(t, f, other)
	f.finish(t, other)
	f.ok(t, f.bkit, "wash", other, "--yes")
	if got := s.databases(t); got != "liftoff" {
		t.Errorf("left: %s", got)
	}
}

func TestRealPostgresBusySource(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	name, f := wt+"busy", s.repo(t)
	f.ok(t, f.bkit, "design", name, "--db", "none")
	leave := s.connect(t, "liftoff")
	f.fails(t, "--allow-pg-dump", "db", name, "--mode", "copy")
	if got := s.databases(t); got != "liftoff" {
		t.Errorf("a refused copy left %s", got)
	}
	if got := f.table(t, name, ".database_create_intent"); got != "" {
		t.Errorf("a refused copy is still marked as begun: %s", got)
	}
	f.ok(t, f.bkit, "db", name, "--mode", "copy", "--allow-pg-dump")
	if got := s.sql(t, owned(name), people); got != whole {
		t.Errorf("the restored dump holds %q", got)
	}
	s.recorded(t, f, name)
	leave()
	f.finish(t, name)
	f.ok(t, f.bkit, "wash", name, "--yes")
}

func TestRealPostgresCtrlC(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	name, f := wt+"halted", s.repo(t)
	f.ok(t, f.bkit, "design", name, "--db", "none")
	before := s.files(t)
	// Postgres waits five seconds for others to leave the source, so the copy cannot be over yet.
	leave := s.connect(t, "liftoff")
	w := f.open(t, "db", name, "--mode", "copy")
	for i := 0; !strings.Contains(s.sql(t, "postgres", `SELECT string_agg(query, ' ') FROM pg_stat_activity WHERE state = 'active' AND query LIKE 'CREATE DATABASE%'`), "TEMPLATE"); i++ {
		if i > 100 {
			t.Fatalf("no copy began:\n%s", w.text())
		}
		time.Sleep(20 * time.Millisecond)
	}
	w.signal(2)
	w.wait("exit=")
	if got := s.sql(t, "postgres", `SELECT count(*) FROM pg_stat_activity WHERE query LIKE 'CREATE DATABASE%' AND state = 'active' AND pid <> pg_backend_pid()`); got != "0" {
		t.Error("Postgres is still copying")
	}
	leave()
	if s.databases(t) != "liftoff" || s.files(t) != before {
		t.Errorf("left %s and %d folders instead of %d", s.databases(t), s.files(t), before)
	}
	f.ok(t, f.bkit, "db", name, "--mode", "copy")
	s.recorded(t, f, name)
	f.finish(t, name)
	f.ok(t, f.bkit, "wash", name, "--yes")
}

func TestRealPostgresKeeps(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	name, f := wt+"kept", s.repo(t)
	f.ok(t, f.bkit, "design", name, "--db", "empty")
	f.finish(t, name)
	db, record := owned(name), f.read(t, "state/config.toml")
	still := func(why string, dbs string) {
		t.Helper()
		f.fails(t, why, "wash", name, "--yes")
		if got := s.databases(t); got != dbs {
			t.Errorf("after a refusal: %s", got)
		}
		f.write(t, "state/config.toml", record, 0o600)
	}
	s.sql(t, "postgres", `ALTER DATABASE `+db+` RENAME TO liftoff_elsewhere`)
	still("was renamed", "liftoff liftoff_elsewhere")
	s.sql(t, "postgres", `CREATE DATABASE `+db)
	still("no longer the database", "liftoff liftoff_elsewhere "+db)
	s.sql(t, "postgres", `DROP DATABASE `+db)
	s.sql(t, "postgres", `ALTER DATABASE liftoff_elsewhere RENAME TO `+db)
	leave := s.connect(t, db)
	f.fails(t, "still connected", "wash", name, "--yes")
	if got := s.databases(t); got != "liftoff "+db {
		t.Errorf("after a refused drop: %s", got)
	}
	leave()
	f.ok(t, f.bkit, "wash", name, "--yes")
	if got := s.databases(t); got != "liftoff" {
		t.Errorf("left: %s", got)
	}
}

// A worktree that was never adopted has no slot, like one that design never finished. Only the
// second has nothing in its database, and a wash that broke off must not mix them up.
func TestAnotherWashStillWarnsAboutTheDatabase(t *testing.T) {
	t.Parallel()
	s := startPostgres(t)
	f := s.repo(t)
	name := wt + "stray"
	dir := filepath.Join(f.dir, master)
	f.write(t, master+"/.git/info/exclude", "backend/.env\n", 0o644)
	f.git(t, dir, "worktree", "add", "-q", filepath.Join(f.dir, "root", name), "-b", name, "master")
	f.write(t, "root/"+name+"/backend/.env", "SQLALCHEMY_DATABASE_NAME="+owned(name)+"\n", 0o600)
	s.sql(t, "postgres", `CREATE DATABASE `+owned(name))
	f.failGit(t, "worktree remove")
	c := f.open(t, "wash", name)
	c.wait("no commits of its own")
	c.press("\r")
	c.wait("enter again")
	c.press("\r")
	c.wait("not completely washed")
	c.press("\r")
	c.end(1)
	mustContain(t, f.table(t, name, ""), "cleanup_pending = true")
	r := f.run(t, f.bkit, "root", "wash", name, "--yes")
	if r.code != 1 || !strings.Contains(r.out, "no commits of its own show that the work is done") || !strings.Contains(s.databases(t), owned(name)) {
		t.Errorf("exit %d, left %s\n%s%s", r.code, s.databases(t), r.out, r.err)
	}
}
