package liftoff

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Service identifies one runnable component.
type Service string

const (
	SvcApp     Service = "app"
	SvcAdmin   Service = "admin"
	SvcAPI     Service = "api"
	SvcAdminBE Service = "admin_be"
	SvcMCP     Service = "mcp"
	SvcCelery  Service = "celery"
	SvcBeat    Service = "beat"
)

// AllServices in canonical start order.
var AllServices = []Service{SvcApp, SvcAdmin, SvcAPI, SvcAdminBE, SvcMCP, SvcCelery, SvcBeat}

// DefaultServices are the ones turned on by `kit play` defaults. Admin (both
// halves) is opt-in: it is rarely needed while working on the app, and its
// Vite dev server plus uvicorn are the expensive pair to keep warm.
var DefaultServices = []Service{SvcApp, SvcAPI, SvcCelery, SvcBeat}

// Label is the user-facing service name shown in pickers, lineup, and tree.
func (s Service) Label() string {
	switch s {
	case SvcApp:
		return "app frontend"
	case SvcAdmin:
		return "admin frontend"
	case SvcAPI:
		return "app backend"
	case SvcAdminBE:
		return "admin backend"
	case SvcMCP:
		return "mcp"
	case SvcCelery:
		return "celery worker"
	case SvcBeat:
		return "celery beat"
	}
	return string(s)
}

// DisplayServices is the deduped UI list — beat is folded into celery
// (always paired; toggling "celery" flips both).
var DisplayServices = []Service{SvcApp, SvcAdmin, SvcAPI, SvcAdminBE, SvcCelery}

// IsServiceAlive treats port-listening as truth for ported services —
// `uvicorn --reload` re-execs into a fresh process, leaving kit's
// recorded PID dead even though the service is healthy. Celery (no
// port) falls back to PID liveness and is alive if either celery or
// beat is up.
func IsServiceAlive(name string, svc Service, ports Ports) bool {
	if svc == SvcCelery {
		return StatusOf(name, SvcCelery, ports).Alive || StatusOf(name, SvcBeat, ports).Alive
	}
	if port := ServicePort(svc, ports); port > 0 {
		return PortListening(port)
	}
	return StatusOf(name, svc, ports).Alive
}

// serviceUp is IsServiceAlive without folding beat into celery: for celery it
// reports the worker alone.
func serviceUp(name string, svc Service, ports Ports) bool {
	if svc == SvcCelery {
		return StatusOf(name, SvcCelery, ports).Alive
	}
	return IsServiceAlive(name, svc, ports)
}

// AliveServices lists every managed service that is up, including opt-in
// services such as MCP that DisplayServices leaves out. Use it for decisions
// about running processes; use RunningCount for display.
func AliveServices(name string, ports Ports) []Service {
	var alive []Service
	for _, svc := range AllServices {
		if serviceUp(name, svc, ports) {
			alive = append(alive, svc)
		}
	}
	return alive
}

// RunningCount returns (alive, total) over DisplayServices.
func RunningCount(name string, ports Ports) (int, int) {
	alive := 0
	for _, svc := range DisplayServices {
		if IsServiceAlive(name, svc, ports) {
			alive++
		}
	}
	return alive, len(DisplayServices)
}

// ServicePort returns the assigned port (0 if the service has no port).
func ServicePort(svc Service, p Ports) int {
	switch svc {
	case SvcApp:
		return p.App
	case SvcAdmin:
		return p.Admin
	case SvcAPI:
		return p.API
	case SvcAdminBE:
		return p.AdminBE
	case SvcMCP:
		return p.MCP
	}
	return 0
}

// LaunchSpec is everything needed to spawn a service.
type LaunchSpec struct {
	Worktree string
	Service  Service
	Cwd      string
	Argv     []string // command + args, ready for exec.Command
	Env      []string // additional env, merged with os.Environ
}

// pyVenv returns the python venv for backend services: KIT_PY_VENV, then the
// py_venv setting, then ~/.envs/py314.
func pyVenv() string {
	var setting string
	if c, err := LoadConfig(); err == nil {
		setting = c.Settings.PyVenv
	}
	home, _ := os.UserHomeDir()
	return resolve("KIT_PY_VENV", setting, filepath.Join(home, ".envs", "py314"))
}

// shellWrap wraps a command in `bash -lc 'source <venv>/bin/activate && exec <cmd>'`
// so backend services run inside the configured venv. Frontend commands skip wrapping.
func shellWrap(cmd string) []string {
	venv := pyVenv()
	full := fmt.Sprintf(`source %q/bin/activate >/dev/null 2>&1 || true; exec %s`, venv, cmd)
	return []string{"bash", "-lc", full}
}

