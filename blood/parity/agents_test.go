package parity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

const brief = "Fix the login redirect; marker-7f3a"

// feed is run with something on standard input.
func (f fixture) feed(t *testing.T, bin, stdin string, args ...string) result {
	t.Helper()
	cmd := f.command(t, bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	_ = cmd.Run()
	return result{out: out.String(), err: errs.String(), code: cmd.ProcessState.ExitCode()}
}

// agents is places with every harness and fx on PATH.
func agents(t *testing.T) (fixture, string) {
	t.Helper()
	f, name := places(t)
	for _, p := range []string{"claude", "codex", "opencode", "fx"} {
		f.write(t, "bin/"+p, "#!/bin/sh\necho \""+p+" $* in $PWD\" >> \"$HOME/calls\"\n", 0o755)
	}
	return f, name
}

// tree lists every file below dir with its content, to show that a command wrote nothing.
func (f fixture) tree(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	_ = filepath.Walk(filepath.Join(f.dir, dir), func(p string, info os.FileInfo, err error) error {
		if err == nil {
			data, _ := os.ReadFile(p)
			out.WriteString(p + " " + info.Mode().String() + " " + info.ModTime().String() + "\n" + string(data))
		}
		return nil
	})
	return out.String()
}

// ---- enter

func TestEnterSessionIDValidation(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	for _, id := range []string{"123e4567-e89b-12d3-a456-426614174000", "abc_123-DEF"} {
		f.same(t, "root", "enter", name, "--session", id, "--print")
	}
	for _, id := range []string{"last", "_id", "a b", "a\nb", "a;b", "a'", "a/child", "$(id)", ""} {
		if r := f.run(t, f.bkit, "root", "enter", name, "--session="+id, "--print"); r.code == 0 || r.out != "" {
			t.Errorf("%q was accepted: %+v", id, r)
		}
	}
}

func TestEnterRequiresExplicitSession(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.refused(t, "session", "enter", name, "--print")
}

func TestEnterPrintResolvesWorktree(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	for _, n := range []string{name, "Liftoff-" + name, "master"} {
		mustContain(t, f.same(t, "root", "enter", n, "--session", "s1", "--print"), "&& fx --resume 's1'")
	}
}

func TestEnterPrintFromCwdAndGitTrackedPath(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	if err := os.MkdirAll(filepath.Join(f.dir, "root", name, "backend/deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.same(t, "root/"+name+"/backend/deep", "enter", "--session", "s1", "--print"), "/root/"+name+"' && fx")
	moved := filepath.Join(f.dir, "elsewhere")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "add", "-q", "-b", wt+"moved", moved)
	mustContain(t, f.same(t, "elsewhere", "enter", "--session", "s1", "--print"), "/elsewhere' && fx")
}

// The usual folder of a worktree that was moved can hold something else by now.
func TestEnterUsesRecordedCheckoutOverCanonicalReplacement(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	usual, moved := filepath.Join(f.dir, "root", name), filepath.Join(f.dir, "it's moved")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "worktree", "move", usual, moved)
	c := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", regexp.MustCompile(`path = "[^"]*/`+name+`"`).ReplaceAllString(c, `path = "`+moved+`"`), 0o600)
	if !strings.Contains(f.record(t, name), moved) {
		t.Fatalf("the fixture has no recorded path:\n%s", f.record(t, name))
	}
	f.git(t, f.dir, "init", "-q", usual)
	mustContain(t, f.same(t, "root", "enter", name, "--session", "s1", "--print"), `it'"'"'s moved' && fx`)
}

func TestEnterPrintIsReadOnlyAndShellQuoted(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	before := f.tree(t, "state") + f.tree(t, "home") + f.tree(t, "run")
	r := f.run(t, f.bkit, "root", "enter", name, "--session", "s1", "--print")
	if want := "cd -- '" + filepath.Join(f.dir, "root", name) + "' && fx --resume 's1'\n"; r.out != want || r.code != 0 {
		t.Errorf("got %+v, want %q", r, want)
	}
	if f.tree(t, "state")+f.tree(t, "home")+f.tree(t, "run") != before {
		t.Error("it wrote something")
	}
}

func TestEnterRejectsNoninteractiveResume(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.refused(t, "--print", "enter", name, "--session", "s1")
	f.didNot(t, "fx")
	// In the background of a terminal, fx would stop at once.
	script := `"$0" "$@" & wait $!; echo "exit=$?"`
	cmd := f.command(t, "/usr/bin/script", append([]string{"-q", "/dev/null", "/bin/bash", "-mc", script, f.bkit}, "enter", name, "--session", "s1")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, _ := cmd.CombinedOutput()
	mustContain(t, string(out), "--print")
	f.didNot(t, "fx")
}

func TestEnterRejectsInvalidDestination(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	dir := filepath.Join(f.dir, "root", name)
	check := func(why string, args ...string) {
		t.Helper()
		f.refused(t, why, append([]string{"enter", "--session", "s1", "--print"}, args...)...)
	}
	check("", "no-such-tree")
	f.git(t, dir, "checkout", "-q", "-b", wt+"other")
	check("not the registered Git checkout", name)
	f.git(t, dir, "checkout", "-q", name)
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	check("", name)
	f.git(t, dir, "init", "-q", "-b", name)
	check("not a checkout of the managing repository", name)
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	check("", name)
}

func TestEnterExecUsesDestinationAndExactSession(t *testing.T) {
	f, name := agents(t)
	s := f.open(t, "enter", name, "--session", "abc_1-X")
	s.wait("exit=0")
	if got, want := f.calls(t), "fx --resume abc_1-X in DIR/root/"+name; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEnterMissingFX(t *testing.T) {
	f, name := agents(t)
	_ = os.Remove(filepath.Join(f.dir, "bin/fx"))
	s := f.open(t, "enter", name, "--session", "s1")
	s.wait("fx is not on PATH")
	s.wait("exit=1")
}

// ---- agent: the skill

func (f fixture) skill() string { return filepath.Join(f.dir, "home/.fx/skills/kit-kickoff/SKILL.md") }

func TestAgentPrintsEmbeddedSkillWithoutSetupOrSideEffects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "state/config.toml", "this is = = not a config", 0o600)
	before := f.tree(t, "state") + f.tree(t, "home")
	out := f.run(t, f.bkit, "root", "agent").out
	mustContain(t, out, "name: kit-kickoff")
	if f.tree(t, "state")+f.tree(t, "home") != before {
		t.Error("it wrote something")
	}
	// The same skill as Go Kit's, except for how flags are spelled.
	want := normalize(f.run(t, f.kit, "root", "agent").out)
	got := normalize(strings.ReplaceAll(out, f.bkit, "kit"))
	for _, flag := range [][2]string{{"--no-symlink-frontend", "--symlink-frontend=false"}, {"--no-graphite", "--graphite=false"}, {"`--backend-deps`", "`--backend-deps=true`"}, {"--json --db none", "--json --db none --backend-deps=false"}} {
		got = strings.Replace(got, flag[0], flag[1], 1)
	}
	if got != want {
		t.Errorf("--- kit\n%s\n--- bkit\n%s", want, got)
	}
}

// An agent follows the skill to the letter, so every command and flag in it must exist.
func TestAgentSkillNamesRealFlags(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	skill := f.run(t, f.bkit, "root", "agent").out
	design := f.ok(t, f.bkit, "design", "--help")
	for _, flag := range []string{"--non-interactive", "--json", "--db", "--no-symlink-frontend", "--no-graphite", "--backend-deps", "--allow-pg-dump"} {
		mustContain(t, skill, flag)
		mustContain(t, design, flag)
	}
	uses := regexp.MustCompile(regexp.QuoteMeta(f.bkit)+` ([a-z]+)`).FindAllStringSubmatch(skill, -1)
	if len(uses) < 10 {
		t.Errorf("found only %d commands", len(uses))
	}
	for _, m := range uses {
		// "bkit or a flag is missing"
		if m[1] == "or" {
			continue
		}
		if r := f.run(t, f.bkit, "root", m[1], "--help"); r.code != 0 {
			t.Errorf("the skill uses %q, which does not exist", m[1])
		}
	}
}

// Renamed to kit and on PATH, the program is called kit; elsewhere it is called by its path.
func TestAgentSkillCallsTheProgramByItsName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.Symlink(f.bkit, filepath.Join(f.dir, "bin/kit")); err != nil {
		t.Fatal(err)
	}
	out := f.run(t, filepath.Join(f.dir, "bin/kit"), "root", "agent").out
	mustContain(t, out, "`kit lineup`")
	if strings.Contains(out, "bkit") {
		t.Error("it still says bkit")
	}
	f.remove(t, "bin/kit")
	mustContain(t, f.run(t, f.bkit, "root", "agent").out, "`"+f.bkit+" lineup`")
}

func TestAgentInstallDefaultUsesTemporaryHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mustContain(t, f.ok(t, f.bkit, "agent", "install"), "Installed kit-kickoff skill: "+f.skill())
	data, err := os.ReadFile(f.skill())
	if err != nil || string(data) != f.run(t, f.bkit, "root", "agent").out {
		t.Fatalf("installed %q, %v", data, err)
	}
	if info, _ := os.Stat(f.skill()); info.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", info.Mode())
	}
}

