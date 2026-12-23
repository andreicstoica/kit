package parity

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A record without a slot has no ports: those of slot 0 are master's, and master may run. It gets
// no slot either, and one in cleanup keeps the slot it still needs.
func TestRenumberSkipsRecordsWithoutASlotOfTheirOwn(t *testing.T) {
	// If something else already holds the port, this checks the same thing.
	if l, err := net.Listen("tcp", "127.0.0.1:3000"); err == nil {
		defer l.Close()
	}
	f := newFixture(t)
	const rest = "schema = 2\n[worktrees.new]\nbranch = \"new\"\n[worktrees.half]\ncleanup_pending = true\n[worktrees.going]\nslot = 93\ncleanup_pending = true\n[worktrees.old]\n"
	f.write(t, "state/config.toml", rest+"slot = 95\n", 0o600)
	if out := f.ok(t, f.bkit, "slots"); strings.Contains(out, ":3000") || !strings.Contains(out, "no slot new") {
		t.Errorf("shows master's ports for a record without a slot:\n%s", out)
	}
	out := f.ok(t, f.bkit, "slots", "renumber", "--yes")
	mustContain(t, out, "renumbered 1 slot(s)")
	if got := f.read(t, "state/config.toml"); !strings.HasPrefix(got, rest+"slot = ") || strings.Contains(got, "slot = 95") {
		t.Errorf("got\n%s", got)
	}
}

