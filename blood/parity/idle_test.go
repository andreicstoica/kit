package parity

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Services are found by a tag that is the same on the whole machine, so every worktree here is
// named after wt, and master is never one of them.

var idleSlots atomic.Int64

// idleSlot is one that no other test uses, so that these slow tests can run side by side.
func idleSlot() int { return spare(60 + int(idleSlots.Add(1))) }

// idlers starts services in Git worktrees that nobody has used for a long time. Rex runs and shows
// nothing.
func idlers(t *testing.T, services_ map[string]string) fixture {
	t.Helper()
	slots := map[string]int{}
	for name := range services_ {
		if !strings.HasPrefix(name, wt) {
			t.Fatalf("%s may be a real worktree", name)
		}
		slots[name] = idleSlot()
	}
	f := services(t, slots)
	for i, v := range f.env {
		if strings.HasPrefix(v, "PATH=") {
			f.env[i] = v + ":/usr/sbin"
		}
	}
	f.rexShows(t, "")
	for name, only := range services_ {
		dir := filepath.Join(f.dir, "root", name)
		f.write(t, "root/"+name+"/notes", "one\n", 0o644)
		f.git(t, dir, "init", "-q")
		f.git(t, dir, "add", "notes")
		f.git(t, dir, "commit", "-qm", "one")
		f.ok(t, f.bkit, "play", name, "--only", only)
		f.unused(t, name)
	}
	return f
}

// rexShows makes Rex report one pane, or none. Both programs read the same answer.
func (f fixture) rexShows(t *testing.T, block string) {
	t.Helper()
	sessions, windows := "", ""
	if block != "" {
		sessions = `{"session_id":"s:1","label":"x"}`
		windows = `{"session_id":"s:1","label":"x","windows":[{"window_id":"w:1","blocks":[` + block + `]}],"detached_blocks":{}}`
	}
	f.write(t, "home/ls.json", `{"sessions":[`+sessions+`]}`, 0o644)
	f.write(t, "home/do.json", `{"sessions":[`+windows+`],"blocks":[`+block+`],"unread":{}}`, 0o644)
	f.write(t, "bin/rex", "#!/bin/sh\nexec cat \"$HOME/$1.json\"\n", 0o755)
}

var (
	startedLine = regexp.MustCompile(`(?m)^started: .*$`)
	usedLine    = regexp.MustCompile(`last_used = .*`)
	long        = "2026-01-02T03:04:05Z"
)

// unused moves everything that counts as use into the past.
func (f fixture) unused(t *testing.T, name string) {
	t.Helper()
	records, _ := filepath.Glob(filepath.Join(f.dir, "run", name, "*.cmd"))
	for _, path := range records {
		rel, _ := filepath.Rel(f.dir, path)
		f.write(t, rel, startedLine.ReplaceAllString(f.read(t, rel), "started: "+long), 0o600)
	}
	f.write(t, "state/config.toml", usedLine.ReplaceAllString(f.read(t, "state/config.toml"), "last_used = "+long), 0o600)
}

type watched struct {
	Fingerprint string    `json:"fingerprint"`
	Since       time.Time `json:"since"`
	Observed    time.Time `json:"observed"`
}