func TestAgentInstallExplicitPathIsCompleteSkillDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ok(t, f.bkit, "agent", "install", "--path", filepath.Join(f.dir, "one/two"))
	f.ok(t, f.bkit, "agent", "install", "--path", "relative")
	if !f.exists("one/two/SKILL.md") || !f.exists("root/relative/SKILL.md") || f.exists("home/.fx") {
		t.Error("wrong place")
	}
}

func TestAgentInstallRefusesDifferentContentWithoutForce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ok(t, f.bkit, "agent", "install")
	if err := os.WriteFile(f.skill(), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.refused(t, "use --force", "agent", "install")
	if data, _ := os.ReadFile(f.skill()); string(data) != "mine" {
		t.Errorf("it is now %q", data)
	}
}

func TestAgentInstallIdenticalContentDoesNotRewrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ok(t, f.bkit, "agent", "install")
	before := f.tree(t, "home/.fx")
	f.ok(t, f.bkit, "agent", "install")
	f.ok(t, f.bkit, "agent", "install", "--force")
	if f.tree(t, "home/.fx") != before {
		t.Error("it was written again")
	}
}

func TestAgentInstallForceReplacesOnlySkill(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := filepath.Dir(f.skill())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "home/.fx/skills/kit-kickoff/SKILL.md", "old", 0o600)
	f.write(t, "home/.fx/skills/kit-kickoff/notes.md", "keep", 0o600)
	f.ok(t, f.bkit, "agent", "install", "--force")
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 || f.has("home/.fx/skills/kit-kickoff/notes.md") != "keep" || !strings.Contains(f.has("home/.fx/skills/kit-kickoff/SKILL.md"), "kit-kickoff") {
		t.Errorf("left %v", entries)
	}
}