// SpecFor returns the LaunchSpec for a service with the worktree's Celery
// broker applied: backend services get the broker env, and an isolated worker
// consumes every queue.
func SpecFor(worktree, worktreePath string, svc Service, p Ports, b CeleryBroker) LaunchSpec {
	spec := baseSpec(worktree, worktreePath, svc, p)
	if svc.IsBackend() {
		spec.Env = append(spec.Env, b.Env()...)
	}
	if svc == SvcCelery && b.Isolated() {
		// Only on a kit vhost: on the shared default vhost these queues hold
		// every worktree's tasks, and this worker would run them with its code.
		spec.Argv = shellWrap(celeryWorkerCmd(CeleryQueues(worktreePath)))
	}
	return spec
}

// celeryWorkerCmd builds the dev worker command. Celery defaults to one child
// per CPU core, so every idle worktree otherwise keeps a full prefork pool
// resident. The config.toml limits cap that; zero keeps Celery's default.
func celeryWorkerCmd(queues string) string {
	cmd := "celery -A common.celery worker --loglevel=INFO"
	if queues != "" {
		cmd += " -Q " + queues
	}
	if c, err := LoadConfig(); err == nil {
		if c.Settings.CeleryConcurrency > 0 {
			cmd += fmt.Sprintf(" --concurrency=%d", c.Settings.CeleryConcurrency)
		}
		if c.Settings.CeleryMaxTasksPerChild > 0 {
			cmd += fmt.Sprintf(" --max-tasks-per-child=%d", c.Settings.CeleryMaxTasksPerChild)
		}
	}
	return cmd
}

func baseSpec(worktree, worktreePath string, svc Service, p Ports) LaunchSpec {
	port := ServicePort(svc, p)
	switch svc {
	case SvcApp:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "frontend", "app"),
			Argv:     []string{"yarn", "dev", "--port", fmt.Sprint(port), "--strictPort"},
			Env: []string{
				fmt.Sprintf("VITE_APP_API_URL=http://localhost:%d/api", p.API),
				fmt.Sprintf("VITE_APP_BASE_URL=http://localhost:%d", p.App),
				fmt.Sprintf("VITE_APP_SHORT_BASE_URL=localhost:%d", p.App),
			},
		}
	case SvcAdmin:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "frontend", "admin"),
			Argv:     []string{"yarn", "dev", "--port", fmt.Sprint(port), "--strictPort"},
			Env: []string{
				fmt.Sprintf("VITE_APP_API_URL=http://localhost:%d/api", p.AdminBE),
				fmt.Sprintf("VITE_APP_BASE_URL=http://localhost:%d", p.Admin),
				fmt.Sprintf("VITE_APP_LIFTOFF_BASE_URL=http://localhost:%d", p.App),
				fmt.Sprintf("VITE_APP_SHORT_BASE_URL=localhost:%d", p.Admin),
			},
		}
	case SvcAPI:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "backend"),
			Argv: shellWrap(fmt.Sprintf(
				"uvicorn api.app:create_app --factory --host 127.0.0.1 --port %d --reload",
				port)),
		}
	case SvcAdminBE:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "backend"),
			Argv: shellWrap(fmt.Sprintf(
				"uvicorn admin.admin_app:create_admin_app --factory --host 127.0.0.1 --port %d --reload",
				port)),
		}
	case SvcMCP:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "backend"),
			Argv: shellWrap(fmt.Sprintf(
				"uvicorn mcp_server.app:create_app --factory --host 127.0.0.1 --port %d --reload",
				port)),
		}
	case SvcCelery:
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "backend"),
			Argv:     shellWrap(celeryWorkerCmd("")),
		}
	case SvcBeat:
		// celery beat writes its schedule shelve (celerybeat-schedule.{db,dir,
		// bak,dat}) into its CWD by default — which is the worktree's backend/,
		// so it shows up as untracked junk in git status. Redirect it into the
		// kit run dir (already created before launch) to keep the repo clean.
		schedule := filepath.Join(RunDirPath(worktree), "celerybeat-schedule")
		return LaunchSpec{
			Worktree: worktree,
			Service:  svc,
			Cwd:      filepath.Join(worktreePath, "backend"),
			Argv: shellWrap(fmt.Sprintf(
				"celery -A common.celery beat --loglevel=INFO --schedule %q",
				schedule)),
		}
	}
	return LaunchSpec{}
}