func (f fixture) watched(t *testing.T) map[string]watched {
	t.Helper()
	out := map[string]watched{}
	if err := json.Unmarshal([]byte(f.read(t, "state/idle-state.json")), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// waited pretends that name has been watched for three hours.
func (f fixture) waited(t *testing.T, name string) {
	t.Helper()
	f.ok(t, f.bkit, "idle", "--apply")
	all := f.watched(t)
	w, ok := all[name]
	if !ok {
		t.Fatalf("%s is not being watched: %s", name, f.ok(t, f.bkit, "idle"))
	}
	w.Since = w.Since.Add(-3 * time.Hour)
	all[name] = w
	raw, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "state/idle-state.json", string(raw), 0o600)
}

func TestIdlePausesOnlyWhatNobodyUses(t *testing.T) {
	t.Parallel()
	name, other := wt+"idle", wt+"idle-other"
	f := idlers(t, map[string]string{name: "app,api", other: "app"})

	seconds := regexp.MustCompile(`idle for \d+s`)
	kit := seconds.ReplaceAllString(f.ok(t, f.kit, "idle"), "idle for Ns")
	bkit := seconds.ReplaceAllString(f.ok(t, f.bkit, "idle"), "idle for Ns")
	if kit != bkit {
		t.Errorf("--- kit\n%s\n--- bkit\n%s", kit, bkit)
	}
	mustContain(t, bkit, name+": observed idle for Ns; threshold 2h0m0s")
	if _, err := os.Stat(filepath.Join(f.dir, "state/idle-state.json")); err == nil {
		t.Error("a look without --apply was remembered")
	}

	// The two programs agree on what they saw, so changing from one to the other loses no time.
	f.ok(t, f.kit, "idle", "--apply")
	before := f.watched(t)
	f.ok(t, f.bkit, "idle", "--apply")
	for n, w := range f.watched(t) {
		if w.Fingerprint != before[n].Fingerprint || !w.Since.Equal(before[n].Since) {
			t.Errorf("%s started over:\n%+v\n%+v", n, before[n], w)
		}
	}

	f.waited(t, name)
	if out := f.ok(t, f.bkit, "idle"); !strings.Contains(out, name+": eligible for pause") || len(f.living(name)) == 0 {
		t.Fatalf("a dry run must only say so:\n%s", out)
	}
	others := f.living(other)
	if out := strings.TrimSpace(f.ok(t, f.bkit, "idle", "--apply")); out != name+": paused" {
		t.Errorf("got %q", out)
	}
	if left := f.living(name); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
	if now := f.living(other); len(others) == 0 || len(now) != len(others) {
		t.Errorf("the other worktree went from %v to %v", others, now)
	}
	if _, still := f.watched(t)[name]; still {
		t.Error("the wait did not start over")
	}
	mustContain(t, f.ok(t, f.bkit, "idle"), name+": no recorded services running")
}

func TestIdleJSONMatchesGo(t *testing.T) {
	t.Parallel()
	name := wt + "idle-json"
	f := idlers(t, map[string]string{name: "app"})
	read := func(bin string) []map[string]any {
		var rows []map[string]any
		if err := json.Unmarshal([]byte(f.run(t, bin, "root", "idle", "--json").out), &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			delete(r, "idle_since")
		}
		return rows
	}
	if kit, bkit := fmt.Sprint(read(f.kit)), fmt.Sprint(read(f.bkit)); kit != bkit || !strings.Contains(bkit, name) {
		t.Errorf("--- kit\n%s\n--- bkit\n%s", kit, bkit)
	}
}

// Each sign of use blocks a pause that is otherwise due, and both programs name the same one.
func TestIdleSeesEverySignOfUse(t *testing.T) {
	t.Parallel()
	name := wt + "idle-used"
	f := idlers(t, map[string]string{name: "app"})
	dir := filepath.Join(f.dir, "root", name)
	blocked := func(reason string) {
		t.Helper()
		for _, bin := range []string{f.kit, f.bkit} {
			if out := f.ok(t, bin, "idle"); !strings.Contains(out, name+": "+reason) {
				t.Errorf("%s: want %q in %s", filepath.Base(bin), reason, out)
			}
		}
		// Even when the wait was over a moment ago.
		if out := f.ok(t, f.bkit, "idle", "--apply"); strings.Contains(out, "paused") || len(f.living(name)) == 0 {
			t.Fatalf("paused in spite of %q: %s", reason, out)
		}
	}
	due := func() { t.Helper(); f.waited(t, name) }

	due()
	f.write(t, "bin/rex", "#!/bin/sh\nexit 1\n", 0o755)
	blocked("terminal activity unavailable")

	agent := func(state string) string {
		p := fmt.Sprintf(`{"pid":%d,"name":"claude","cwd":%q}`, os.Getpid(), dir)
		return `{"creator_name":"com.superlogical.terminal","session_id":"s:1","process":{"foreground":` + p + `},"program_status":{"records":[{"state":"` + state + `","updated_at":"` + long + `","owner":` + p + `}]}}`
	}
	f.rexShows(t, agent("idle"))
	due()
	f.rexShows(t, agent("working"))
	blocked("agent is working")
	f.rexShows(t, strings.Replace(agent("idle"), `"records":[`, `"records":[],"x":[`, 1))
	blocked("unknown agent or foreground job activity")
	f.rexShows(t, "")

	due()
	job := exec.Command("/bin/sleep", "30")
	job.Dir = dir
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	blocked("job or editor process " + strconv.Itoa(job.Process.Pid) + " is present")
	_ = job.Process.Kill()
	_ = job.Wait()

	due()
	slot, err := strconv.Atoi(regexp.MustCompile(`slot = (\d+)`).FindStringSubmatch(f.read(t, "state/config.toml"))[1])
	if err != nil {
		t.Fatal(err)
	}
	// The service holds only IPv4, so the test can be both ends of a connection on IPv6.
	l, err := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", 3000+10*slot))
	if err != nil {
		t.Fatal(err)
	}
	client, err := net.Dial("tcp6", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	blocked("open client connection")
	client.Close()
	server.Close()
	l.Close()

	// A second edit of a file that was already changed.
	f.write(t, "root/"+name+"/notes", "two\n", 0o644)
	due()
	f.write(t, "root/"+name+"/notes", "six\n", 0o644)
	blocked("observed idle for 0s")
	f.git(t, dir, "commit", "-qam", "two")
	blocked("observed idle for 0s")

	// Kit was used.
	due()
	f.write(t, "state/config.toml", usedLine.ReplaceAllString(f.read(t, "state/config.toml"), "last_used = "+time.Now().UTC().Format(time.RFC3339)), 0o600)
	blocked("observed idle for")
	f.unused(t, name)

	// Nothing above is still in the way.
	due()
	if out := strings.TrimSpace(f.ok(t, f.bkit, "idle", "--apply")); out != name+": paused" {
		t.Errorf("got %q", out)
	}
}

func TestIdleLeavesProtectedWorktreesAlone(t *testing.T) {
	t.Parallel()
	name := wt + "idle-kept"
	f := idlers(t, map[string]string{name: "app"})
	config := f.read(t, "state/config.toml")
	for _, mark := range []string{"parked", "cleanup_pending"} {
		f.write(t, "state/config.toml", config, 0o600)
		f.waited(t, name)
		f.write(t, "state/config.toml", strings.Replace(config, "    slot = ", "    "+mark+" = true\n    slot = ", 1), 0o600)
		f.ok(t, f.bkit, "idle", "--apply")
		mustContain(t, f.ok(t, f.bkit, "idle"), name+": protected workspace")
	}
	if len(f.living(name)) == 0 {
		t.Error("stopped a protected worktree")
	}
}

// stray runs a fake service that does not belong to the fixture's worktree.
func (f fixture) stray(t *testing.T, tag string) int {
	t.Helper()
	dir := filepath.Join(f.dir, "elsewhere")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fakeSvc, "child")
	cmd.Dir, cmd.Env = dir, append(f.env, "KIT_SERVICE="+tag)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "pids")); err == nil {
			break
		}
	}
	return cmd.Process.Pid
}