// Between the plan and the write, a worktree in cleanup takes the slot that another was to get.
func TestRenumberSeesASlotTakenMeanwhile(t *testing.T) {
	f := newFixture(t)
	const from = "schema = 2\n[worktrees." + wt + "a]\nslot = 95\n"
	f.write(t, "state/config.toml", from, 0o600)
	f.ok(t, f.bkit, "slots", "renumber", "--yes")
	slot := regexp.MustCompile(`slot = (\d+)`).FindStringSubmatch(f.read(t, "state/config.toml"))[1]
	if slot == "95" {
		t.Skip("no lower slot is free")
	}

	f.write(t, "state/config.toml", from, 0o600)
	lock, err := os.OpenFile(filepath.Join(f.dir, "state/config.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(f.bkit, "slots", "renumber", "--yes")
	cmd.Dir, cmd.Env = f.dir, f.env
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	taken := from + "[worktrees." + wt + "going]\nslot = " + slot + "\ncleanup_pending = true\n"
	f.write(t, "state/config.toml", taken, 0o600)
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || !strings.Contains(out.String(), "changed while you were looking") {
		t.Errorf("%v\n%s", err, out.String())
	}
	if got := f.read(t, "state/config.toml"); got != taken {
		t.Errorf("got\n%s", got)
	}
}

// `git worktree add` can fail after it made the folder. Git then does not list it, so there is no
// worktree to record, and bkit must not claim that wash would remove it.
func TestDesignReportsAFolderThatGitDoesNotKnow(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "half"
	f.write(t, "bin/git", `#!/bin/sh
case " $* " in *" worktree add "*) mkdir -p "$5" && echo mine > "$5/kept"; echo "fatal: disk full" >&2; exit 128 ;; esac
exec /usr/bin/git "$@"
`, 0o755)
	r := f.run(t, f.bkit, "root", "design", name, "--non-interactive", "--no-graphite")
	if r.code != 1 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	folder := filepath.Join(f.dir, "root", name)
	mustContain(t, r.err, "Git left a folder at "+folder+" that it does not know as a worktree")
	if strings.Contains(r.err, "bkit wash") {
		t.Errorf("offers a wash that cannot work: %s", r.err)
	}
	if strings.Contains(f.read(t, "state/config.toml"), name) {
		t.Error("recorded a worktree that Git does not have")
	}
	if got := f.read(t, "root/"+name+"/kept"); got != "mine\n" {
		t.Errorf("the folder changed: %q", got)
	}
}

// Every command that takes a worktree offers names, under its aliases and behind its options.
func TestCompletionCoversEveryCommandWithAWorktree(t *testing.T) {
	t.Parallel()
	f := onPath(t)
	const all, features = "master\nalpha\nlogin-fix", "alpha\nlogin-fix"
	for _, shell := range []string{"zsh", "bash"} {
		for _, word := range []string{"links", "ports", "urls", "stop", "bounce", "logs", "diff", "submit", "open", "swap", "gtab", "focus", "close"} {
			if got := f.complete(t, shell, "bkit", word, ""); got != all {
				t.Errorf("%s %s: %q", shell, word, got)
			}
		}
		for _, word := range []string{"rm", "remove", "park", "resume", "db"} {
			if got := f.complete(t, shell, "bkit", word, ""); got != features {
				t.Errorf("%s %s: %q", shell, word, got)
			}
		}
		if got := f.complete(t, shell, "bkit", "agent", "launch", "--harness", "fx", ""); got != features {
			t.Errorf("%s agent launch: %q", shell, got)
		}
		for _, words := range [][]string{{"open", "--layout", "simple", ""}, {"swap", "-e", "zed", ""}, {"focus", "--backend", "rex", ""}} {
			if got := f.complete(t, shell, append([]string{"bkit"}, words...)...); got != all {
				t.Errorf("%s %v: %q", shell, words, got)
			}
		}
		for _, words := range [][]string{{"open", "--layout", ""}, {"swap", "-e", ""}, {"close", "alpha", ""}, {"new", ""}, {"slots", ""}, {"agent", ""}, {"agent", "install", ""}, {"agent", "launch", "alpha", ""}, {"agent", "launch", "--model", ""}} {
			if got := f.complete(t, shell, append([]string{"bkit"}, words...)...); strings.Contains(got, "alpha") {
				t.Errorf("%s %v offered names: %q", shell, words, got)
			}
		}
	}
}

// Go Kit: completeAdoptCandidates.
func TestCompletionOffersOnlyNewWorktreesToAdopt(t *testing.T) {
	t.Parallel()
	f := repo(t)
	if err := os.Symlink(f.bkit, filepath.Join(f.dir, "bin/bkit")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.dir, master)
	for _, n := range []string{wt + "new", wt + "known"} {
		f.git(t, dir, "worktree", "add", "-q", filepath.Join(f.dir, "root", n), "-b", n)
	}
	f.write(t, "state/config.toml", "schema = 2\n[worktrees."+wt+"known]\nslot = 70\n", 0o600)
	for _, shell := range []string{"zsh", "bash"} {
		for _, word := range []string{"adopt", "register"} {
			if got := f.complete(t, shell, "bkit", word, ""); got != wt+"new" {
				t.Errorf("%s %s: %q", shell, word, got)
			}
		}
	}
}

// Tab in a real bash completes a worktree name, and the command then runs with it.
func TestBashCompletesWorktreeNames(t *testing.T) {
	t.Parallel()
	f := onPath(t)
	shell := f
	shell.bkit = "/bin/bash"
	s := shell.open(t, "--noprofile", "--norc", "-i")
	s.press("PS1='> '; eval \"$(bkit completion bash)\"; echo rea''dy\r")
	s.wait("ready")
	s.press("bkit urls al\t\r")
	s.wait("http://localhost:3970")
	s.press("bkit links log\t\r")
	s.wait("http://localhost:3980")
	s.press("exit\r")
	s.wait("exit=0")
}

// `log --wait` works before the first play, and never empties a log that is there.
func TestLogWaitsForAFirstStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if r := f.run(t, f.bkit, "root", "log", "login-fix", "--plain"); r.code != 1 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	f.write(t, "run/alpha/api.log", "kept\n", 0o644)
	mustContain(t, f.ok(t, f.bkit, "log", "alpha", "--plain", "--wait"), "api kept")

	cmd := exec.Command(f.bkit, "log", "login-fix", "--wait")
	cmd.Dir, cmd.Env = f.dir, f.env
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	log := filepath.Join(f.dir, "run/login-fix/app.log")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(log); err == nil {
			break
		}
	}
	f.write(t, "run/login-fix/app.log", "first line\n", 0o644)
	buf := make([]byte, 200)
	n, err := pipe.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "first line") {
		t.Errorf("read %q, %v", buf[:n], err)
	}
}

// `design --db none` leaves a worktree without a database, which is not the same as using master's.
func TestLineupTreeSaysWhenThereIsNoDatabaseYet(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/psql", "#!/bin/sh\necho \"$@\" >> \"$HOME/psql-args\"\n", 0o755)
	config := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", strings.Replace(config, "[worktrees.alpha]\n", "[worktrees.alpha]\ndatabase_deferred = true\n", 1), 0o600)
	out := f.ok(t, f.bkit, "lineup", "--tree")
	mustContain(t, out, "none yet; `kit db alpha` makes one")
	mustContain(t, out, "shared from master")
	// The user's own psqlrc could change the answer, and a password prompt would hang.
	mustContain(t, f.read(t, "home/psql-args"), "-X -w ")
}
