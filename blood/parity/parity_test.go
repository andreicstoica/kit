// Package parity runs Go Kit and bkit on the same isolated fixture and compares
// what each prints. Set BKIT to the bkit binary; without it these tests skip.
package parity

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const config = `schema = 2

[worktrees]
  [worktrees.alpha]
    slot = 97
    created = 2026-01-02T03:04:05Z
    last_used = 2026-01-02T03:04:05Z
    branch = "alpha"
  [worktrees.login-fix]
    slot = 98
    created = 2026-01-02T03:04:05Z
    last_used = 2026-02-02T03:04:05Z
    parked = true
`

// Built once for the whole package.
var goKit, fakeSvc string

func TestMain(m *testing.M) { os.Exit(runAll(m)) }

func runAll(m *testing.M) int {
	if os.Getenv("BKIT") == "" {
		return m.Run()
	}
	dir, err := os.MkdirTemp("", "kit-parity")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	goKit, fakeSvc = filepath.Join(dir, "kit"), filepath.Join(dir, "fakesvc")
	for out, pkg := range map[string]string{goKit: "github.com/andreicstoica/kit", fakeSvc: "github.com/andreicstoica/kit/blood/parity/fakesvc"} {
		if msg, err := exec.Command("go", "build", "-o", out, pkg).CombinedOutput(); err != nil {
			panic(string(msg))
		}
	}
	return m.Run()
}

type fixture struct {
	dir  string
	kit  string
	bkit string
	env  []string
	// real is set only for a fixture that uses the server this test run started.
	real *server
}