// A process tagged for another worktree is not touched. One with this worktree's tag that works
// elsewhere belongs to another setup, and then nothing is stopped at all.
func TestIdleLeavesOtherTaggedProcessesAlone(t *testing.T) {
	t.Parallel()
	name := wt + "idle-tags"
	f := idlers(t, map[string]string{name: "app"})
	f.waited(t, name)
	other := f.stray(t, wt+"idle-tags2/app")
	same := f.stray(t, name+"/app")
	if out := f.ok(t, f.bkit, "idle"); !strings.Contains(out, "service ownership is unknown") {
		t.Errorf("got %s", out)
	}
	f.ok(t, f.bkit, "idle", "--apply")
	if !alive(same) || !alive(other) || len(f.living(name)) == 0 {
		t.Fatal("stopped something without proof")
	}

	p, _ := os.FindProcess(same)
	_ = p.Kill()
	_, _ = p.Wait()
	f.waited(t, name)
	mustContain(t, f.ok(t, f.bkit, "idle", "--apply"), name+": paused")
	if !alive(other) || len(f.living(name)) > 0 {
		t.Errorf("other alive %v, own left %v", alive(other), f.living(name))
	}
}

func TestIdleStopNeverEscalatesLongWork(t *testing.T) {
	t.Parallel()
	name := wt + "idle-long"
	f := services(t, map[string]int{name: idleSlot()})
	f.write(t, "root/"+name+"/frontend/app/stubborn", "", 0o644)
	f = f.again(t, name, "app")
	f.waited(t, name)
	before := f.living(name)
	r := f.run(t, f.bkit, "root", "idle", "--apply")
	if r.code != 1 || !strings.Contains(r.err, "app is still draining; no SIGKILL sent") {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if now := f.living(name); len(now) != len(before) || len(now) == 0 {
		t.Errorf("went from %v to %v", before, now)
	}
	f.read(t, "run/"+name+"/app.pid")
}

// again is idlers for a fixture that needed files in place first.
func (f fixture) again(t *testing.T, name, only string) fixture {
	t.Helper()
	for i, v := range f.env {
		if strings.HasPrefix(v, "PATH=") {
			f.env[i] = v + ":/usr/sbin"
		}
	}
	f.rexShows(t, "")
	dir := filepath.Join(f.dir, "root", name)
	f.git(t, dir, "init", "-q")
	f.git(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	f.ok(t, f.bkit, "play", name, "--only", only)
	f.unused(t, name)
	return f
}

func TestIdleStopRejectsChangedPIDAndPreservesOtherServices(t *testing.T) {
	t.Parallel()
	name := wt + "idle-pid"
	f := idlers(t, map[string]string{name: "app,api"})
	f.waited(t, name)
	stranger := f.stray(t, "none")
	f.write(t, "run/"+name+"/app.pid", strconv.Itoa(stranger), 0o600)
	f.ok(t, f.bkit, "idle", "--apply")
	mustContain(t, f.ok(t, f.bkit, "idle"), name+": service ownership is unknown")
	if !alive(stranger) || len(f.living(name)) == 0 {
		t.Error("stopped something on a wrong PID")
	}
}

// Only a worker with an empty queue is asked to stop, and only its parent, so that it can finish.
func TestIdleAsksCeleryFirst(t *testing.T) {
	t.Parallel()
	name := wt + "idle-celery"
	f := idlers(t, map[string]string{name: "celery"})
	celery := filepath.Join(f.dir, "venv/bin/celery")
	if err := os.Remove(celery); err != nil {
		t.Fatal(err)
	}
	f.write(t, "venv/bin/celery", "#!/bin/sh\nenv > \"$HOME/celery.env\"\ncat \"$HOME/tasks\"\n", 0o755)
	for tasks, reason := range map[string]string{
		`{"w@1":[{"id":"x"}]}`: "worker has active tasks",
		"Error: no nodes":      "worker task activity unknown",
	} {
		f.write(t, "home/tasks", tasks, 0o644)
		for _, bin := range []string{f.kit, f.bkit} {
			mustContain(t, f.ok(t, bin, "idle"), name+": "+reason)
		}
	}
	f.write(t, "home/tasks", `{"w@1":[]}`, 0o644)
	f.waited(t, name)
	mustContain(t, f.read(t, "home/celery.env"), "/kit-"+name)
	worker := strings.TrimSpace(f.read(t, "run/"+name+"/celery.pid"))
	r := f.run(t, f.bkit, "root", "idle", "--apply")
	// The fake worker leaves its child behind, as one with a long task would. Beat is gone.
	left := f.living(name)
	if r.code != 1 || !strings.Contains(r.err, "celery is still draining; no SIGKILL sent") || len(left) != 1 || strconv.Itoa(left[0]) == worker {
		t.Errorf("exit %d\n%s%s\nleft %v of worker %s", r.code, r.out, r.err, left, worker)
	}
}

func TestIdleRefusesAShortWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", "schema = 2\n", 0o600)
	for _, args := range [][]string{{"idle", "--after", "14m"}, {"idle", "enable", "--after", "14m"}, {"idle", "--after", "soon"}, {"idle", "--after", "2562048h"}} {
		if r := f.run(t, f.bkit, "root", args...); r.code != 1 {
			t.Errorf("%v: exit %d\n%s", args, r.code, r.out)
		}
	}
}

// setConfig puts a line above the slot of the only worktree in the config.
func (f fixture) setConfig(t *testing.T, line string) {
	t.Helper()
	f.write(t, "state/config.toml", strings.Replace(f.read(t, "state/config.toml"), "    slot = ", "    "+line+"\n    slot = ", 1), 0o600)
}

// An api that sends its tasks to another broker is not seen by asking the worker of this one.
func TestIdleSeesServicesOnAnotherBroker(t *testing.T) {
	t.Parallel()
	name := wt + "idle-broker"
	f := idlers(t, map[string]string{name: "celery,api"})
	if err := os.Remove(filepath.Join(f.dir, "venv/bin/celery")); err != nil {
		t.Fatal(err)
	}
	f.write(t, "venv/bin/celery", "#!/bin/sh\necho '{\"w@1\":[]}'\n", 0o755)
	mustContain(t, f.ok(t, f.bkit, "idle"), name+": observed idle for")
	record := "run/" + name + "/api.cmd"
	other := strings.Replace(f.read(t, record), "/kit-"+name, "/kit-"+wt+"other", 1)
	if other == f.read(t, record) {
		t.Fatalf("no broker on record:\n%s", other)
	}
	f.write(t, record, other, 0o600)
	for _, bin := range []string{f.kit, f.bkit} {
		mustContain(t, f.ok(t, bin, "idle"), name+": worker broker ownership changed")
	}
}

func TestIdleBlocksOnWhatItCannotJudge(t *testing.T) {
	t.Parallel()
	name := wt + "idle-odd"
	f := idlers(t, map[string]string{name: "app"})
	config := f.read(t, "state/config.toml")
	says := func(reason string, bins ...string) {
		t.Helper()
		for _, bin := range bins {
			if out := f.ok(t, bin, "idle"); !strings.Contains(out, name+": "+reason) {
				t.Errorf("%s: want %q in %s", filepath.Base(bin), reason, out)
			}
		}
	}

	// A pane of its session that is no terminal.
	f.setConfig(t, `rex_session_id = "s:1"`)
	f.rexShows(t, `{"creator_name":"com.superlogical.browser","session_id":"s:1"}`)
	says("unknown terminal activity", f.kit, f.bkit)
	f.rexShows(t, "")
	f.write(t, "home/ls.json", `{"sessions":[{"session_id":"s:1","label":"x"}]}`, 0o644)
	f.write(t, "home/do.json", `{"blocks":123,"unread":{}}`, 0o644)
	says("terminal activity unavailable", f.bkit)
	f.rexShows(t, "")

	// The ports of slot 0 are master's.
	f.write(t, "state/config.toml", regexp.MustCompile(`slot = \d+`).ReplaceAllString(config, "slot = 0"), 0o600)
	says("client activity unavailable", f.bkit)
	f.write(t, "state/config.toml", config, 0o600)

	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "bin/git", "#!/bin/sh\ntest \"$1\" = status && { printf '?? ../outside\\0'; exit; }\nexec "+real+" \"$@\"\n", 0o755)
	says("code activity unavailable: git returned a path outside the worktree", f.kit, f.bkit)
}