// StartService spawns the service detached, writes pid+log+cmd files,
// and returns its PID. Concurrent starts reuse the recorded live process.
// Does not wait for readiness; use WaitForPort/WaitForPID.
func StartService(spec LaunchSpec) (int, error) {
	var pid int
	err := WithWorkspaceLock("start:"+spec.Worktree+":"+string(spec.Service), func() error {
		if current := ReadPID(spec.Worktree, string(spec.Service)); IsAlive(current) {
			pid = current
			return nil
		}
		var err error
		pid, err = startService(spec)
		return err
	})
	return pid, err
}

func startService(spec LaunchSpec) (int, error) {
	// Make sure the run dir exists before we open the log file in it.
	if _, err := RunDir(spec.Worktree); err != nil {
		return 0, err
	}
	logPath := LogFile(spec.Worktree, string(spec.Service))
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	// logFile is closed after we hand it to the child.
	defer logFile.Close()

	body := fmt.Sprintf("cwd: %s\nargv: %s\nenv: %s\nstarted: %s\n",
		spec.Cwd, strings.Join(spec.Argv, " "),
		strings.Join(spec.Env, " "), time.Now().UTC().Format(time.RFC3339))
	_ = os.WriteFile(CmdFile(spec.Worktree, string(spec.Service)), []byte(body), 0o644)

	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Cwd
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), spec.Env...)
	cmd.Env = append(cmd.Env, serviceTag(spec.Worktree, spec.Service))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start %s: %w", spec.Service, err)
	}
	pid := cmd.Process.Pid
	if err := WritePID(spec.Worktree, string(spec.Service), pid); err != nil {
		_ = KillGroup(pid)
		return 0, err
	}
	// Detach child from this Go process — we don't want to reap it.
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

// ServiceStatus describes a service's current state.
type ServiceStatus struct {
	Service   Service
	PID       int
	Alive     bool
	Port      int
	Listening bool
}

// StatusOf returns the live status for a service.
func StatusOf(worktree string, svc Service, p Ports) ServiceStatus {
	pid := ReadPID(worktree, string(svc))
	alive := IsAlive(pid)
	port := ServicePort(svc, p)
	listening := false
	if alive && port > 0 {
		listening = PortListening(port)
	}
	return ServiceStatus{
		Service:   svc,
		PID:       pid,
		Alive:     alive,
		Port:      port,
		Listening: listening,
	}
}

// FindSharedCeleryOwner returns a live worker other than self that is not on a
// kit-private vhost. Only such a worker consumes the tasks of a worker on the
// shared broker; a worker on its own vhost cannot conflict with it.
func FindSharedCeleryOwner(self string) (owner string, pid int) {
	for _, w := range liveCeleryWorkers() {
		if w.name == self {
			continue
		}
		if strings.HasPrefix(RecordedBroker(w.name, SvcCelery), localBroker+"/kit-") {
			continue
		}
		return w.name, w.pid
	}
	return "", 0
}

type celeryWorker struct {
	name string
	pid  int
}

// liveCeleryWorkers lists every worktree whose celery pid is alive, including
// run directories no longer in state.
func liveCeleryWorkers() []celeryWorker {
	seen := map[string]bool{}
	var out []celeryWorker
	add := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		if p := ReadPID(name, string(SvcCelery)); p > 0 && IsAlive(p) {
			out = append(out, celeryWorker{name, p})
		}
	}
	if st, err := LoadConfig(); err == nil {
		for name := range st.Worktrees {
			add(name)
		}
	}
	home, _ := os.UserHomeDir()
	runRoot := filepath.Join(home, ".config", "kit", "run")
	if v := os.Getenv("KIT_RUN_DIR"); v != "" {
		runRoot = v
	}
	if entries, err := os.ReadDir(runRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				add(e.Name())
			}
		}
	}
	return out
}

// FindCeleryOwner scans every worktree's celery.pid and returns the worktree
// name + pid of the live celery, if any. Returns "" if nothing is running.
func FindCeleryOwner() (owner string, pid int) {
	st, err := LoadConfig()
	if err != nil {
		return "", 0
	}
	for name := range st.Worktrees {
		p := ReadPID(name, string(SvcCelery))
		if p > 0 && IsAlive(p) {
			return name, p
		}
	}
	// Also check any run dir not in state (orphaned).
	home, _ := os.UserHomeDir()
	runRoot := filepath.Join(home, ".config", "kit", "run")
	if v := os.Getenv("KIT_RUN_DIR"); v != "" {
		runRoot = v
	}
	entries, err := os.ReadDir(runRoot)
	if err != nil {
		return "", 0
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := ReadPID(e.Name(), string(SvcCelery))
		if p > 0 && IsAlive(p) {
			return e.Name(), p
		}
	}
	return "", 0
}