func TestAgentInstallForceDoesNotFollowFileSymlink(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.skill()), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "home/precious", "precious", 0o600)
	if err := os.Symlink(filepath.Join(f.dir, "home/precious"), f.skill()); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "agent", "install", "--force")
	if info, _ := os.Lstat(f.skill()); f.has("home/precious") != "precious" || !info.Mode().IsRegular() {
		t.Error("it wrote through the link")
	}
}

func TestAgentRejectsInvalidArgumentsWithoutInstalling(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, args := range [][]string{{"extra"}, {"install", "extra"}, {"install", "--path="}, {"install", "--nope"}} {
		f.refused(t, "", append([]string{"agent"}, args...)...)
	}
	if f.exists("home/.fx") {
		t.Error("it installed something")
	}
}

func TestAgentInstallReportsInvalidDestination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "file", "x", 0o600)
	f.refused(t, "create", "agent", "install", "--path", filepath.Join(f.dir, "file"))
	if err := os.MkdirAll(filepath.Join(f.dir, "dir/SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.refused(t, "SKILL.md", "agent", "install", "--force", "--path", filepath.Join(f.dir, "dir"))
	f.refused(t, "SKILL.md", "agent", "install", "--path", filepath.Join(f.dir, "dir"))
}

// ---- agent launch

func TestAgentLaunchPassesExactArgvWithoutPrintingBrief(t *testing.T) {
	t.Parallel()
	f, name := both(t, func(name string) [][]string { return [][]string{{"open", name, "--rex"}} })
	for i, bin := range []string{f.kit, f.bkit} {
		f.write(t, "bin/claude", "#!/bin/sh\n", 0o755)
		f.write(t, "brief.md", "\n"+brief+"\n\n", 0o600)
		r := f.run(t, bin, "root", "agent", "launch", name, "--brief", filepath.Join(f.dir, "brief.md"))
		if r.code != 0 || r.err != "" || strings.Contains(r.out, "marker-7f3a") {
			t.Fatalf("%d: %+v", i, r)
		}
		mustContain(t, f.plain(r.out), "Launched claude (opus) in "+name+"\n  path:    DIR/root/"+name+"\n  session: session:"+name+"\n  window:  window:session:"+name+":agent")
	}
	calls := strings.Split(f.calls(t), "\n")
	want := `rex agent session:` + name + ` "agent" in DIR/root/` + name + `: ["DIR/bin/claude","--model","opus","` + brief + `"]`
	n := len(calls)
	if calls[n-4] != want || calls[n-2] != want {
		t.Errorf("want twice %s\ngot\n%s", want, strings.Join(calls, "\n"))
	}
}

func TestLaunchRexAgentReusesLiveSessionWithoutAddingLayoutTabs(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.set(t, name, "")
	c := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", regexp.MustCompile(`rex_layout = "[^"]*"`).ReplaceAllString(c, `rex_layout = "ai"`), 0o600)
	before := f.calls(t)
	f.ok(t, f.bkit, "agent", "launch", name)
	did := strings.TrimPrefix(f.calls(t), before)
	if strings.Contains(did, "rex tab") || strings.Contains(did, "rex create") {
		t.Errorf("it added tabs:\n%s", did)
	}
	mustContain(t, did, "session.select session_id=session:"+name+" window_id=window:session:"+name+":agent")
}

func TestLaunchRexAgentCreatesShellOnlyDefaultSession(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.ok(t, f.bkit, "agent", "launch", name, "--harness", "codex", "--prompt", brief)
	mustContain(t, f.calls(t), `rex create `+name+` ""`)
	mustContain(t, f.calls(t), `["DIR/bin/codex","`+brief+`"]`)
	mustContain(t, f.record(t, name), `rex_session_id = "session:`+name+`"`)
	if strings.Contains(f.calls(t), `"claude"`) {
		t.Errorf("a second agent was started:\n%s", f.calls(t))
	}
}

func TestAgentLaunchReadsBriefFromStdin(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	if r := f.feed(t, f.bkit, "\n"+brief+"\n", "agent", "launch", name, "--harness", "opencode", "--brief", "-"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	mustContain(t, f.calls(t), `["DIR/bin/opencode","--prompt","`+brief+`"]`)
	if r := f.feed(t, f.bkit, strings.Repeat("a", 200000), "agent", "launch", name, "--brief", "-"); !strings.Contains(r.err, "larger than") {
		t.Errorf("%+v", r)
	}
}

func TestAgentLaunchRejectsUnsafeBriefsBeforeLaunch(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	for what, text := range map[string]string{
		"empty":         " \n\t",
		"leading dash":  "--dangerously-skip-permissions do it",
		"nul":           "fix\x00it",
		"escape":        "fix \x1b]0;title\x07 it",
		"c1 control":    "fix \u009b it",
		"invalid utf-8": "fix \xff it",
		"too large":     strings.Repeat("a", 32769),
	} {
		f.write(t, "brief.md", text, 0o600)
		r := f.run(t, f.bkit, "root", "agent", "launch", name, "--brief", filepath.Join(f.dir, "brief.md"))
		if r.code != 1 || !strings.Contains(r.err, "brief") || (what != "empty" && strings.Contains(r.out+r.err, text)) {
			t.Errorf("%s: %+v", what, r)
		}
	}
	f.refused(t, "regular file", "agent", "launch", name, "--brief", f.dir)
	f.didNot(t, "rex")
}

func TestAgentLaunchRejectsInvalidOptions(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.write(t, "brief.md", brief, 0o600)
	file := filepath.Join(f.dir, "brief.md")
	for _, args := range [][]string{
		{"--brief", file},
		{name, "b", "--brief", file},
		{name, "--harness", "sh"},
		{name, "--harness", "fx-missing"},
		{name, "--harness", "opencode", "--model", "example"},
		{name, "--model=--help"},
		{name, "--model="},
		{name, "--prompt="},
		{name, "--prompt", strings.Repeat("a", 32769)},
		{name, "--brief", file, "--prompt", brief},
		{name, "--brief", ""},
		{name, "--brief", filepath.Join(f.dir, "missing")},
	} {
		f.refused(t, "", append([]string{"agent", "launch"}, args...)...)
	}
	f.didNot(t, "rex")
}

func TestAgentLaunchFocusFailureExitsZeroWithWarning(t *testing.T) {
	t.Parallel()
	for _, knob := range []string{"rex-no-app", "rex-fail-select"} {
		f, name := agents(t)
		f.write(t, "home/"+knob, "", 0o600)
		for _, bin := range []string{f.kit, f.bkit} {
			r := f.run(t, bin, "root", "agent", "launch", name, "--json")
			var got map[string]any
			if err := json.Unmarshal([]byte(r.out), &got); err != nil || r.code != 0 {
				t.Fatalf("%s: %v %+v", knob, err, r)
			}
			if len(got) != 9 || got["launched"] != true || got["focused"] != false || got["focus_error"] == "" || got["model"] != "opus" || got["session_id"] != "session:"+name {
				t.Errorf("%s: %v", knob, got)
			}
			r = f.run(t, bin, "root", "agent", "launch", name)
			if r.code != 0 || !strings.Contains(r.err, "the agent window is open, but Rex did not select it") || !strings.Contains(r.out, "window:") {
				t.Errorf("%s: %+v", knob, r)
			}
		}
	}
}

func TestLaunchRexAgentReportsUnconfirmedLaunchDistinctly(t *testing.T) {
	t.Parallel()
	for _, knob := range []string{"rex-fail-agent", "rex-agent-no-id"} {
		f, name := agents(t)
		f.write(t, "home/"+knob, "", 0o600)
		r := f.run(t, f.bkit, "root", "agent", "launch", name, "--prompt", brief)
		if r.code != 1 || !strings.Contains(r.err, "could not confirm whether Rex opened the agent window in session session:"+name) {
			t.Errorf("%s: %+v", knob, r)
		}
		// Rex's answer repeats the request.
		if strings.Contains(r.out+r.err, "marker-7f3a") {
			t.Errorf("%s: it leaks the brief: %+v", knob, r)
		}
	}
}

func TestLaunchRexAgentAcceptsAdoptedNonKebabName(t *testing.T) {
	t.Parallel()
	f, _ := agents(t)
	name := wt + "Login_Fix"
	dir := f.loose(t, name)
	f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+name+"]\nadopted = true\npath = \""+dir+"\"\n", 0o600)
	f.ok(t, f.bkit, "agent", "launch", name)
	mustContain(t, f.calls(t), "rex agent session:"+name)
}

func TestLaunchRexAgentRejectsUnsafeDestinationsBeforeRex(t *testing.T) {
	t.Parallel()
	for what, setup := range map[string]func(f fixture, name, dir string) string{
		"unknown":         func(fixture, string, string) string { return wt + "unknown" },
		"master":          func(fixture, string, string) string { return "master" },
		"traversal":       func(_ fixture, name, _ string) string { return "../" + name },
		"parked":          func(f fixture, name, _ string) string { f.set(t, name, "parked = true"); return name },
		"cleanup pending": func(f fixture, name, _ string) string { f.set(t, name, "cleanup_pending = true"); return name },
		"cleanup intent": func(f fixture, name, _ string) string {
			f.write(t, "state/config.toml", f.read(t, "state/config.toml")+"\n[worktrees."+name+".cleanup]\ndrop_database = false\n", 0o600)
			return name
		},
		"not a git worktree": func(_ fixture, name, dir string) string { _ = os.Remove(dir + "/.git"); return name },
		"replacement repository": func(f fixture, name, dir string) string {
			_ = os.Remove(dir + "/.git")
			f.git(t, dir, "init", "-q", "-b", name)
			return name
		},
		"symlinked path": func(f fixture, name, dir string) string {
			_ = os.Rename(dir, dir+"-real")
			_ = os.Symlink(dir+"-real", dir)
			return name
		},
	} {
		f, name := agents(t)
		target := setup(f, name, filepath.Join(f.dir, "root", name))
		if r := f.run(t, f.bkit, "root", "agent", "launch", target); r.code != 1 {
			t.Errorf("%s: %+v", what, r)
		}
		if f.has("home/calls") != "" {
			t.Errorf("%s: Rex was called:\n%s", what, f.has("home/calls"))
		}
	}
}

// A relative PATH entry means another program in the folder where Rex starts it.
func TestLaunchRexAgentRequiresAbsoluteExecutable(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	for i, v := range f.env {
		if strings.HasPrefix(v, "PATH=") {
			f.env[i] = "PATH=../rel:" + strings.TrimPrefix(v, "PATH=")
		}
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "rel"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, "rel/claude", "#!/bin/sh\n", 0o755)
	f.ok(t, f.bkit, "agent", "launch", name)
	mustContain(t, f.calls(t), `: ["DIR/bin/claude"`)
	_ = os.Remove(filepath.Join(f.dir, "bin/claude"))
	f.refused(t, "claude is not on PATH", "agent", "launch", name)
}

// ---- rex

func TestRexWorkspaceUsesSavedIdentityNotLabelsOrCwd(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	other := wt + "second"
	f.shared(t, other)
	f.set(t, name, `rex_session_id = "s:own"`)
	c := f.read(t, "state/config.toml")
	f.write(t, "state/config.toml", strings.Replace(c, "[settings]\n", "[settings]\nrex_master_session_id = \"s:master\"\n", 1), 0o600)
	dir := filepath.Join(f.dir, "root", other)
	f.write(t, "state/rex-import.json", `{"workspaces":{"w1":"s:import","w2":"s:two","w3":"s:two"},"tabs":{},"panes":{},"checkouts":{"w1":"`+dir+`","w2":"`+dir+`","w3":"`+filepath.Join(f.dir, "root", name)+`"}}`, 0o600)
	for session, want := range map[string]string{"s:own": name, "s:master": "master", "s:import": other} {
		if got := f.same(t, "root", "rex", "current", "--session", session); got != want {
			t.Errorf("%s: got %q, want %q", session, got, want)
		}
	}
	for _, session := range []string{"", "s:two", name, "session:" + name} {
		if r := f.run(t, f.bkit, "root/"+name, "rex", "current", "--session="+session); r.code != 1 || r.out != "" {
			t.Errorf("%q: %+v", session, r)
		}
	}
	f.set(t, other, `rex_session_id = "s:own"`)
	f.refused(t, "recorded for", "rex", "current", "--session", "s:own")
}

func TestRexDirectActionResumesExactSessionAndLogsResult(t *testing.T) {
	t.Parallel()
	var said, logs [2]string
	for i := range 2 {
		f, name := agents(t)
		f.set(t, name, "parked = true\nrex_session_id = \"owned-session\"")
		before := f.record(t, name)
		bin := []string{f.kit, f.bkit}[i]
		r := f.run(t, bin, "root", "rex", "action", "resume", "--session", "owned-session")
		if r.code != 0 {
			t.Fatalf("%+v", r)
		}
		said[i], logs[i] = r.out, f.run(t, bin, "root", "rex", "log", "--session", "owned-session").out
		if got := f.record(t, name); strings.Contains(got, "parked") || len(strings.Split(before, "\n")) > len(strings.Split(got, "\n"))+1 {
			t.Errorf("resume changed more than the parked mark:\n%s\n%s", before, got)
		}
		if info, err := os.Stat(filepath.Join(f.dir, "run", name, "rex-operation.log")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%v %v", info, err)
		}
	}
	mustContain(t, said[1], "state=done")
	mustContain(t, logs[1], "resume finished")
	if said[0] != said[1] || logs[0] != logs[1] {
		t.Errorf("differs\n%q\n%q\n%q\n%q", said[0], said[1], logs[0], logs[1])
	}
}

func TestRexDirectPlayOfParkedWorkspaceReportsErrorWithoutStarting(t *testing.T) {
	t.Parallel()
	f, name := agents(t)
	f.set(t, name, "parked = true\nrex_session_id = \"s:1\"")
	want, got := f.run(t, f.kit, "root", "rex", "action", "play", "--session", "s:1"), f.run(t, f.bkit, "root", "rex", "action", "play", "--session", "s:1")
	mustContain(t, got.out, "state=error")
	if want.out != got.out || got.code != 1 {
		t.Errorf("kit %q\nbkit %q", want.out, got.out)
	}
	if n := len(f.pids(name)); n != 0 {
		t.Errorf("%d processes were started", n)
	}
	f.refused(t, "unsupported direct Rex action", "rex", "action", "wash", "--session", "s:1")
}

func TestRexActionPlaysAndPauses(t *testing.T) {
	t.Parallel()
	name := wt + "palette"
	f := services(t, map[string]int{name: spare(74)})
	f.set(t, name, `rex_session_id = "s:1"`)
	f.write(t, "bin/osascript", "#!/bin/sh\necho \"$3\" >> \"$HOME/calls\"\n", 0o755)
	mustContain(t, f.ok(t, f.bkit, "rex", "action", "play", "--session", "s:1", "--notify"), "play finished for "+name)
	if len(f.living(name)) == 0 {
		t.Error("nothing runs")
	}
	mustContain(t, f.ok(t, f.bkit, "rex", "log", "--session", "s:1"), "http://localhost:")
	f.ok(t, f.bkit, "rex", "action", "pause", "--session", "s:1")
	if left := f.living(name); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
	mustContain(t, f.ok(t, f.bkit, "rex", "action", "pause", "--session", "s:1"), "no services running for "+name)
	if got := strings.TrimSpace(f.has("home/calls")); got != "play finished for "+name {
		t.Errorf("notified %q", got)
	}
}

// ---- the tab that design ran in

func TestCloseOwnRexTabNeedsRexTerminalEnv(t *testing.T) {
	for _, env := range [][]string{nil, {"REX_BLOCK=b:here"}} {
		f := repo(t)
		f.use(t, "rex")
		f.env = append(f.env, env...)
		// Failing to close a tab must not look like a failed design.
		f.write(t, "home/rex-fail-own-tab", "", 0o600)
		s := f.open(t, "design", wt+"born")
		s.wait("create a worktree")
		s.press("\r")
		s.wait("is ready")
		s.press("o")
		s.end(0)
		mustContain(t, s.text(), "opened "+wt+"born in Rex")
		mustContain(t, f.calls(t), "rex simple "+wt+"born")
		calls := strings.Split(f.calls(t), "\n")
		if last := calls[len(calls)-1]; (last == "rex own tab b:here") != (len(env) == 1) {
			t.Errorf("%v: %s", env, strings.Join(calls, "\n"))
		}
	}
}

func TestOpenKeepsTheTabItRunsIn(t *testing.T) {
	t.Parallel()
	f, name := places(t)
	f.env = append(f.env, "REX_BLOCK=b:here")
	f.ok(t, f.bkit, "open", name, "--rex")
	f.ok(t, f.bkit, "close", name)
	f.didNot(t, "own tab")
}

// ---- remote

func TestRemoteOpensTheNamedWorktree(t *testing.T) {
	t.Parallel()
	both(t, func(name string) [][]string {
		return [][]string{{"remote", name}, {"remote", name, "--backend", "rex"}}
	})
	f, name := places(t)
	// Go Kit always asks for the layout of a first Herdr workspace, which needs a terminal.
	mustContain(t, f.ok(t, f.bkit, "remote", name, "--backend", "herdr"), "opened "+name+" in Herdr")
	f.refused(t, "which worktree", "remote")
	f.refused(t, "unknown workspace backend", "remote", "--backend", "tmux")
}

// Even inside a worktree it asks, and Herdr's rows say what is open.
func TestRemotePicksOnScreen(t *testing.T) {
	f, name := places(t)
	f.ok(t, f.bkit, "open", name, "--herdr")
	herd := fakeHerd{}
	if err := json.Unmarshal([]byte(f.read(t, "home/herdr.json")), &herd); err != nil {
		t.Fatal(err)
	}
	herd.Panes[0].Agent, herd.Panes[0].Status = "claude", "working"
	data, _ := json.Marshal(herd)
	f.write(t, "home/herdr.json", string(data), 0o600)
	s := f.open(t, "remote", "--backend", "herdr")
	s.wait("pick a Herdr workspace")
	s.wait("claude working")
	s.press("/" + name + "\r\r")
	s.end(0)
	mustContain(t, s.text(), "opened "+name+" in Herdr")
	s = f.open(t, "remote")
	s.wait("pick a Rex workspace")
	s.press("q")
	s.end(0)
	if strings.Contains(f.calls(t), "rex create") {
		t.Error("leaving the list opened something")
	}
}

// ---- migrate rex

// herds is a fixture whose Herdr has one workspace in a worktree, with two tabs and three panes.
func herds(t *testing.T) (fixture, string) {
	t.Helper()
	f, name := places(t)
	dir := filepath.Join(f.dir, "root", name)
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.herd(t, fakeHerd{
		Workspaces: []fakeSpace{space("w1", name, dir)},
		Tabs:       []fakeTab{{"t1", "w1", "work"}, {"t2", "w1", "logs"}},
		Panes: []fakePane{
			{ID: "p1", Tab: "t1", Space: "w1", CWD: filepath.Join(dir, "backend"), Agent: "claude"},
			{ID: "p2", Tab: "t1", Space: "w1", CWD: dir},
			{ID: "p3", Tab: "t2", Space: "w1", CWD: dir},
		},
	})
	return f, name
}

func space(id, label, dir string) fakeSpace {
	s := fakeSpace{ID: id, Label: label}
	s.Worktree.Path = dir
	return s
}

func (f fixture) herd(t *testing.T, h fakeHerd) {
	t.Helper()
	data, _ := json.Marshal(h)
	f.write(t, "home/herdr.json", string(data), 0o600)
}

func TestMigrateRexDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	before := f.tree(t, "state")
	for _, args := range [][]string{{}, {"--dry-run"}, {"--workspace", "w1"}} {
		out := f.ok(t, f.bkit, append([]string{"migrate", "rex"}, args...)...)
		mustContain(t, out, "DRY RUN")
		mustContain(t, out, "- "+name+" [w1]")
		mustContain(t, out, "claude is not started")
	}
	if f.tree(t, "state") != before {
		t.Error("a dry run wrote state")
	}
	f.didNot(t, "rex", "herdr")
	f.refused(t, "choose either", "migrate", "rex", "--apply", "--dry-run")
	f.refused(t, "not found", "migrate", "rex", "--workspace", "nope")
}

func TestMigrateRexMakesWhatGoMakes(t *testing.T) {
	t.Parallel()
	var sides [2]string
	for i := range 2 {
		f, name := herds(t)
		bin := []string{f.kit, f.bkit}[i]
		f.ok(t, bin, "migrate", "rex", "--apply")
		f.ok(t, bin, "migrate", "rex", "--apply")
		sides[i] = f.plain(f.calls(t) + "\n" + f.has("home/rex.json") + "\n" + f.read(t, "state/rex-import.json") + f.record(t, name))
		if info, _ := os.Stat(filepath.Join(f.dir, "state/rex-import.json")); info.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", info.Mode())
		}
		mustContain(t, f.record(t, name), `rex_session_id = "session:`+name+`"`)
	}
	if sides[0] != sides[1] {
		t.Errorf("--- kit\n%s\n--- bkit\n%s", sides[0], sides[1])
	}
}

// Go Kit splits whichever pane has the focus.
func TestMigrateRexSplitsTheTabThatWasSplit(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	dir := filepath.Join(f.dir, "root", name)
	f.herd(t, fakeHerd{
		Workspaces: []fakeSpace{space("w1", name, dir)},
		Tabs:       []fakeTab{{"t1", "w1", "work"}, {"t2", "w1", "logs"}},
		Panes:      []fakePane{{ID: "p1", Tab: "t1", Space: "w1", CWD: dir}, {ID: "p2", Tab: "t2", Space: "w1", CWD: dir}, {ID: "p3", Tab: "t2", Space: "w1", CWD: dir}},
	})
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	var rex fakeRexState
	if err := json.Unmarshal([]byte(f.has("home/rex.json")), &rex); err != nil {
		t.Fatal(err)
	}
	if w := rex.Sessions[0].Windows; len(w) != 2 || len(w[0].Blocks) != 1 || len(w[1].Blocks) != 2 {
		t.Errorf("%+v", rex)
	}
}

// Each binary finishes what the other one left halfway.
func TestMigrateRexGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	for _, knob := range []string{"rex-fail-split", "rex-fail-tab"} {
		for i := range 2 {
			f, name := herds(t)
			first, second := []string{f.kit, f.bkit}[i], []string{f.bkit, f.kit}[i]
			f.write(t, "home/"+knob, "", 0o600)
			if r := f.run(t, first, "root", "migrate", "rex", "--apply"); r.code == 0 || !strings.Contains(r.out+r.err, "injected failure") {
				t.Fatalf("%s: %+v", knob, r)
			}
			f.ok(t, second, "migrate", "rex", "--apply")
			var rex fakeRexState
			if err := json.Unmarshal([]byte(f.has("home/rex.json")), &rex); err != nil {
				t.Fatal(err)
			}
			if w := rex.Sessions[0].Windows; len(rex.Sessions) != 1 || len(w) != 2 || len(w[0].Blocks) != 2 || len(w[1].Blocks) != 1 || w[0].Label != "work" || w[1].Label != "logs" {
				t.Errorf("%s: %+v", knob, rex)
			}
			if n := strings.Count(f.calls(t), "rex new "+name); n != 1 {
				t.Errorf("%s: %d sessions were made", knob, n)
			}
		}
	}
}

// A split whose answer was lost exists, but nothing says which pane it stands for.
func TestMigrateRexNeverGuessesALostPane(t *testing.T) {
	t.Parallel()
	f, _ := herds(t)
	f.write(t, "home/rex-lose-split", "", 0o600)
	f.refused(t, "injected failure", "migrate", "rex", "--apply")
	made := f.has("home/rex.json")
	f.refused(t, "did not record", "migrate", "rex", "--apply")
	if f.has("home/rex.json") != made {
		t.Error("it added more panes")
	}
}

func TestMigrateRexApplyRejectsDuplicateLabelsBeforeMutation(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	dir := filepath.Join(f.dir, "root", name)
	refuse := func(why string) {
		t.Helper()
		before := f.tree(t, "state/rex-import.json") + f.has("home/rex.json")
		mustContain(t, f.ok(t, f.bkit, "migrate", "rex"), why)
		f.refused(t, why, "migrate", "rex", "--apply")
		if f.tree(t, "state/rex-import.json")+f.has("home/rex.json") != before {
			t.Errorf("%s: something changed", why)
		}
	}
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w1", "same", dir), space("w2", "same", dir)}})
	refuse("several Herdr workspaces have this label")
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w1", "taken", dir)}})
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"s:1","label":"taken"}]}`, 0o600)
	refuse("unrelated Rex session")
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("s:1", "free", dir)}})
	refuse("already has its ID")
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w1", "free", dir+"-gone")}})
	refuse("checkout folder is gone")
	f.write(t, "state/rex-import.json", `{"workspaces":{"w1":"s:lost"}}`, 0o600)
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w1", "free", dir)}})
	refuse("s:lost is gone")
	f.didNot(t, "rex new", "rex kill")
}