// Someone comes back between the look and the stop.
func TestIdleLooksAgainBeforeItStops(t *testing.T) {
	t.Parallel()
	name := wt + "idle-back"
	f := idlers(t, map[string]string{name: "app"})
	f.waited(t, name)
	// The second look finds Rex broken.
	f.write(t, "bin/rex", `#!/bin/sh
test "$1" = ls && { test -e "$HOME/looked" && exit 1; touch "$HOME/looked"; }
exec cat "$HOME/$1.json"
`, 0o755)
	mustContain(t, f.ok(t, f.bkit, "idle", "--apply"), name+": activity changed before pause")
	if len(f.living(name)) == 0 {
		t.Error("stopped a worktree in use")
	}
	if _, still := f.watched(t)[name]; still {
		t.Error("the wait did not start over")
	}
}

// A renamed file is followed by its old name, and both programs read that the same way.
func TestIdleFollowsARenameLikeGo(t *testing.T) {
	t.Parallel()
	name := wt + "idle-moved"
	f := idlers(t, map[string]string{name: "app"})
	dir := filepath.Join(f.dir, "root", name)
	f.git(t, dir, "mv", "notes", "renamed")
	f.write(t, "root/"+name+"/other", "x\n", 0o644)
	f.ok(t, f.kit, "idle", "--apply")
	kit := f.watched(t)[name].Fingerprint
	f.ok(t, f.bkit, "idle", "--apply")
	if bkit := f.watched(t)[name].Fingerprint; kit == "" || bkit != kit {
		t.Errorf("kit %q, bkit %q", kit, bkit)
	}
	f.write(t, "root/"+name+"/renamed", "changed\n", 0o644)
	f.ok(t, f.bkit, "idle", "--apply")
	if f.watched(t)[name].Fingerprint == kit {
		t.Error("an edit of the renamed file was not seen")
	}
}

