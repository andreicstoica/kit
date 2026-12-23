package parity

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const lineupConfig = `schema = 2

[settings]
  rex_master_session_id = "rex-master"

[worktrees]
  [worktrees.alpha]
    slot = %d
    last_used = 2026-03-02T03:04:05Z
    branch = "alpha"
    rex_session_id = "rex-alpha"
    space = "alpha space"
  [worktrees.beta]
    slot = %d
    last_used = 2026-03-03T03:04:05+02:00
    branch = "beta"
  [worktrees.napping]
    slot = 93
    branch = "napping"
    parked = true
  [worktrees.gone]
    slot = 92
    branch = "gone-branch"
    path = "/nowhere/gone"
`

// lineupFixture has master with a remote, two stacked worktrees (alpha is dirty and ahead, beta is
// behind), a legacy one without a record and a parked one.
func lineupFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	f.write(t, "state/config.toml", fmt.Sprintf(lineupConfig, spare(95), spare(94)), 0o600)
	f.write(t, "bin/rex", "#!/bin/sh\necho '{\"sessions\":[]}'\n", 0o755)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, f.dir, "init", "-q", "-b", "master", master)
	f.commit(t, master, "one", "1")
	f.git(t, f.dir, "clone", "-q", "--bare", master, "origin.git")
	f.git(t, master, "remote", "add", "origin", filepath.Join(f.dir, "origin.git"))
	f.git(t, master, "fetch", "-q", "origin")
	add := func(dir, branch, on string) string {
		path := filepath.Join(f.dir, "root", dir)
		f.git(t, master, "worktree", "add", "-q", path, "-b", branch, on)
		return path
	}
	alpha := add("alpha", "alpha", "master")
	f.commit(t, alpha, "a", "a")
	f.write(t, "root/alpha/untracked", "x", 0o644)
	add("beta", "beta", "alpha")
	add("liftoff-loose", "loose", "master")
	add("napping", "napping", "master")
	f.commit(t, master, "two", "2")
	f.git(t, master, "push", "-q", "origin", "master")
	return f
}

// Go Kit writes "1 tabs" and "1 panes".
var oneOf = regexp.MustCompile(`\b(1) (tab|pane)s\b`)

var ruled = regexp.MustCompile(`─+`)

// What only bkit says: panes without a tab, and that Postgres did not answer.
var onlyBkit = regexp.MustCompile(`(?m)^.*\(no tab\).*\n`)

// lineupSame is `same`, except for onlyBkit, and that bkit puts a space after a tree's branch
// lines and Go does not.
func (f fixture) lineupSame(t *testing.T, args ...string) string {
	t.Helper()
	want, got := f.run(t, f.kit, "root", args...), f.run(t, f.bkit, "root", args...)
	if strings.Contains(got.out, "\x1b") {
		t.Errorf("bkit %v wrote escape codes to a pipe", args)
	}
	if want.code != got.code {
		t.Errorf("%v: exit kit=%d bkit=%d\n%s\n%s", args, want.code, got.code, want.err, got.err)
	}
	tree := func(s string) string {
		return oneOf.ReplaceAllString(strings.ReplaceAll(normalize(s), "── ", "──"), "$1 $2")
	}
	// lipgloss styles headings even in a pipe, which normalize removes.
	level := func(s string) string {
		s = strings.ReplaceAll(onlyBkit.ReplaceAllString(s, ""), "? db unknown", "◇ db shared from master")
		return ruled.ReplaceAllString(s, "─")
	}
	if w, g := level(tree(want.out)), level(tree(got.out)); w != g {
		t.Errorf("%v differs\n--- kit\n%s\n--- bkit\n%s", args, w, g)
	}
	return tree(got.out)
}

func TestLineupFiltersParkedWorkspacesInTableAndTree(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	for _, args := range [][]string{{"lineup"}, {"ls", "--tree"}} {
		out := f.lineupSame(t, args...)
		mustContain(t, out, "alpha")
		if strings.Contains(out, "napping") {
			t.Errorf("%v shows a parked worktree:\n%s", args, out)
		}
	}
	for _, args := range [][]string{{"list", "--parked"}, {"lineup", "--tree", "--parked"}} {
		out := f.lineupSame(t, args...)
		mustContain(t, out, "napping")
		if strings.Contains(out, "alpha") {
			t.Errorf("%v shows an active worktree:\n%s", args, out)
		}
	}
}

func TestLineupShowsGitStateAndRunningServices(t *testing.T) {
	f := lineupFixture(t)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", 3000+10*spare(95)))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	out := f.lineupSame(t, "lineup")
	mustContain(t, out, "1/5")
	mustContain(t, out, "dirty ↑1↓1")
	mustContain(t, out, "(legacy)")
	tree := f.lineupSame(t, "lineup", "--tree")
	mustContain(t, tree, "▶ app frontend")

	// A missing checkout says so.
	if err := os.RemoveAll(filepath.Join(f.dir, "root/beta")); err != nil {
		t.Fatal(err)
	}
	mustContain(t, f.lineupSame(t, "lineup"), "missing")
	f.lineupSame(t, "lineup", "--tree")
}