// Go Kit takes over the record here, and nothing closes the first session any more.
func TestMigrateRexKeepsTheSessionOfAWorktree(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	f.ok(t, f.bkit, "open", name, "--rex")
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w1", "another label", filepath.Join(f.dir, "root", name))}})
	f.refused(t, name+" already has Rex session", "migrate", "rex", "--apply")
	f.didNot(t, "rex new")
}

func TestSaveImportedKitMappingPrefersHerdrIdentity(t *testing.T) {
	t.Parallel()
	f, name := herds(t)
	f.set(t, name, `herdr_workspace_id = "w66"`)
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	if strings.Contains(f.record(t, name), "rex_session_id") {
		t.Errorf("another Herdr workspace took the record:\n%s", f.record(t, name))
	}
}

func TestSaveImportedKitMappingMaster(t *testing.T) {
	t.Parallel()
	f, _ := herds(t)
	dir := filepath.Join(f.dir, "root/liftoff-app-master")
	f.herd(t, fakeHerd{Workspaces: []fakeSpace{space("w9", "main one", dir)}, Tabs: []fakeTab{{"t9", "w9", "shell"}}})
	f.ok(t, f.bkit, "migrate", "rex", "--apply")
	mustContain(t, f.read(t, "state/config.toml"), `rex_master_session_id = "session:main one"`)
	mustContain(t, f.read(t, "state/config.toml"), `rex_master_shell_window_id = "window:main one"`)
	// Closing finds the import again and takes only that session.
	f.ok(t, f.bkit, "close", "master", "--backend", "rex")
	if got := f.has("home/rex.json"); got != `{"sessions":[]}` {
		t.Error(got)
	}
}