func TestIdleLogRotates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", "schema = 2\n", 0o600)
	if err := os.MkdirAll(filepath.Join(f.dir, "run/idle-monitor"), 0o755); err != nil {
		t.Fatal(err)
	}
	const log = "run/idle-monitor/idle.log"
	full := strings.Repeat("x", 1024*1024)
	f.write(t, log+".1", "older", 0o600)
	f.write(t, log, full, 0o600)
	f.rexShows(t, "")
	f.ok(t, f.bkit, "idle", "--apply")
	if f.read(t, log) != full || f.read(t, log+".1") != "older" {
		t.Error("rotated a log of just one MiB")
	}
	f.write(t, log, full+"x", 0o600)
	f.ok(t, f.bkit, "idle")
	if f.read(t, log+".1") != "older" {
		t.Error("a look rotated the log")
	}
	f.ok(t, f.bkit, "idle", "--apply")
	if f.exists(log) || f.read(t, log+".1") != full+"x" {
		t.Error("the log did not rotate")
	}
}

const (
	ownAgent = "Library/LaunchAgents/com.andreicstoica.bkit.idle.plist"
	goAgent  = "Library/LaunchAgents/com.andreicstoica.kit.idle.plist"
)

// launchd is a launchctl that keeps its list of agents in the fixture's home.
func launchd(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	f.write(t, "state/config.toml", "schema = 2\n", 0o600)
	f.write(t, "bin/launchctl", `#!/bin/sh
echo "$@" >> "$HOME/launchctl.log"
case "$1" in
print) test -e "$HOME/loaded.${2##*/}" ;;
bootout) rm "$HOME/loaded.${2##*/}" ;;
bootstrap) if test -e "$HOME/refuse"; then echo "Bootstrap failed: 5" >&2; exit 5; fi; touch "$HOME/loaded.$(basename "$3" .plist)" ;;
*) exit 64 ;;
esac
`, 0o755)
	return f
}