// eventually reports whether ok came true within limit.
func eventually(limit time.Duration, ok func() bool) bool {
	for end := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
		if ok() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// sink collects what a running program writes, to be read while it runs.
type sink struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

// lock takes one of Kit's file locks and returns how to let it go.
func (f fixture) lock(t *testing.T, name string) (release func()) {
	t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	// Closing the file lets the lock go.
	return func() {
		t.Helper()
		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// workspaceLock is the file that Kit locks for key.
func workspaceLock(key string) string {
	return fmt.Sprintf("state/workspace-locks/%x.lock", sha256.Sum256([]byte(key)))
}

type result struct {
	out  string
	err  string
	code int
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	bkit := os.Getenv("BKIT")
	if bkit == "" {
		t.Skip("set BKIT to a built bkit binary")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{dir: dir, bkit: bkit, kit: goKit}
	for _, d := range []string{"home", "state", "run/alpha", "root", "bin"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Anything that reaches outside the fixture hits a stub that fails loudly.
	for _, name := range []string{"brew", "codesign", "createdb", "dropdb", "gh", "gt", "herdr", "launchctl", "open", "osascript", "pg_dump", "pg_dumpall", "pg_restore", "psql", "rex", "yarn"} {
		f.write(t, "bin/"+name, "#!/bin/sh\necho \"parity: blocked "+name+"\" >&2\nexit 97\n", 0o755)
	}
	f.write(t, "state/config.toml", config, 0o600)
	f.env = []string{
		"HOME=" + filepath.Join(dir, "home"),
		"PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin",
		"KIT_STATE_DIR=" + filepath.Join(dir, "state"),
		"KIT_RUN_DIR=" + filepath.Join(dir, "run"),
		"KIT_ROOT=" + filepath.Join(dir, "root"),
		"PGHOST=" + filepath.Join(dir, "no-postgres"), "PGPORT=1",
		"TERM=xterm-256color",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"KIT_NO_UPDATE_CHECK=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}
	return f
}

func (f fixture) write(t *testing.T, name, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// command is how every Kit is started, and every program that starts one. It refuses an
// environment that could reach the real setup. It runs in the fixture's root.
func (f fixture) command(t *testing.T, bin string, args ...string) *exec.Cmd {
	t.Helper()
	// Of two entries with one name, the program gets the last.
	env := map[string]string{}
	for _, kv := range f.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, key := range []string{"HOME", "KIT_STATE_DIR", "KIT_RUN_DIR", "KIT_ROOT"} {
		if !strings.HasPrefix(filepath.Clean(env[key]), f.dir+"/") {
			// Not Fatal, which only the test's own goroutine may call.
			panic(t.Name() + ": refusing to run without an isolated " + key)
		}
	}
	if why := f.exposed(); why != "" {
		panic(t.Name() + ": refusing to run near a real Postgres: " + why)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = filepath.Join(f.dir, "root"), f.env
	return cmd
}

func (f fixture) run(t *testing.T, bin, cwd string, args ...string) result {
	t.Helper()
	cmd := f.command(t, bin, args...)
	cmd.Dir = filepath.Join(f.dir, cwd)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%s %v: %v", bin, args, err)
	}
	return result{out: out.String(), err: errs.String(), code: cmd.ProcessState.ExitCode()}
}

var (
	ansi   = regexp.MustCompile("\x1b\\[[0-9;]*m|\x1b\\]8;[^\x1b]*\x1b\\\\")
	spaces = regexp.MustCompile(`[ \t]+`)
)

// normalize drops what may differ on purpose: color, column padding, blank
// lines and the binary's own name.
func normalize(s string) string {
	s = strings.ReplaceAll(ansi.ReplaceAllString(s, ""), "bkit ", "kit ")
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(spaces.ReplaceAllString(line, " ")); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// same fails unless both binaries exit alike and print the same thing, and
// returns the shared output so a case can check that it says something.
func (f fixture) same(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	want, got := f.run(t, f.kit, cwd, args...), f.run(t, f.bkit, cwd, args...)
	if strings.Contains(got.out, "\x1b") {
		t.Errorf("bkit %v wrote escape codes to a pipe", args)
	}
	if want.code != got.code {
		t.Errorf("%v: exit kit=%d bkit=%d", args, want.code, got.code)
	}
	w, g := normalize(want.out), normalize(got.out)
	if w != g {
		t.Errorf("%v differs\n--- kit\n%s\n--- bkit\n%s", args, w, g)
	}
	return g
}

func mustContain(t *testing.T, out, want string) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestSlots(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mustContain(t, f.same(t, "root", "slots"), "slot 98 login-fix :3980 :3981 :9980 :9981")
}

func TestLinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mustContain(t, f.same(t, "root", "links", "alpha"), "app http://localhost:3970 stopped")
	f.same(t, "root", "ports", "Liftoff-Login-Fix")
	f.same(t, "root", "links", "master")
	f.same(t, "root", "links", "Bad_Name")
}

// Vite listens on ::1 only, so each loopback address is checked by itself. Not
// parallel: the other tests expect these ports to be free.
func TestLinksSeesEitherLoopback(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct{ addr, want string }{
		{"127.0.0.1:9970", "api http://localhost:9970/api ● running"},
		{"[::1]:3970", "app http://localhost:3970 ● running"},
	} {
		l, err := net.Listen("tcp", c.addr)
		if err != nil {
			t.Fatal(err)
		}
		mustContain(t, f.same(t, "root", "links", "alpha"), c.want)
		l.Close()
	}
}

func TestLinksReadsBrokerOfLiveWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	worker := exec.Command("/bin/sleep", "60")
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(worker.Process.Pid) + "\n"
	f.write(t, "run/alpha/celery.pid", pid, 0o644)
	f.write(t, "run/alpha/celery.cmd", "cwd: /\nargv: celery\nenv: A=1 CELERY_BROKER_URL=amqp://localhost/kit-alpha\n", 0o644)
	mustContain(t, f.same(t, "root", "links", "alpha"), "celery broker: vhost kit-alpha")

	_ = worker.Process.Kill()
	_ = worker.Wait()
	if out := f.same(t, "root", "links", "alpha"); strings.Contains(out, "celery broker") {
		t.Errorf("a dead worker still shows a broker:\n%s", out)
	}
}

func TestWorktreeFromCurrentDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	git := func(cwd string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = filepath.Join(f.dir, cwd), f.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("root", "init", "-q", "-b", "master", "liftoff-app-master")
	git("root/liftoff-app-master", "commit", "-q", "--allow-empty", "-m", "x")
	git("root/liftoff-app-master", "worktree", "add", "-q", "../alpha")
	git("root/liftoff-app-master", "worktree", "add", "-q", "../loose")
	if err := os.MkdirAll(filepath.Join(f.dir, "root/alpha/deep/er"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.same(t, "root/alpha/deep/er", "links"), "alpha slot 97")
	mustContain(t, f.same(t, "root/liftoff-app-master", "links"), "master slot 0")

	names := f.run(t, f.bkit, "root", "names").out
	if want := "master\nalpha\nlogin-fix\nloose\n"; names != want {
		t.Errorf("names = %q, want %q", names, want)
	}
}

func TestBrokenConfigIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", "[worktrees\n", 0o600)
	for _, bin := range []string{f.kit, f.bkit} {
		if r := f.run(t, bin, "root", "slots"); r.code != 1 {
			t.Errorf("%s: exit %d, want 1", filepath.Base(bin), r.code)
		}
	}
}
