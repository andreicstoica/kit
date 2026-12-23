package parity

// A stand-in for a Postgres server and its client programs. It keeps one file per database, holding
// that database's ID, in the fixture's HOME. No test may reach a real server.

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var postgresPrograms = []string{"createdb", "dropdb", "pg_dump", "pg_dumpall", "pg_restore", "psql"}

// exposed says how a program started with this fixture's environment could reach a real server.
func (f fixture) exposed() string {
	env := map[string]string{}
	for _, kv := range f.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if f.real != nil {
		return f.real.exposed(f, env)
	}
	for _, p := range postgresPrograms {
		found := false
		for _, dir := range filepath.SplitList(env["PATH"]) {
			if info, err := os.Stat(filepath.Join(dir, p)); err != nil || info.IsDir() {
				continue
			}
			found = true
			at := filepath.Join(dir, p)
			if dir != filepath.Join(f.dir, "bin") {
				return p + " would run " + at
			}
			if real, err := filepath.EvalSymlinks(at); err != nil || real != at {
				return p + " leads out of the fixture, to " + real
			}
		}
		if !found {
			return p + " has no stand-in"
		}
	}
	// A folder that does not exist holds no server's socket.
	if host := env["PGHOST"]; !strings.HasPrefix(host, f.dir+"/") {
		return "PGHOST is " + strconv.Quote(host)
	} else if _, err := os.Stat(host); err == nil {
		return "PGHOST exists"
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if strings.HasPrefix(k, "PG") && k != "PGHOST" && k != "PGPORT" {
			return k + " is set"
		}
	}
	return ""
}