func TestIdleMonitorTurnsOnAndOff(t *testing.T) {
	t.Parallel()
	f := launchd(t)
	f.env = append(f.env, "KIT_PY_VENV="+f.dir+"/a & b")
	f.write(t, "state/idle-state.json", `{"x":{"fingerprint":"f","since":"`+long+`","observed":"`+long+`"}}`, 0o600)
	for range 2 {
		mustContain(t, f.ok(t, f.bkit, "idle", "enable", "--after", "90m"), "idle auto-pause enabled after 1h30m0s; checks every 5m")
	}
	path := filepath.Join(f.dir, "home", ownAgent)
	raw, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", path).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	var agent struct {
		Label                string
		ProgramArguments     []string
		StartInterval        int
		RunAtLoad            bool
		EnvironmentVariables map[string]string
		StandardOutPath      string
	}
	if err := json.Unmarshal(raw, &agent); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(agent.ProgramArguments, " "); got != f.bkit+" idle --apply --after 1h30m0s" || agent.StartInterval != 300 || !agent.RunAtLoad {
		t.Errorf("%+v", agent)
	}
	env := agent.EnvironmentVariables
	if env["KIT_STATE_DIR"] != f.dir+"/state" || env["KIT_RUN_DIR"] != f.dir+"/run" || env["KIT_ROOT"] != f.dir+"/root" || env["KIT_PY_VENV"] != f.dir+"/a & b" || !strings.Contains(env["PATH"], f.dir+"/bin") {
		t.Errorf("%v", env)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
	if got := strings.TrimSpace(f.read(t, "state/idle-state.json")); got != "{}" {
		t.Errorf("an old wait still counts: %s", got)
	}
	for range 2 {
		mustContain(t, f.ok(t, f.bkit, "idle", "disable"), "idle auto-pause disabled")
	}
	for _, gone := range []string{ownAgent, "loaded.com.andreicstoica.bkit.idle"} {
		if _, err := os.Stat(filepath.Join(f.dir, "home", gone)); err == nil {
			t.Errorf("%s is still there", gone)
		}
	}
	if strings.Contains(f.read(t, "home/launchctl.log"), "bootout gui/"+strconv.Itoa(os.Getuid())+"/com.andreicstoica.kit.idle") {
		t.Error("unloaded Go Kit's monitor")
	}
}

