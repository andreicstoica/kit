package parity

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Process tags are not isolated the way files are: a stop finds every process
// on the machine tagged with the worktree's name. So these tests only use
// names that no real worktree has.
const wt = "zz-parity-"

// spare returns slot, or another one when a program on this machine uses one of its ports.
func spare(slot int) int {
	for _, base := range []int{3000, 3001, 9000, 9001, 9002} {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+10*slot))
		if err != nil {
			return slot - 40
		}
		l.Close()
	}
	return slot
}

// services sets up worktrees that can really be started, on the given slots.
func services(t *testing.T, slots map[string]int) fixture {
	t.Helper()
	f := newFixture(t)
	cfg := "# keep this comment\nschema = 2\n\n[settings]\n  celery_concurrency = 2\n\n[worktrees]\n"
	for name, slot := range slots {
		cfg += fmt.Sprintf("  [worktrees.%s]\n    slot = %d\n    created = 2026-01-02T03:04:05Z\n    last_used = 2026-01-02T03:04:05Z\n", name, slot)
		for _, d := range []string{"frontend/app", "frontend/admin", "backend"} {
			if err := os.MkdirAll(filepath.Join(f.dir, "root", name, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.write(t, "state/config.toml", cfg, 0o600)
	for _, d := range []string{"root/liftoff-app-master/.git", "venv/bin"} {
		if err := os.MkdirAll(filepath.Join(f.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bin/yarn", "bin/rabbitmqctl", "venv/bin/uvicorn", "venv/bin/celery"} {
		_ = os.Remove(filepath.Join(f.dir, name))
		if err := os.Symlink(fakeSvc, filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.write(t, "venv/bin/activate", "PATH="+filepath.Join(f.dir, "venv/bin")+":$PATH\n", 0o644)
	f.env = append(f.env, "KIT_PY_VENV="+filepath.Join(f.dir, "venv"))
	t.Cleanup(func() {
		for name := range slots {
			for _, pid := range f.pids(name) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	return f
}

// pids lists every fake process that ran for a worktree, grandchildren included.
func (f fixture) pids(name string) []int {
	var out []int
	for _, d := range []string{"frontend/app", "frontend/admin", "backend"} {
		data, _ := os.ReadFile(filepath.Join(f.dir, "root", name, d, "pids"))
		for _, line := range strings.Fields(string(data)) {
			if pid, err := strconv.Atoi(line); err == nil {
				out = append(out, pid)
			}
		}
	}
	return out
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func (f fixture) living(name string) []int {
	return slices.DeleteFunc(f.pids(name), func(pid int) bool { return !alive(pid) })
}

func (f fixture) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f fixture) ok(t *testing.T, bin string, args ...string) string {
	t.Helper()
	r := f.run(t, bin, "root", args...)
	if r.code != 0 {
		t.Fatalf("%s %v: exit %d\n%s", filepath.Base(bin), args, r.code, r.out)
	}
	return normalize(r.out)
}

// steps drops PIDs and order, which differ between runs.
func steps(out string) string {
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if at := strings.Index(l, " (pid "); at >= 0 {
			lines[i] = l[:at]
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// Each binary starts the services and the other one stops them.
func TestPlayAndPauseAcrossBinaries(t *testing.T) {
	t.Parallel()
	name := wt + "cross"
	f := services(t, map[string]int{name: spare(81)})
	var played, paused, records [2]string
	for i, pair := range [][2]string{{f.kit, f.bkit}, {f.bkit, f.kit}} {
		played[i] = steps(f.ok(t, pair[0], "play", name, "--only", "app,api,celery"))
		// Four services, each with a grandchild.
		if n := len(f.living(name)); n != 8 {
			t.Errorf("run %d: %d processes, want 8\n%s", i, n, played[i])
		}
		for _, svc := range []string{"app", "api", "celery", "beat"} {
			record := f.read(t, "run/"+name+"/"+svc+".cmd")
			records[i] += record[:strings.Index(record, "started: ")]
		}
		if again := f.ok(t, pair[1], "play", name, "--only", "app,api"); !strings.Contains(again, "app frontend already running") {
			t.Errorf("run %d: a second play did not find the running service:\n%s", i, again)
		}
		paused[i] = steps(f.ok(t, pair[1], "pause", name))
		if left := f.living(name); len(left) != 0 {
			t.Errorf("run %d: still running after pause: %v", i, left)
		}
		if files, _ := filepath.Glob(filepath.Join(f.dir, "run", name, "*.pid")); len(files) != 0 {
			t.Errorf("run %d: PID files left: %v", i, files)
		}
	}
	for what, got := range map[string][2]string{"play": played, "pause": paused, "launch records": records} {
		if got[0] != got[1] {
			t.Errorf("%s differs\n--- first\n%s\n--- second\n%s", what, got[0], got[1])
		}
	}
	mustContain(t, f.read(t, "bin/rabbitmqctl.log"), "set_permissions -p kit-"+name+" guest .* .* .*")
}

func TestPlayKeepsTheRestOfTheConfig(t *testing.T) {
	t.Parallel()
	name := wt + "config"
	f := services(t, map[string]int{name: spare(82)})
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"    future_key = \"x\" # note\n", 0o600)
	before := strings.Split(f.read(t, "state/config.toml"), "\n")
	f.ok(t, f.bkit, "play", name, "--only", "app")
	after := strings.Split(f.read(t, "state/config.toml"), "\n")
	if len(before) != len(after) {
		t.Fatalf("line count changed:\n%s", strings.Join(after, "\n"))
	}
	for i := range before {
		if isTime := strings.Contains(before[i], "last_used"); isTime == (before[i] == after[i]) {
			t.Errorf("line %d: %q became %q", i, before[i], after[i])
		}
	}
	if info, _ := os.Stat(filepath.Join(f.dir, "state/config.toml")); info.Mode().Perm() != 0o600 {
		t.Errorf("mode is now %v", info.Mode())
	}
	f.ok(t, f.kit, "slots")
}

// Both binaries at once must not start a service twice or lose a config write.
func TestSimultaneousPlay(t *testing.T) {
	t.Parallel()
	a, b := wt+"race-a", wt+"race-b"
	f := services(t, map[string]int{a: spare(83), b: spare(84)})
	var wg sync.WaitGroup
	for _, bin := range []string{f.kit, f.bkit, f.kit, f.bkit} {
		for _, name := range []string{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if r := f.run(t, bin, "root", "play", name, "--only", "app"); r.code != 0 {
					t.Errorf("%s play %s: exit %d\n%s", filepath.Base(bin), name, r.code, r.out)
				}
			}()
		}
	}
	wg.Wait()
	for _, name := range []string{a, b} {
		if n := len(f.pids(name)); n != 2 {
			t.Errorf("%s: %d processes were started, want one service and its child", name, n)
		}
	}
	if strings.Contains(f.read(t, "state/config.toml"), "last_used = 2026-01-02") {
		t.Errorf("a last_used write was lost:\n%s", f.read(t, "state/config.toml"))
	}
}

func TestServiceThatDiesIsReportedAtOnce(t *testing.T) {
	t.Parallel()
	name := wt + "dies"
	f := services(t, map[string]int{name: spare(85)})
	f.write(t, "root/"+name+"/frontend/app/die", "", 0o644)
	start := time.Now()
	r := f.run(t, f.bkit, "root", "play", name, "--only", "app")
	if r.code != 1 || !strings.Contains(r.out, "process died during startup") {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
	mustContain(t, f.ok(t, f.bkit, "log", name), "app yarn started")
}

func TestStubbornServiceIsKilled(t *testing.T) {
	t.Parallel()
	name := wt + "stubborn"
	f := services(t, map[string]int{name: spare(86)})
	f.write(t, "root/"+name+"/frontend/app/stubborn", "", 0o644)
	f.ok(t, f.bkit, "play", name, "--only", "app")
	f.ok(t, f.bkit, "pause", name)
	if left := f.living(name); len(left) != 0 {
		t.Errorf("still running: %v", left)
	}
}

// After a reboot a recorded PID can belong to anything.
func TestPauseLeavesAReusedPIDAlone(t *testing.T) {
	t.Parallel()
	name := wt + "reused"
	f := services(t, map[string]int{name: spare(87)})
	other := exec.Command("/bin/sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := os.MkdirAll(filepath.Join(f.dir, "run", name), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "run/"+name+"/celery.pid", strconv.Itoa(other.Process.Pid)+"\n", 0o644)
	f.write(t, "run/"+name+"/celery.cmd", "cwd: /\nargv: celery\nenv: \nstarted: 2026-01-02T03:04:05Z\n", 0o644)
	mustContain(t, f.ok(t, f.bkit, "pause", name), "is no longer")
	if !alive(other.Process.Pid) {
		t.Error("an unrelated process was stopped")
	}
}

func TestPauseLeavesAForeignListenerAlone(t *testing.T) {
	t.Parallel()
	name := wt + "foreign"
	f := services(t, map[string]int{name: spare(88)})
	l, err := net.Listen("tcp", "127.0.0.1:3880")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	r := f.run(t, f.bkit, "root", "pause", name)
	if want := fmt.Sprintf("port 3880 is held by pid %d", os.Getpid()); r.code != 1 || !strings.Contains(r.out, want) {
		t.Errorf("exit %d, want %q in:\n%s", r.code, want, r.out)
	}
}

func TestRestart(t *testing.T) {
	t.Parallel()
	name := wt + "restart"
	f := services(t, map[string]int{name: spare(89)})
	cache := filepath.Join(f.dir, "root", name, "frontend/app/node_modules/.vite")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.kit, "play", name, "--only", "app")
	old := f.living(name)
	f.ok(t, f.bkit, "restart", name)
	if _, err := os.Stat(cache); err == nil {
		t.Error("the Vite cache is still there")
	}
	now := f.living(name)
	if len(now) != 2 || slices.ContainsFunc(now, func(p int) bool { return slices.Contains(old, p) }) {
		t.Errorf("before %v, after %v", old, now)
	}
}

func TestSharedBrokerNeverGetsASecondWorker(t *testing.T) {
	t.Parallel()
	a, b := wt+"shared-a", wt+"shared-b"
	f := services(t, map[string]int{a: spare(90), b: spare(91)})
	f.env = append(f.env, "CELERY_BROKER_URL=amqps://mq.example.com")
	f.ok(t, f.bkit, "play", a, "--only", "celery")
	out := f.ok(t, f.bkit, "play", b, "--only", "celery,api")
	mustContain(t, out, "celery skipped: "+a+" runs the worker")
	mustContain(t, out, "start app backend on :9910")
	if _, err := os.Stat(filepath.Join(f.dir, "bin/rabbitmqctl.log")); err == nil {
		t.Error("created a vhost although the user chose the broker")
	}
}

func TestUnfinishedDatabaseBlocksBackends(t *testing.T) {
	t.Parallel()
	name := wt + "database"
	f := services(t, map[string]int{name: spare(92)})
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"    database_deferred = true\n", 0o600)
	if r := f.run(t, f.bkit, "root", "play", name); r.code != 1 {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
	if started := f.pids(name); len(started) != 0 {
		t.Errorf("started %v", started)
	}
}

func TestPauseAllNeedsYes(t *testing.T) {
	t.Parallel()
	f := services(t, map[string]int{wt + "all": spare(93)})
	if r := f.run(t, f.bkit, "root", "pause", "--all"); r.code != 1 {
		t.Errorf("exit %d without --yes", r.code)
	}
}

// Services are recognized by a tag that is the same in every fixture and on the real setup, and
// --all covers master. So this stops a real master app, also one that starts while it runs.
func TestPauseAll(t *testing.T) {
	if os.Getenv("KIT_TEST_PAUSE_ALL") != "1" {
		t.Skip("set KIT_TEST_PAUSE_ALL=1 on a machine where no Kit services run")
	}
	env, err := exec.Command("ps", "-E", "-ww", "-axo", "pid=,command=").Output()
	if err != nil || strings.Contains(string(env), "KIT_SERVICE=master/") {
		t.Skip("a real master service may be running")
	}
	for _, port := range []int{3000, 3001, 9000, 9001, 9002} {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("localhost:%d", port), time.Second); err == nil {
			c.Close()
			t.Skipf("port %d is in use", port)
		}
	}
	a, b := wt+"every-a", wt+"every-b"
	f := services(t, map[string]int{a: spare(94), b: spare(95)})
	f.ok(t, f.kit, "play", a, "--only", "app,celery")
	f.ok(t, f.bkit, "play", b, "--only", "api")
	f.ok(t, f.bkit, "pause", "--all", "--yes")
	if left := append(f.living(a), f.living(b)...); len(left) != 0 {
		t.Errorf("still running: %v", left)
	}
	mustContain(t, f.ok(t, f.bkit, "pause", "--all", "--yes"), "nothing to stop")
}

// While Go's side holds a lock, bkit must wait and then carry on.
func TestPlayWaitsForGoLocks(t *testing.T) {
	for i, lock := range []string{"config", "start"} {
		t.Run(lock, func(t *testing.T) {
			t.Parallel()
			name := wt + "lock-" + lock
			f := services(t, map[string]int{name: spare(79 - i)})
			path := filepath.Join(f.dir, "state/config.lock")
			if lock == "start" {
				path = filepath.Join(f.dir, "state/workspace-locks", fmt.Sprintf("%x.lock", sha256.Sum256([]byte("start:"+name+":app"))))
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			held, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			before := f.read(t, "state/config.toml")
			done := make(chan result, 1)
			go func() { done <- f.run(t, f.bkit, "root", "play", name, "--only", "app") }()
			time.Sleep(700 * time.Millisecond)
			if n := len(f.pids(name)); n != 0 {
				t.Errorf("started %d processes while the lock was held", n)
			}
			if lock == "config" && f.read(t, "state/config.toml") != before {
				t.Error("wrote the config while the lock was held")
			}
			if err := syscall.Flock(int(held.Fd()), syscall.LOCK_UN); err != nil {
				t.Fatal(err)
			}
			r := <-done
			// The fake service starts its child a moment after it opens its port.
			for end := time.Now().Add(3 * time.Second); len(f.pids(name)) != 2 && time.Now().Before(end); {
				time.Sleep(20 * time.Millisecond)
			}
			if r.code != 0 || len(f.pids(name)) != 2 {
				t.Errorf("exit %d, %d processes\n%s", r.code, len(f.pids(name)), r.out)
			}
		})
	}
}