// Git status refreshes the index unless told not to, which takes a lock in a worktree in use.
func TestLineupLeavesTheIndexAlone(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.dir, "root/alpha/a"), later, later); err != nil {
		t.Fatal(err)
	}
	const index = "root/liftoff-app-master/.git/worktrees/alpha/index"
	before := f.read(t, index)
	f.ok(t, f.bkit, "lineup")
	if f.read(t, index) != before {
		t.Error("lineup rewrote alpha's index")
	}
}

func TestLineupUsesSelectedRexBackendNotHerdr(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	called := filepath.Join(f.dir, "herdr-called")
	f.write(t, "bin/herdr", "#!/bin/sh\necho called > "+called+"\nexit 1\n", 0o755)
	f.write(t, "bin/rex", `#!/bin/sh
printf '%s\n' '{"sessions":[{"session_id":"rex-master","label":"master","windows":[{"window_id":"w1","blocks":[{"block_id":"p1"},{"block_id":"p2"}]}],"detached_blocks":{}},{"session_id":"rex-alpha","label":"alpha","windows":[{"window_id":"w2","label":"agent","blocks":[{"block_id":"p3","program_status":{"records":[{"state":"working","app":"claude","msg":"on it"},{"state":"blocked","kind":"permission","effective_app":"codex"}]}}]}],"detached_blocks":[{"program_status":{"records":[{"state":"done"}]}}]}]}'
`, 0o755)
	out := f.lineupSame(t, "lineup")
	mustContain(t, out, "1 tab · 2 panes · unknown")
	mustContain(t, out, "1 blocked · 1 done · 1 working")
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Error("lineup asked Herdr while Rex is selected")
	}
	mustContain(t, f.lineupSame(t, "lineup", "--agents"), "blocked (permission)")
}

// rexAgent makes Rex say that alpha's agent is in this state.
func (f fixture) rexAgent(t *testing.T, state string) {
	t.Helper()
	f.write(t, "home/rex.json", `{"sessions":[{"session_id":"rex-alpha","label":"alpha","windows":[{"window_id":"w","blocks":[{"block_id":"p","program_status":{"records":[{"state":"`+state+`"}]}}]}]}]}`, 0o600)
	f.write(t, "bin/rex", "#!/bin/sh\n[ -e \"$HOME/broken\" ] && exit 1\nexec cat \"$HOME/rex.json\"\n", 0o755)
}

// The open screen follows an agent without a key press.
func TestLineupScreenFollowsAgents(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.rexAgent(t, "working")
	s := f.open(t, "lineup")
	s.wait("1 working")
	f.rexAgent(t, "blocked")
	s.wait("1 blocked")
	s.press("\x1b")
	s.end(0)
}

// A failed read must not look like a worktree that has no session.
func TestLineupSaysWhenRexDidNotAnswer(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.rexAgent(t, "working")
	f.write(t, "home/broken", "", 0o600)
	out := f.ok(t, f.bkit, "lineup")
	mustContain(t, out, "alpha")
	mustContain(t, out, "beta")
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "alpha") && !strings.Contains(l, "?") || strings.Contains(l, "beta") && strings.Contains(l, "?") {
			t.Error(l)
		}
	}
}

func TestLineupReadsHerdr(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.env = append(f.env, "KIT_WORKSPACE_BACKEND=herdr")
	f.write(t, "bin/herdr", `#!/bin/sh
printf '%s\n' '{"id":"1","result":{"snapshot":{"workspaces":[{"workspace_id":"h1","label":"x beta"}],"panes":[{"workspace_id":"h1","agent":"claude","agent_status":"working"},{"workspace_id":"h1","agent":"codex"}]}}}'
`, 0o755)
	out := f.lineupSame(t, "lineup")
	mustContain(t, out, "HERDR")
	mustContain(t, out, "alpha space")
	mustContain(t, out, "claude working, codex unkno…")
}

const fakeGh = `#!/bin/sh
case "$*" in
"repo view"*) echo '{"nameWithOwner":"test/repo"}' ;;
*head=test:alpha*) echo '[[{"number":7,"state":"open","draft":true,"html_url":"https://github.test/7","head":{"ref":"alpha","repo":{"full_name":"test/repo"}}}]]' ;;
*head=test:beta*) echo '[[{"number":8,"state":"closed","merged_at":"2026-01-01T00:00:00Z","html_url":"https://github.test/8","head":{"ref":"beta","repo":{"full_name":"test/repo"}}}]]' ;;
*) echo '[[]]' ;;
esac
`