func TestIdleMonitorStandsBackForGoKit(t *testing.T) {
	t.Parallel()
	f := launchd(t)
	f.ok(t, f.kit, "idle", "enable")
	before := f.read(t, "home/"+goAgent)
	if r := f.run(t, f.bkit, "root", "idle", "enable"); r.code != 1 || !strings.Contains(r.err, "kit idle disable") {
		t.Errorf("exit %d\n%s", r.code, r.err)
	}
	mustContain(t, f.ok(t, f.bkit, "idle", "disable"), "Go Kit's idle monitor is still on")
	if f.read(t, "home/"+goAgent) != before {
		t.Error("changed Go Kit's agent")
	}
	f.read(t, "home/loaded.com.andreicstoica.kit.idle")
}

// An agent that did not load must not start by itself at the next login.
func TestIdleMonitorThatDoesNotLoadLeavesNothing(t *testing.T) {
	t.Parallel()
	f := launchd(t)
	f.write(t, "home/refuse", "", 0o644)
	if r := f.run(t, f.bkit, "root", "idle", "enable"); r.code != 1 || !strings.Contains(r.err, "Bootstrap failed: 5") {
		t.Errorf("exit %d\n%s", r.code, r.err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "home", ownAgent)); err == nil {
		t.Error("the agent's file was left behind")
	}
}
