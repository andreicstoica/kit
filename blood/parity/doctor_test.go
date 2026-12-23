package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// clinic is a machine where every check passes: fake tools, a master clone and a venv.
func clinic(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	tool := func(name, body string) { f.write(t, "bin/"+name, "#!/bin/sh\n"+body+"\n", 0o755) }
	tool("brew", `case $1 in --prefix) echo /opt/fake;; *) printf 'Homebrew 4.9\nmore\n';; esac`)
	tool("git", `exec /usr/bin/git "$@"`)
	tool("gh", `case $1 in auth) exit 0;; *) printf 'gh version 2.0\nmore\n';; esac`)
	tool("node", "echo v24.0.0")
	tool("yarn", "echo 1.22.0")
	tool("python3", "echo Python 3.12.0")
	tool("uv", "echo uv 0.9")
	tool("ruff", "echo ruff 0.1")
	tool("redis-cli", `case $1 in ping) echo PONG;; *) echo redis-cli 8.0.0;; esac`)
	tool("rabbitmqctl", "exit 0")
	tool("pg_isready", "exit 0")
	tool("psql", "echo psql 17")
	tool("herdr", "echo herdr 1.0")
	tool("hunk", "echo hunk 1.0")
	tool("rex", `case $1 in
ls) echo '{"sessions":[{"session_id":"s1","label":"a"}]}';;
do) echo '{"sessions":[{"session_id":"s1","label":"a","windows":[{"active":true},{"active":false}]}]}';;
esac`)
	for _, d := range []string{"venv/bin", "home/.config/kit", "root/liftoff-app-master/.git", "root/liftoff-app-master/frontend/app/node_modules"} {
		if err := os.MkdirAll(filepath.Join(f.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.write(t, "venv/bin/activate", "", 0o644)
	f.write(t, "venv/bin/python", "#!/bin/sh\necho Python 3.14.1\n", 0o755)
	// Go Kit looks for its folder under HOME, whatever KIT_STATE_DIR says.
	f.write(t, "home/.config/kit/config.toml", config, 0o600)
	// Kit compares its own folder with PATH after resolving links.
	own := func(bin string) string {
		real, err := filepath.EvalSymlinks(filepath.Dir(bin))
		if err != nil {
			t.Fatal(err)
		}
		return real
	}
	f.env = append(f.env,
		"KIT_STATE_DIR="+filepath.Join(f.dir, "home/.config/kit"),
		"KIT_PY_VENV="+filepath.Join(f.dir, "venv"),
		// Both binaries count as installed, so neither reports its own folder.
		"PATH="+strings.Join([]string{filepath.Join(f.dir, "bin"), own(f.kit), own(f.bkit), "/usr/bin", "/bin"}, ":"),
	)
	return f
}

// report is doctor's output without its heading and with bkit's punctuation.
func report(out string) string {
	_, rest, _ := strings.Cut(normalize(out), "\n")
	return strings.ReplaceAll(rest, " — ", "; ")
}

// sorted is a report without its order, which is alphabetical here and not in Go Kit.
func sorted(report string) string {
	lines := strings.Split(report, "\n")
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// shared takes out of Go Kit's report what this version leaves out: the viewer of `kit diff`, which
// the fixture always has, and the advice to install Ghostty on a Mac without it.
func shared(report string) string {
	report = without(report, `✓ hunk .*\n`, "ok")
	return without(report, `⚠ ghostty .*\nfix: .*\n`, "warning")
}

// without removes the finding that matches, and takes it off the total of its kind.
func without(report, finding, kind string) string {
	found := regexp.MustCompile(`(?m)^` + finding)
	if !found.MatchString(report) {
		return report
	}
	return regexp.MustCompile(`\d+ `+kind).ReplaceAllStringFunc(found.ReplaceAllString(report, ""), func(s string) string {
		n, _ := strconv.Atoi(strings.TrimSuffix(s, " "+kind))
		return strconv.Itoa(n-1) + " " + kind
	})
}

func TestTheSharedReportLeavesGhosttyAdviceOut(t *testing.T) {
	t.Parallel()
	got := shared("✓ git x\n✓ hunk 1\n⚠ ghostty not installed\nfix: brew install --cask ghostty\n⚠ editors none\nfix: zed\n3 ok · 2 warning · 0 failure")
	if got != "✓ git x\n⚠ editors none\nfix: zed\n2 ok · 1 warning · 0 failure" {
		t.Error(got)
	}
	if kept := "✓ ghostty x\n1 ok · 0 warning · 0 failure"; shared(kept) != kept {
		t.Error(shared(kept))
	}
}

func (f fixture) doctors(t *testing.T) string {
	t.Helper()
	want, got := f.run(t, f.kit, "root", "doctor"), f.run(t, f.bkit, "root", "physio")
	if w, g := shared(report(want.out)), report(got.out); sorted(w) != sorted(g) || want.code != got.code {
		t.Errorf("exit kit=%d bkit=%d\n--- kit\n%s\n--- bkit\n%s", want.code, got.code, w, g)
	}
	if strings.Contains(got.out, "\x1b") {
		t.Error("kit doctor wrote escape codes to a pipe")
	}
	return report(got.out)
}

func TestDoctorMatchesGo(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	out := f.doctors(t)
	mustContain(t, out, "✓ rex 1 sessions")
	mustContain(t, out, "0 failure")

	// Go Kit warns about a missing Herdr even when Rex is in use; see TestDoctorAsksForHerdrOnlyWhenChosen.
	f.env = append(f.env, "KIT_WORKSPACE_BACKEND=herdr")
	// Everything that can be wrong without a program going missing.
	f.write(t, "bin/gh", "#!/bin/sh\n[ \"$1\" = auth ] && exit 1\necho gh version 2.0\n", 0o755)
	f.write(t, "bin/redis-cli", "#!/bin/sh\nexit 1\n", 0o755)
	f.write(t, "bin/pg_isready", "#!/bin/sh\nexit 2\n", 0o755)
	f.write(t, "bin/rabbitmqctl", "#!/bin/sh\nexit 69\n", 0o755)
	f.write(t, "bin/rex", "#!/bin/sh\ncase $1 in\nls) echo '{\"sessions\":[{\"session_id\":\"s1\"}]}';;\n*) echo '{\"sessions\":[{\"label\":\"a\",\"windows\":[{\"active\":false}]}]}';;\nesac\n", 0o755)
	for _, gone := range []string{"bin/uv", "bin/ruff", "bin/herdr", "venv/bin/activate", "root/liftoff-app-master/frontend/app/node_modules"} {
		if err := os.Remove(filepath.Join(f.dir, gone)); err != nil {
			t.Fatal(err)
		}
	}
	out = f.doctors(t)
	for _, want := range []string{"fix: gh auth login", "✗ uv", "venv missing", `session "a" reports 0 active tabs`, "node_modules missing", "1 failure"} {
		mustContain(t, out, want)
	}
}

// A broken config stops every other command, so doctor has to say what is wrong with it.
func TestDoctorReportsABrokenConfig(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	f.write(t, "home/.config/kit/config.toml", "nope = [\n", 0o600)
	r := f.run(t, f.bkit, "root", "doctor")
	out := normalize(r.out)
	if r.code != 1 {
		t.Errorf("exit %d, want 1\n%s%s", r.code, out, r.err)
	}
	mustContain(t, out, "✗ kit-config parse ")
	mustContain(t, out, "✓ git git version")
}

func TestDoctorSelfTest(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, master, "init", "-q", "-b", "master")
	f.git(t, master, "commit", "-q", "--allow-empty", "-m", "one")
	before := f.read(t, "home/.config/kit/config.toml")
	tests := func(out string) string {
		_, after, _ := strings.Cut(out, "self-test\n")
		return after
	}
	got := f.run(t, f.bkit, "root", "doctor", "--self-test")
	if f.read(t, "home/.config/kit/config.toml") != before {
		t.Error("kit doctor rewrote the config")
	}
	want := f.run(t, f.kit, "root", "doctor", "--self-test")
	if w, g := tests(normalize(want.out)), tests(normalize(got.out)); w != g || want.code != got.code || g == "" {
		t.Errorf("exit kit=%d bkit=%d\n--- kit\n%s\n--- bkit\n%s", want.code, got.code, w, g)
	}
	// Neither leaves its probe folder behind.
	if f.exists("run/.selftest") {
		t.Error("the run folder probe was left behind")
	}
}

// The list is alphabetical everywhere, and a terminal shows what is ahead of a slow check.
func TestDoctorShowsChecksAsTheyFinish(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	f.write(t, "bin/git", "#!/bin/sh\nsleep 2\necho git version 9\n", 0o755)
	s := f.open(t, "doctor")
	s.wait("✓ gh ")
	if strings.Contains(s.text(), "ruff 0.1") {
		t.Errorf("a check is ahead of its place:\n%s", s.text())
	}
	s.wait("git version 9")
	s.wait("0 failure")
	s.wait("exit=0")
	out := normalize(f.run(t, f.bkit, "root", "doctor").out)
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if mark, rest, _ := strings.Cut(line, " "); mark == "✓" || mark == "⚠" || mark == "✗" {
			names = append(names, rest)
		}
	}
	if len(names) < 10 || !slices.IsSorted(names) {
		t.Errorf("the checks are out of order:\n%s", out)
	}
}

// Go Kit's completion file stays behind when kit is updated, and only a new one works with this kit.
func TestDoctorFindsGoKitsCompletion(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	f.mkdir(t, "home/.zfunc")
	write := func(bin string) {
		f.write(t, "home/.zfunc/_kit", f.ok(t, bin, "completion", "zsh"), 0o644)
	}
	write(f.kit)
	file := f.dir + "/home/.zfunc/_kit"
	mustContain(t, normalize(f.run(t, f.bkit, "root", "doctor").out), "fix: kit completion zsh > "+file)
	write(f.bkit)
	if out := f.run(t, f.bkit, "root", "doctor").out; strings.Contains(out, "completion") {
		t.Errorf("its own file is reported too:\n%s", out)
	}
}

func TestDoctorFromTheMenu(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	s := f.open(t)
	s.wait("what do you want to do?")
	s.press("9")
	s.wait("checking your setup")
	s.wait("0 failure")
	s.end(0)
}

// bkit's own checks count what Go Kit leaves behind and change none of it.
func TestDoctorReportsLeftovers(t *testing.T) {
	t.Parallel()
	f := clinic(t)
	master := "root/liftoff-app-master"
	f.git(t, filepath.Join(f.dir, master), "init", "-q", "-b", "master")
	f.git(t, filepath.Join(f.dir, master), "commit", "-q", "--allow-empty", "-m", "one")
	f.write(t, "bin/gt", "", 0o755)
	f.graphite(t)
	for _, b := range []string{"one", "two"} {
		f.git(t, filepath.Join(f.dir, master), "branch", b)
		f.gt(t, master, "track", b, "--parent", "master")
		f.git(t, filepath.Join(f.dir, master), "branch", "-q", "-D", b)
	}
	cfg := config + "  [worktrees.half]\n    cleanup_pending = true\n    [worktrees.half.cleanup]\n      drop_db = false\n  [worktrees.dropping]\n    cleanup_pending = true\n    [worktrees.dropping.cleanup]\n      drop_db = true\n"
	f.write(t, "home/.config/kit/config.toml", cfg, 0o600)
	records := func() string {
		out, err := f.output(master, "sqlite3", "-readonly", ".git/.graphite_metadata.db", "select * from branch_metadata")
		if err != nil {
			t.Fatal(err, out)
		}
		return out
	}
	before := records()
	out := normalize(f.run(t, f.bkit, "root", "doctor").out)
	// normalize reads "bkit wash" as "kit wash".
	for _, want := range []string{"✓ graphite 2 branch records with no Git branch", "⚠ cleanups unfinished: dropping, half", "fix: kit wash dropping", "fix: kit wash half"} {
		mustContain(t, out, want)
	}
	if records() != before || f.read(t, "home/.config/kit/config.toml") != cfg {
		t.Error("kit doctor changed what it reported")
	}
}

func (f fixture) output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = filepath.Join(f.dir, dir), f.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}