// postgres starts the stand-in with master's database. Afterwards no call may have touched
// anything but a test worktree's own database.
func (f fixture) postgres(t *testing.T) {
	t.Helper()
	for _, p := range []string{"createdb", "pg_dump", "psql"} {
		f.use(t, p)
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "home/databases"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.database(t, "liftoff", 100)
	t.Cleanup(func() {
		for _, c := range strings.Split(f.asked(), "\n") {
			for _, m := range changesDatabase.FindAllStringSubmatch(c, -1) {
				if !strings.HasPrefix(m[1], owned(wt)) {
					t.Errorf("a command touched %s: %s", m[1], c)
				}
			}
		}
		if data, err := os.ReadFile(filepath.Join(f.dir, "home/databases/liftoff")); err != nil || string(data) != "100" {
			t.Errorf("master's database is no longer as it was: %q %v", data, err)
		}
	})
}

var changesDatabase = regexp.MustCompile(`(?:(?:CREATE|ALTER) DATABASE|DROP DATABASE IF EXISTS|^createdb|^dropdb|^restore into) "?([^" ]+)`)

// owned is the name of a worktree's own database.
func owned(name string) string { return "liftoff_" + strings.ReplaceAll(name, "-", "_") }

func (f fixture) database(t *testing.T, name string, id int) {
	t.Helper()
	f.write(t, "home/databases/"+name, strconv.Itoa(id), 0o600)
}

func (f fixture) databases(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "home/databases"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

// asked is every call to the stand-in so far.
func (f fixture) asked() string {
	data, _ := os.ReadFile(filepath.Join(f.dir, "home/calls"))
	return string(data)
}

const testCluster = "7000000000000000001"

var (
	byName   = regexp.MustCompile(`datname = '([^']+)'\), ''\)`)
	byID     = regexp.MustCompile(`WHERE oid = (\d+)`)
	sizeOf   = regexp.MustCompile(`pg_database_size\('([^']+)'\)`)
	guard    = regexp.MustCompile(`<> '(\d+)' OR .*datname = '([^']+)' AND oid <> (\d+)\) OR .*oid = (\d+) AND datname <> '([^']+)'\) THEN RAISE EXCEPTION`)
	creation = regexp.MustCompile(`^CREATE DATABASE "([^"]+)"( TEMPLATE "liftoff" STRATEGY file_copy)?$`)
	drop     = regexp.MustCompile(`^DROP DATABASE IF EXISTS "([^"]+)"$`)
)

// failure ends the program the way psql ends: 1 for a failed statement, 2 for a lost server.
type failure struct {
	code int
	text string
}

func (f failure) Error() string { return f.text }

func clusterID() string {
	if data, err := os.ReadFile(home("cluster")); err == nil {
		return strings.TrimSpace(string(data))
	}
	return testCluster
}

func listDatabases() map[string]int {
	out := map[string]int{}
	entries, _ := os.ReadDir(home("databases"))
	for _, e := range entries {
		data, _ := os.ReadFile(home("databases/" + e.Name()))
		out[e.Name()], _ = strconv.Atoi(string(data))
	}
	return out
}

func fakePostgres(program string, args []string) error {
	if program == "createdb" {
		note("createdb " + strings.Join(args, " "))
		return createFake(args[0], len(args) > 1)
	}
	if program == "pg_dump" {
		note("pg_dump " + strings.Join(args, " "))
		fmt.Println("-- data of master")
		if knob("dump-hangs") {
			_ = os.WriteFile(home("dump-pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
			time.Sleep(30 * time.Second)
		}
		if knob("dump-fails") {
			return failure{1, "pg_dump: error: query failed"}
		}
		return nil
	}
	target := flag(args, "-d")
	var statements []string
	for i, a := range args {
		if (a == "-c" || a == "-Atc") && i+1 < len(args) {
			statements = append(statements, args[i+1])
		}
	}
	if len(statements) == 0 {
		note("restore into " + target)
		for knob("restore-waits") && !knob("dump-pid") {
			time.Sleep(10 * time.Millisecond)
		}
		if knob("restore-fails") {
			return failure{3, "ERROR:  type \"vector\" does not exist"}
		}
		data, err := io.ReadAll(os.Stdin)
		if err == nil {
			note(fmt.Sprintf("restored %d bytes", len(data)))
		}
		return err
	}
	note("psql " + strings.Join(statements, " ;; "))
	if target != "postgres" {
		return failure{2, "fake psql: unexpected database " + target}
	}
	if knob("server-down") {
		return failure{2, "psql: error: connection to server on socket failed: No such file or directory"}
	}
	if strings.Contains(strings.Join(statements, " "), "pg_control_system") && knob("no-permission") {
		return failure{1, "ERROR:  permission denied for function pg_control_system"}
	}
	for _, s := range statements {
		if err := answerFake(s); err != nil {
			return err
		}
	}
	return nil
}

func answerFake(s string) error {
	all := listDatabases()
	switch {
	case strings.HasPrefix(s, "DO "):
		// Go Kit quotes with $kit$, which ends at the next one.
		if body, ok := strings.CutPrefix(s, "DO $kit$"); ok && strings.Index(body, "$kit$") != len(body)-len("$kit$") {
			return failure{1, "ERROR:  syntax error after $kit$"}
		}
		if strings.HasPrefix(s, "DO '") {
			s = strings.ReplaceAll(s, "''", "'")
		}
		if data, err := os.ReadFile(home("swap-before-drop")); err == nil {
			// Someone replaces the database after bkit looked and before it drops.
			_ = os.WriteFile(home("databases/"+string(data)), []byte("999"), 0o600)
			all = listDatabases()
		}
		m := guard.FindStringSubmatch(s)
		if m == nil {
			return failure{1, "ERROR:  syntax error in the guard"}
		}
		id, _ := strconv.Atoi(m[3])
		bad := m[1] != clusterID() || m[2] != m[5] || m[3] != m[4]
		if have, ok := all[m[2]]; ok && have != id {
			bad = true
		}
		for n, have := range all {
			if have == id && n != m[2] {
				bad = true
			}
		}
		if bad {
			return failure{1, "ERROR:  Kit PostgreSQL ownership changed; refusing database cleanup"}
		}
	case drop.MatchString(s):
		name := drop.FindStringSubmatch(s)[1]
		if knob("drop-waits") {
			_ = os.WriteFile(home("dropping"), nil, 0o600)
			for knob("drop-waits") {
				time.Sleep(10 * time.Millisecond)
			}
			// bkit may be gone by now, so a test cannot learn this from it.
			defer func() { _ = os.WriteFile(home("drop-ended"), nil, 0o600) }()
		}
		if knob("drop-fails") {
			return failure{1, "ERROR:  database \"" + name + "\" is being accessed by other users\nDETAIL:  There is 1 other session using the database."}
		}
		_ = os.Remove(home("databases/" + name))
	case creation.MatchString(s):
		m := creation.FindStringSubmatch(s)
		return createFake(m[1], m[2] != "")
	case strings.Contains(s, "pg_control_system"):
		id := 0
		if m := byName.FindStringSubmatch(s); m != nil {
			id = all[m[1]]
		} else if m := byID.FindStringSubmatch(s); m != nil {
			for _, have := range all {
				if strconv.Itoa(have) == m[1] {
					id = have
				}
			}
			// Go Kit asks only for one under another name.
			if m := regexp.MustCompile(`datname <> '([^']+)'`).FindStringSubmatch(s); m != nil && all[m[1]] == id {
				id = 0
			}
		} else {
			return failure{1, "ERROR:  fake psql does not know this question"}
		}
		shown := ""
		if id != 0 {
			shown = strconv.Itoa(id)
		}
		// bkit asks in one go whether the database it knows has another name.
		if m := regexp.MustCompile(`count\(\*\).*oid = (\d+) AND datname <> '([^']+)'`).FindStringSubmatch(s); m != nil {
			renamed := 0
			for n, have := range all {
				if strconv.Itoa(have) == m[1] && n != m[2] {
					renamed = 1
				}
			}
			shown += fmt.Sprintf("\t%d", renamed)
		}
		fmt.Printf("%s\t%s\n", clusterID(), shown)
		if data, err := os.ReadFile(home("next-cluster")); err == nil {
			// The next connection reaches another server.
			_ = os.WriteFile(home("cluster"), data, 0o600)
			_ = os.RemoveAll(home("databases"))
			_ = os.MkdirAll(home("databases"), 0o755)
			_ = os.WriteFile(home("databases/liftoff"), []byte("100"), 0o600)
		}
	case sizeOf.MatchString(s):
		fmt.Println(6_000_000_000)
	case strings.Contains(s, "pg_ls_dir"):
		if knob("copying") {
			fmt.Println(1_500_000_000)
		} else {
			fmt.Println(0)
		}
	case strings.HasPrefix(s, "SELECT datname FROM pg_database WHERE datname IN"):
		for n := range all {
			if strings.Contains(s, "'"+n+"'") {
				fmt.Println(n)
			}
		}
	}
	return nil
}

func createFake(name string, template bool) error {
	if _, ok := listDatabases()[name]; ok {
		return failure{1, "ERROR:  database \"" + name + "\" already exists"}
	}
	if data, err := os.ReadFile(filepath.Join(os.Getenv("KIT_STATE_DIR"), "config.toml")); err == nil {
		_ = os.WriteFile(home("config-at-creation"), data, 0o600)
	}
	if template && knob("source-busy") {
		return failure{1, "ERROR:  source database \"liftoff\" is being accessed by other users\nDETAIL:  There is 1 other session using the database."}
	}
	if knob("create-fails") {
		return failure{1, "ERROR:  permission denied to create database"}
	}
	if knob("copy-waits") {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT)
		_ = os.WriteFile(home("copying"), nil, 0o600)
		for knob("copy-waits") {
			select {
			case <-stop:
				note("cancelled by SIGINT")
				if !knob("deaf") {
					_ = os.Remove(home("copying"))
					return failure{1, "ERROR:  canceling statement due to user request"}
				}
			case <-time.After(10 * time.Millisecond):
			}
		}
		_ = os.Remove(home("copying"))
	}
	next := 500
	for _, id := range listDatabases() {
		next = max(next, id+1)
	}
	if err := os.WriteFile(home("databases/"+name), []byte(strconv.Itoa(next)), 0o600); err != nil {
		return err
	}
	if knob("no-permission-after") {
		_ = os.WriteFile(home("no-permission"), nil, 0o600)
	}
	if knob("read-only-after") {
		_ = os.Chmod(os.Getenv("KIT_STATE_DIR"), 0o500)
	}
	if knob("connection-lost") {
		return failure{2, "server closed the connection unexpectedly"}
	}
	return nil
}

func TestNoTestReachesARealPostgres(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if why := f.exposed(); why != "" {
		t.Fatal(why)
	}
	f.postgres(t)
	if why := f.exposed(); why != "" {
		t.Fatal(why)
	}
	// The guard notices each way out.
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "psql"), []byte("#!/bin/sh\nexit 97\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	with := func(kv string) string {
		g := f
		g.env = append(slices.Clone(f.env), kv)
		return g.exposed()
	}
	for _, kv := range []string{"PATH=" + elsewhere, "PATH=" + filepath.Join(f.dir, "bin") + ":" + elsewhere, "PGHOST=/tmp", "PGHOST=", "PGHOST=localhost", "PGSERVICE=prod", "PGHOSTADDR=127.0.0.1"} {
		if with(kv) == "" {
			t.Errorf("%s went unnoticed", kv)
		}
	}
	if err := os.Remove(filepath.Join(f.dir, "bin/psql")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "psql"), filepath.Join(f.dir, "bin/psql")); err != nil {
		t.Fatal(err)
	}
	if f.exposed() == "" {
		t.Error("a link out of the fixture went unnoticed")
	}
	// bkit names these programs without a folder, so that PATH decides.
	for _, dir := range []string{"../core", "../cli"} {
		// grep says as little about a folder that is not there as about one without a match.
		if found, _ := filepath.Glob(dir + "/*.blood"); len(found) == 0 {
			t.Fatalf("no sources in %s", dir)
		}
	}
	source, err := exec.Command("grep", "-rnE", `/(createdb|dropdb|pg_dump|pg_restore|psql)\b`, "../core", "../cli", "--include=*.blood").Output()
	// Only 1 means that it looked and found nothing.
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("bkit names a Postgres program by its path, or grep failed: %v\n%s", err, source)
	}
}
