package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// onPath makes bkit runnable by name, as the completion scripts run it.
func onPath(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	if err := os.Symlink(f.bkit, filepath.Join(f.dir, "bin/kit")); err != nil {
		t.Fatal(err)
	}
	return f
}

// Tab in a real zsh completes a worktree name, and the command then runs with it.
func TestZshCompletesWorktreeNames(t *testing.T) {
	t.Parallel()
	f := onPath(t)
	shell := f
	shell.bkit = "/bin/zsh"
	s := shell.open(t, "-f", "-i")
	s.press("PS1='> '; autoload -Uz compinit; compinit -D -u; eval \"$(kit completion zsh)\"; echo rea''dy\r")
	s.wait("ready")
	s.press("kit links al\t\r")
	s.wait("http://localhost:3970")
	s.press("kit ports log\t\r")
	s.wait("http://localhost:3980")
	s.press("exit\r")
	s.wait("exit=0")
}

// complete asks a script what it offers for the last of words.
func (f fixture) complete(t *testing.T, shell string, words ...string) string {
	t.Helper()
	var args []string
	var script string
	switch shell {
	case "zsh":
		// Stubs stand in for the completion system, which only runs inside the line editor.
		script = `compdef() { }; compadd() { local -a v; v=(${(P)2}); print -rl -- $v }; _arguments() { print static }
eval "$(kit completion zsh)"; words=("$@"); CURRENT=$#; _kit`
		args = []string{"-f", "-c", script, "zsh"}
	case "bash":
		script = `eval "$(kit completion bash)"; COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _kit; printf '%s\n' "${COMPREPLY[@]}"`
		args = []string{"--noprofile", "--norc", "-c", script, "bash"}
	}
	cmd := f.command(t, "/bin/"+shell, append(args, words...)...)
	cmd.Dir = f.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", shell, words, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCompletionOffersNamesOnlyWhereOneGoes(t *testing.T) {
	t.Parallel()
	f := onPath(t)
	const all = "master\nalpha\nlogin-fix"
	for _, shell := range []string{"zsh", "bash"} {
		for _, c := range []struct {
			words []string
			want  string
		}{
			{[]string{"kit", "play", ""}, all},
			{[]string{"kit", "log", "--only", "app", "-f", ""}, all},
			{[]string{"kit", "wash", ""}, "alpha\nlogin-fix"},
		} {
			if got := f.complete(t, shell, c.words...); got != c.want {
				t.Errorf("%s %v: got %q, want %q", shell, c.words, got, c.want)
			}
		}
		for _, words := range [][]string{{"kit", "play", "alpha", ""}, {"kit", "log", "--only", ""}, {"kit", "design", ""}, {"kit", "play", "--"}} {
			if got := f.complete(t, shell, words...); strings.Contains(got, "alpha") {
				t.Errorf("%s %v offered names: %q", shell, words, got)
			}
		}
	}
	if got := f.complete(t, "bash", "kit", "play", "al"); got != "alpha" {
		t.Errorf("bash prefix: %q", got)
	}
}

func TestEveryWayToAskForCompletionAgrees(t *testing.T) {
	t.Parallel()
	f := onPath(t)
	for _, shell := range []string{"zsh", "bash", "fish"} {
		a, b := f.run(t, f.bkit, "root", "completion", shell), f.run(t, f.bkit, "root", "--completions", shell)
		if a.code != 0 || a.out != b.out || !strings.Contains(a.out, "kit names") {
			t.Errorf("%s: exit %d, same %v", shell, a.code, a.out == b.out)
		}
		if fish, err := exec.LookPath("fish"); err == nil && shell == "fish" {
			cmd := exec.Command(fish, "--no-execute")
			cmd.Stdin = strings.NewReader(a.out)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("fish refuses the script: %s", out)
			}
		}
	}
}