func TestLineupRemote(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/gh", fakeGh, 0o755)
	out := f.lineupSame(t, "lineup", "--remote")
	mustContain(t, out, "#7 OPEN (draft) https://github.test/7")
	mustContain(t, out, "#8 MERGED")
	mustContain(t, out, "gone gone-branch missing NONE")
	f.lineupSame(t, "lineup", "--remote", "--parked")
	f.lineupSame(t, "lineup", "--remote", "--tree")

	// An unreachable GitHub still lists everything, and fails like Go Kit.
	f.write(t, "bin/gh", "#!/bin/sh\necho 'error connecting to api.github.com' >&2\nexit 1\n", 0o755)
	out = f.lineupSame(t, "lineup", "--remote")
	mustContain(t, out, "UNKNOWN")
	mustContain(t, f.run(t, f.bkit, "root", "lineup", "--remote").err, "GitHub PR status unavailable: error connecting")

	if err := os.Remove(filepath.Join(f.dir, "bin/gh")); err != nil {
		t.Fatal(err)
	}
	r := f.run(t, f.bkit, "root", "lineup", "--remote")
	mustContain(t, r.err, "gh is not installed")
	mustContain(t, r.out, "UNKNOWN")
}

// Without --remote, a pipe never touches the network.
func TestLineupAsksGitHubOnlyWhenTold(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/gh", "#!/bin/sh\necho called > "+filepath.Join(f.dir, "gh-called")+"\n", 0o755)
	f.ok(t, f.bkit, "lineup")
	f.ok(t, f.bkit, "lineup", "--tree")
	if f.exists("gh-called") {
		t.Error("lineup ran gh")
	}
}

func TestLineupTreeShowsTheGraphiteStack(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	ran := filepath.Join(f.dir, "gt-ran")
	f.write(t, "bin/gt", `#!/bin/sh
echo "$*" >> `+ran+`
case "$PWD" in
*/beta) printf '◉  beta (needs restack)\n◯  alpha\n◯  master\n' ;;
*/alpha) printf '◉  alpha\n◯  master\n' ;;
*) exit 1 ;;
esac
`, 0o755)
	// gt sets Graphite up wherever it runs, so bkit leaves a repository without it alone.
	f.ok(t, f.bkit, "lineup", "--tree")
	if f.exists("gt-ran") {
		t.Error("ran gt in a repository without Graphite")
	}
	f.write(t, "root/liftoff-app-master/.git/.graphite_repo_config", "{}\n", 0o644)
	out := f.lineupSame(t, "lineup", "--tree")
	mustContain(t, out, "beta clean ↑1↓1 slot")
	mustContain(t, out, "stack 2")
	mustContain(t, out, "◉ beta (needs restack)")
}

func TestHasDBs_EmptyBatchUsesOnePSQLInvocation(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/pg_dump", "#!/bin/sh\n", 0o755)
	calls := filepath.Join(f.dir, "psql-calls")
	f.write(t, "bin/psql", "#!/bin/sh\necho call >> "+calls+"\n", 0o755)
	mustContain(t, f.lineupSame(t, "lineup", "--tree"), "shared from master")
	if got := f.read(t, "psql-calls"); got != "call\ncall\n" {
		t.Errorf("want one psql call from each binary, got %q", got)
	}
	f.write(t, "bin/psql", "#!/bin/sh\necho liftoff_alpha\n", 0o755)
	mustContain(t, f.lineupSame(t, "lineup", "--tree"), "● db liftoff_alpha")
}

func TestHasDBs_UnavailablePSQLIsBounded(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/pg_dump", "#!/bin/sh\n", 0o755)
	f.write(t, "bin/psql", "#!/bin/sh\nexec sleep 10\n", 0o755)
	start := time.Now()
	mustContain(t, normalize(f.ok(t, f.bkit, "lineup", "--tree")), "? db unknown")
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("waited %s for psql", took)
	}
}

func TestLineupRefusals(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	for _, args := range [][]string{{"lineup", "--agents", "--tree"}, {"lineup", "--agents", "--remote"}, {"lineup", "--agents", "--parked"}, {"lineup", "--agents"}} {
		f.lineupSame(t, args...)
	}
	f.env = append(f.env, "KIT_MASTER_DIR=nowhere")
	f.lineupSame(t, "lineup")
	mustContain(t, f.run(t, f.bkit, "root", "lineup").err, "master repo not found")
}

// The screen lists every worktree while GitHub still hangs, and closing it does not wait.
func TestLineupScreenOpensAtOnce(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/gh", "#!/bin/sh\nexec /bin/sleep 25\n", 0o755)
	s := f.open(t, "lineup")
	s.wait("checking GitHub")
	s.wait("dirty")
	start := time.Now()
	s.press("\x1b")
	s.end(0)
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("leaving took %s", took)
	}
	// The list stays behind.
	mustContain(t, s.text(), "SLOT  RUNNING")
}

func TestLineupScreenFillsInAndActs(t *testing.T) {
	t.Parallel()
	f := lineupFixture(t)
	f.write(t, "bin/gh", fakeGh, 0o755)
	s := f.open(t, "lineup")
	s.wait("#7 draft")
	// Master leads, then the last used: beta, then alpha.
	s.press("jj")
	s.wait("https://github.test/7")
	s.press("\r")
	s.wait("URLs")
	s.press("\x1b")
	s.wait("actions")
	s.press("\r")
	s.wait("URLs")
	// play, pause, restart, log, links
	s.press("5")
	s.end(0)
	mustContain(t, s.text(), "http://localhost:")
}
