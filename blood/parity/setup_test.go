package parity

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests here install nothing: brew, yarn, blood and codesign are scripts in the fixture, and
// git reaches GitHub only as a repository that the fixture holds.

// machine is a clinic whose apps are all there, and whose brew logs what it installs and then puts
// a working fake in place, unless a file fail-<formula> exists.
func machine(t *testing.T) fixture {
	t.Helper()
	f := clinic(t)
	for _, app := range []string{"Ghostty.app", "Zed.app"} {
		f.mkdir(t, "home/Applications/"+app)
	}
	f.write(t, "bin/brew", `#!/bin/sh
case $1 in --prefix) echo /opt/fake; exit 0;; --version) echo Homebrew 4.9; exit 0;; esac
here=${0%/bin/brew}
echo "$*" >> "$here/brew.log"
for last; do :; done
[ -e "$here/fail-$last" ] && { echo "no bottle for $last" >&2; exit 1; }
name=$last; [ "$last" = redis ] && name=redis-cli
printf '#!/bin/sh\ncase $1 in ping) echo PONG;; *) echo %s 1.0;; esac\n' "$name" > "$here/bin/$name"
/bin/chmod +x "$here/bin/$name"
`, 0o755)
	return f
}

func (f fixture) mkdir(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(f.dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) remove(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(f.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// everything is every file of the fixture with what it holds.
func (f fixture) everything(t *testing.T) string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(f.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		line := strings.TrimPrefix(path, f.dir)
		if d.Type().IsRegular() && !strings.HasSuffix(line, ".lock") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += " " + string(data)
		}
		if !strings.HasSuffix(line, ".lock") {
			all = append(all, line)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(all)
	return strings.Join(all, "\n")
}

func (f fixture) installed() string {
	data, _ := os.ReadFile(filepath.Join(f.dir, "brew.log"))
	return string(data)
}

// remote makes git take `url` for a repository of the fixture that holds `files`, and refuses every
// other transport, so nothing can leave the machine.
func (f *fixture) remote(t *testing.T, url string, files map[string]string, tags ...string) {
	t.Helper()
	src := filepath.Join(f.dir, "remote")
	f.mkdir(t, "remote")
	for name, body := range files {
		f.mkdir(t, "remote/"+filepath.Dir(name))
		f.write(t, "remote/"+name, body, 0o644)
	}
	f.git(t, src, "init", "-q", "-b", "master")
	f.git(t, src, "add", "-A")
	f.git(t, src, "commit", "-q", "-m", "one")
	for _, tag := range tags {
		f.git(t, src, "tag", "-a", "-m", tag, tag)
	}
	f.write(t, "gitconfig", "[url \"file://"+src+"\"]\n\tinsteadOf = "+url+"\n", 0o644)
	f.env = append(f.env, "GIT_CONFIG_GLOBAL="+filepath.Join(f.dir, "gitconfig"), "GIT_ALLOW_PROTOCOL=file")
}

// detached runs a command with no terminal at all, even when the tests have one.
func (f fixture) detached(t *testing.T, bin string, args ...string) result {
	t.Helper()
	cmd := f.command(t, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return result{out: string(out), code: cmd.ProcessState.ExitCode()}
}

func TestSetupOnACompleteMachineChangesNothing(t *testing.T) {
	t.Parallel()
	f := machine(t)
	before := f.everything(t)
	for _, args := range [][]string{{"setup"}, {"setup", "--yes"}, {"setup", "--dry-run"}} {
		r := f.run(t, f.bkit, "root", args...)
		if r.code != 0 {
			t.Errorf("%v: exit %d\n%s%s", args, r.code, r.out, r.err)
		}
		mustContain(t, r.out, "nothing to do")
	}
	s := f.open(t, "setup")
	s.wait("ready to go")
	s.wait("exit=0")
	if after := f.everything(t); after != before {
		t.Errorf("setup changed a complete machine:\n%s", after)
	}
}

func TestSetupDryRunMatchesGo(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.env = append(f.env, "KIT_WORKSPACE_BACKEND=herdr")
	f.write(t, "bin/gh", "#!/bin/sh\n[ \"$1\" = auth ] && exit 1\necho gh version 2.0\n", 0o755)
	f.write(t, "bin/redis-cli", "#!/bin/sh\nexit 1\n", 0o755)
	f.remove(t, "bin/uv", "bin/ruff", "bin/herdr", "bin/pg_isready", "bin/node", "venv/bin/activate", "root/liftoff-app-master")
	before := f.everything(t)
	want, got := f.detached(t, f.kit, "setup", "--dry-run"), f.detached(t, f.bkit, "setup", "-n")
	plan := func(r result) string {
		_, after, found := strings.Cut(normalize(r.out), "planned actions\n")
		if !found {
			t.Fatalf("no plan:\n%s", r.out)
		}
		return after
	}
	if w, g := plan(want), plan(got); w != g || want.code != got.code {
		t.Errorf("exit kit=%d bkit=%d\n--- kit\n%s\n--- bkit\n%s", want.code, got.code, w, g)
	}
	for _, line := range []string{"brew install uv", "brew install postgresql@17 pgvector postgis", "brew install node yarn", "run `gh auth login` interactively", "then yarn install"} {
		mustContain(t, got.out, line)
	}
	if after := f.everything(t); after != before {
		t.Errorf("a dry run changed something:\n%s", after)
	}
}

func TestSetupWithoutATerminalInstallsNothing(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "bin/uv", "bin/ruff", "root/liftoff-app-master")
	before := f.everything(t)
	want, got := f.detached(t, f.kit, "setup"), f.detached(t, f.bkit, "setup")
	if f.installed() != "" || f.exists("root/liftoff-app-master") {
		t.Errorf("something was installed or cloned without a terminal:\n%s\n%s", want.out, f.installed())
	}
	if want.code != got.code || got.code != 1 {
		t.Errorf("exit kit=%d bkit=%d, want 1\n%s", want.code, got.code, got.out)
	}
	mustContain(t, got.out, "nothing was changed")
	// Go Kit failed above, so only bkit is held to leaving every file alone.
	before = f.everything(t)
	f.detached(t, f.bkit, "setup")
	if f.everything(t) != before {
		t.Error("kit setup changed a file without a terminal")
	}
}

func TestSetupOffersEachMissingToolOnce(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "bin/uv", "bin/ruff", "bin/redis-cli")
	s := f.open(t, "setup")
	for _, name := range []string{"uv", "ruff", "redis"} {
		s.wait("Run `brew install " + name + "`?")
		s.press("y")
	}
	s.wait("ready to go")
	s.end(0)
	if got := f.installed(); got != "install uv\ninstall ruff\ninstall redis\n" {
		t.Errorf("brew got:\n%s", got)
	}
}

// Rex is where worktrees open, so setup installs it. Ghostty only counts where it is there already.
func TestSetupInstallsRexAndNotGhostty(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "bin/rex", "home/Applications/Ghostty.app")
	r := f.hiding(t, []string{"Ghostty.app", "Rex.app", "Rex Beta.app"}, "setup", "--yes")
	if got := f.installed(); got != "install --cask rex-app\n" {
		t.Errorf("brew got:\n%s\n%s%s", got, r.out, r.err)
	}
}

func TestSetupDecliningInstallsNothing(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "bin/uv", "bin/ruff", "root/liftoff-app-master")
	before := f.everything(t)
	s := f.open(t, "setup")
	s.wait("Run `brew install uv`?")
	s.press("n")
	s.wait("Run `brew install ruff`?")
	s.press("\x1b")
	s.wait("Clone master")
	s.press("n")
	s.wait("still has failures")
	s.end(1)
	if after := f.everything(t); after != before {
		t.Errorf("declining changed something:\n%s", after)
	}
}

func TestSetupGoesOnAfterAFailedInstall(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "bin/uv", "bin/ruff")
	f.write(t, "fail-uv", "", 0o644)
	config := f.read(t, "home/.config/kit/config.toml")
	r := f.detached(t, f.bkit, "setup", "--yes")
	out := normalize(r.out)
	if r.code != 1 {
		t.Errorf("exit %d, want 1\n%s", r.code, out)
	}
	for _, want := range []string{"no bottle for uv", "error: brew install uv failed", "✓ ruff ruff 1.0", "✗ uv", "still has failures"} {
		mustContain(t, out, want)
	}
	if got := f.installed(); got != "install uv\ninstall ruff\n" {
		t.Errorf("brew got:\n%s", got)
	}
	if f.read(t, "home/.config/kit/config.toml") != config {
		t.Error("settings were saved although setup did not finish")
	}
}

func TestSetupClonesMasterAndSavesWhatIsMissing(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remote(t, "https://github.com/liftoff-inc/liftoff-app.git", map[string]string{"frontend/app/package.json": "{}", "frontend/admin/package.json": "{}"})
	f.write(t, "bin/yarn", "#!/bin/sh\n[ \"$1\" = --version ] && { echo 1.22.0; exit; }\necho \"$PWD $*\" >> \""+f.dir+"/yarn.log\"\n/bin/mkdir -p node_modules\n", 0o755)
	f.write(t, "home/.config/kit/config.toml", "# mine\nschema = 2\n\n[settings]\n  editor = \"cursor\"\n  future_key = 1\n", 0o600)
	f.remove(t, "root/liftoff-app-master", "venv/bin/activate")
	r := f.detached(t, f.bkit, "setup", "--yes")
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	if got, want := f.read(t, "yarn.log"), master+"/frontend/app install\n"+master+"/frontend/admin install\n"; got != want {
		t.Errorf("yarn got:\n%swant:\n%s", got, want)
	}
	saved := f.read(t, "home/.config/kit/config.toml")
	for _, want := range []string{"# mine", `editor = "cursor"`, "future_key = 1", "root = \"" + f.dir + "/root\"", `master_dir = "liftoff-app-master"`, `liftoff_repo = "https://github.com/liftoff-inc/liftoff-app.git"`} {
		mustContain(t, saved, want)
	}
	before := f.everything(t)
	if r = f.detached(t, f.bkit, "setup", "--yes"); r.code != 0 || f.everything(t) != before {
		t.Errorf("a second run changed something, exit %d\n%s", r.code, r.out)
	}
}

// A bkit that is not on PATH gets one line in the startup file, and only on an answer to that
// question.
func TestSetupAsksBeforeTouchingTheStartupFile(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.mkdir(t, "apart")
	f.copyBkit(t, "apart/bkit")
	f.bkit = filepath.Join(f.dir, "apart/bkit")
	f.write(t, "home/.zshrc", "alias x=y\n", 0o644)
	r := f.detached(t, f.bkit, "setup", "--yes")
	mustContain(t, r.out, "yourself: export PATH=")
	if got := f.read(t, "home/.zshrc"); got != "alias x=y\n" {
		t.Errorf("--yes edited the startup file:\n%s", got)
	}
	want := "alias x=y\n\n# kit-setup: kit folder on PATH\nexport PATH=\"" + f.dir + "/apart:$PATH\"\n"
	// The second run still cannot see the new PATH, and must not add the line again.
	for range 2 {
		s := f.open(t, "setup")
		s.wait("Append a line to")
		s.press("y")
		s.wait("restart your terminal")
		s.wait("exit=0")
		if got := f.read(t, "home/.zshrc"); got != want {
			t.Errorf("startup file:\n%q\nwant\n%q", got, want)
		}
	}
}

func TestSetupOffersToAdoptWorktrees(t *testing.T) {
	t.Parallel()
	f := machine(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, master, "init", "-q", "-b", "master")
	f.git(t, master, "commit", "-q", "--allow-empty", "-m", "one")
	f.git(t, master, "worktree", "add", "-q", "-b", "zz-parity-setup", filepath.Join(f.dir, "root/zz-parity-setup"))
	config := f.read(t, "home/.config/kit/config.toml")
	r := f.detached(t, f.bkit, "setup", "--yes")
	mustContain(t, r.out, "zz-parity-setup")
	if f.read(t, "home/.config/kit/config.toml") != config {
		t.Error("--yes adopted a worktree")
	}
	s := f.open(t, "setup")
	s.wait("Set up all existing workspaces?")
	s.press("y")
	s.wait("existing workspaces ready")
	s.end(0)
	mustContain(t, f.read(t, "home/.config/kit/config.toml"), "[worktrees.zz-parity-setup]")
}

func TestSetupIsOfferedOnAMachineWithoutAConfig(t *testing.T) {
	t.Parallel()
	f := machine(t)
	f.remove(t, "home/.config/kit/config.toml")
	if r := f.detached(t, f.bkit, "slots"); r.code != 0 || strings.Contains(r.out, "set up") {
		t.Errorf("a script was asked to set up, exit %d\n%s", r.code, r.out)
	}
	s := f.open(t, "slots")
	s.wait("has not been set up")
	s.press("n")
	s.wait("setup required")
	s.end(1)
	if f.exists("home/.config/kit/config.toml") {
		t.Error("declining wrote a config")
	}
}

func (f fixture) copyBkit(t *testing.T, to string) {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("BKIT"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, to, string(data), 0o755)
}

const kitRepo = "https://github.com/andreicstoica/kit"

const program = "bkit-macos-arm64"

// releases is a fixture with a copy of bkit installed in install/, a kit beside it, and releases
// under the given tags. A curl that knows only their downloads hands out `built` and its checksum.
func releases(t *testing.T, built string, tags ...string) fixture {
	t.Helper()
	f := newFixture(t)
	f.remote(t, kitRepo, map[string]string{"README.md": "Kit\n"}, tags...)
	f.mkdir(t, "install")
	f.copyBkit(t, "install/bkit")
	f.write(t, "install/kit", "go kit\n", 0o755)
	for _, tag := range tags {
		f.mkdir(t, "downloads/"+tag)
		f.write(t, "downloads/"+tag+"/"+program, built, 0o644)
		f.write(t, "downloads/"+tag+"/"+program+".sha256", fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(built)), program), 0o644)
	}
	f.write(t, "bin/curl", `#!/bin/sh
while [ $# -gt 1 ]; do [ "$1" = -o ] && out=$2; shift; done
echo "$1" >> "`+f.dir+`/curl.log"
/bin/cp "`+f.dir+`/downloads/${1#`+kitRepo+`/releases/download/}" "$out" || exit 22
`, 0o755)
	f.bkit = filepath.Join(f.dir, "install/bkit")
	return f
}

// current is the version of the bkit under test.
func current(t *testing.T) string {
	t.Helper()
	if os.Getenv("BKIT") == "" {
		t.Skip("set BKIT to a built kit binary")
	}
	out, err := exec.Command(os.Getenv("BKIT"), "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

const newBkit = "#!/bin/sh\necho 9.2.0\n"

// untouched fails unless the installed bkit is still the one that was there, with nothing left over.
func (f fixture) untouched(t *testing.T) {
	t.Helper()
	old, err := os.ReadFile(os.Getenv("BKIT"))
	if err != nil {
		t.Fatal(err)
	}
	if f.read(t, "install/bkit") != string(old) {
		t.Error("the installed kit changed")
	}
	f.tidy(t, "install/bkit install/kit")
}

func (f fixture) tidy(t *testing.T, want string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "install"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, "install/"+e.Name())
	}
	if got := strings.Join(names, " "); got != want {
		t.Errorf("install folder holds %q, want %q", got, want)
	}
}

func TestUpdateReplacesBkit(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit, "v9.0.0", "bkit-v9.2.0")
	// A beta left this.
	f.write(t, "install/bkit.previous", "older", 0o755)
	r := f.detached(t, f.bkit, "update", "--check")
	mustContain(t, r.out, "kit 9.2.0 is out, and you have "+current(t))
	if f.exists("curl.log") {
		t.Error("--check downloaded something")
	}
	if r = f.detached(t, f.bkit, "update"); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, r.out, "kit "+current(t)+" → 9.2.0\n✓ updated\n")
	if f.read(t, "install/bkit") != newBkit || f.read(t, "install/kit") != "go kit\n" {
		t.Error("the wrong files changed")
	}
	f.tidy(t, "install/bkit install/kit")
}

func TestUpdateSaysWhenThereIsNothing(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]string{"v9.0.0": "no releases yet", "bkit-v" + current(t): "is the newest", "bkit-v0.0.9": "newer than the latest release"} {
		t.Run(tag, func(t *testing.T) {
			f := releases(t, newBkit, tag)
			r := f.detached(t, f.bkit, "update")
			if r.code != 0 || f.exists("curl.log") {
				t.Errorf("exit %d\n%s", r.code, r.out)
			}
			mustContain(t, r.out, want)
			f.untouched(t)
		})
	}
}

func TestUpdateKeepsTheOldBkitOnAnyFailure(t *testing.T) {
	t.Parallel()
	const at = "downloads/bkit-v9.2.0/" + program
	for name, c := range map[string]struct {
		built, want string
		breakIt     func(*testing.T, fixture)
	}{
		"no download":     {newBkit, "download https://", func(t *testing.T, f fixture) { f.remove(t, at) }},
		"no checksum":     {newBkit, "download https://", func(t *testing.T, f fixture) { f.remove(t, at+".sha256") }},
		"empty checksum":  {newBkit, "damaged", func(t *testing.T, f fixture) { f.write(t, at+".sha256", "", 0o644) }},
		"damaged":         {newBkit, "damaged", func(t *testing.T, f fixture) { f.write(t, at, newBkit[:10], 0o644) }},
		"does not start":  {"#!/bin/sh\nexit 1\n", "does not run as kit", nil},
		"not a program":   {"garbage", "does not run as kit", nil},
		"another version": {"#!/bin/sh\necho 0.1.0\n", "calls itself 0.1.0", nil},
		"no network":      {newBkit, "look for releases", func(t *testing.T, f fixture) { f.remove(t, "remote") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := releases(t, c.built, "bkit-v9.2.0")
			if c.breakIt != nil {
				c.breakIt(t, f)
			}
			r := f.detached(t, f.bkit, "update")
			if r.code != 1 {
				t.Errorf("exit %d, want 1\n%s", r.code, r.out)
			}
			mustContain(t, r.out, c.want)
			f.untouched(t)
		})
	}
}

func TestUpdateTakesBetasOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	f := releases(t, "#!/bin/sh\necho 9.0.0-beta.10\n", "bkit-v9.0.0-beta.9", "bkit-v9.0.0-beta.10")
	if !strings.Contains(current(t), "-beta.") {
		mustContain(t, f.detached(t, f.bkit, "update", "--check").out, "no releases yet")
	}
	mustContain(t, f.detached(t, f.bkit, "update", "--check", "--beta").out, "kit 9.0.0-beta.10 is out")
	f.untouched(t)
	old := f.read(t, "install/bkit")
	r := f.detached(t, f.bkit, "update", "--beta")
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, r.out, "→ 9.0.0-beta.10")
	mustContain(t, f.read(t, "curl.log"), "/releases/download/bkit-v9.0.0-beta.10/"+program+"\n")
	if f.read(t, "install/bkit.previous") != old {
		t.Error("the beta did not keep the version before it")
	}
	f.tidy(t, "install/bkit install/bkit.previous install/kit")
}

// Started through a link, update replaces what the link leads to, and only when that is a bkit or a kit.
func TestUpdateFollowsALinkToBkitOnly(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit, "bkit-v9.2.0")
	f.mkdir(t, "onpath")
	link := filepath.Join(f.dir, "onpath/bkit")
	if err := os.Symlink("../install/bkit", link); err != nil {
		t.Fatal(err)
	}
	if r := f.detached(t, link, "update"); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	if to, err := os.Readlink(link); err != nil || to != "../install/bkit" {
		t.Errorf("the link changed: %q %v", to, err)
	}
	if f.read(t, "install/bkit") != newBkit {
		t.Error("the target was not replaced")
	}

	f = releases(t, newBkit, "bkit-v9.2.0")
	f.copyBkit(t, "install/tool")
	other := filepath.Join(f.dir, "install/other-bkit")
	if err := os.Symlink("tool", other); err != nil {
		t.Fatal(err)
	}
	old := f.read(t, "install/tool")
	for _, bin := range []string{other, filepath.Join(f.dir, "install/tool")} {
		r := f.detached(t, bin, "update")
		if r.code != 1 || f.read(t, "install/tool") != old || f.exists("curl.log") {
			t.Errorf("a file named tool was not left alone, exit %d\n%s", r.code, r.out)
		}
		mustContain(t, r.out, "not named kit")
	}

	// The Blood version is going to be called kit one day.
	f = releases(t, newBkit, "bkit-v9.2.0")
	f.copyBkit(t, "install/kit")
	if r := f.detached(t, filepath.Join(f.dir, "install/kit"), "update"); r.code != 0 || f.read(t, "install/kit") != newBkit {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
	f.tidy(t, "install/bkit install/kit")
}

// A curl that gets its headers first and the file in two halves shows how far it is.
func TestUpdateShowsTheDownload(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit, "bkit-v9.2.0")
	f.write(t, "bin/curl", `#!/bin/sh
while [ $# -gt 1 ]; do case $1 in -o) out=$2;; -D) headers=$2;; esac; shift; done
from="`+f.dir+`/downloads/${1#`+kitRepo+`/releases/download/}"
case $1 in *.sha256) exec /bin/cp "$from" "$out";; esac
printf 'HTTP/2 302 \r\ncontent-length: 0\r\n\r\nHTTP/2 200 \r\ncontent-length: 4000000\r\n\r\n' > "$headers"
/usr/bin/head -c 2000000 /dev/zero > "$out"
/bin/sleep 0.4
/bin/cp "$from" "$out"
`, 0o755)
	s := f.open(t, "update")
	s.wait("2.0 of 4.0 MB")
	s.wait("✓ updated")
	if f.read(t, "install/bkit") != newBkit {
		t.Error("it did not update")
	}
}

func TestLineupTellsAboutAnUpdateOnceItKnows(t *testing.T) {
	t.Parallel()
	const hint = "kit 9.2.0 is out"
	f := lineupFixture(t)
	f.rexAgent(t, "working")
	f.remote(t, kitRepo, map[string]string{"README.md": "Kit\n"}, "bkit-v9.2.0")
	lineup := func(env ...string) string {
		t.Helper()
		g := f
		g.env = append(append([]string{}, f.env...), env...)
		s := g.open(t, "lineup")
		s.wait("1 working")
		s.press("\x1b")
		s.end(0)
		return s.text()
	}
	if out := lineup(); strings.Contains(out, hint) || f.exists("state/bkit-update-check") {
		t.Errorf("it looked although KIT_NO_UPDATE_CHECK is set\n%s", out)
	}
	mustContain(t, lineup("KIT_NO_UPDATE_CHECK="), hint)
	if got := f.read(t, "state/bkit-update-check"); got != "9.2.0" {
		t.Errorf("noted %q", got)
	}

	// The same day it does not ask again, and later no answer is no trouble.
	f.remove(t, "remote")
	mustContain(t, lineup("KIT_NO_UPDATE_CHECK="), hint)
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(f.dir, "state/bkit-update-check"), old, old); err != nil {
		t.Fatal(err)
	}
	mustContain(t, lineup("KIT_NO_UPDATE_CHECK="), hint)
	if st, err := os.Stat(filepath.Join(f.dir, "state/bkit-update-check")); err != nil || time.Since(st.ModTime()) > time.Hour {
		t.Error("a day without an answer does not count as asked")
	}

	g := f
	g.env = append(append([]string{}, f.env...), "KIT_NO_UPDATE_CHECK=")
	if r := g.run(t, g.bkit, "root", "lineup"); strings.Contains(r.out+r.err, hint) {
		t.Error("a script saw the hint")
	}
	f.write(t, "state/bkit-update-check", current(t), 0o600)
	if out := lineup("KIT_NO_UPDATE_CHECK="); strings.Contains(out, "is out") {
		t.Errorf("a hint about the version that runs\n%s", out)
	}
}

func TestUpdateRollsBack(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit)
	r := f.detached(t, f.bkit, "update", "--rollback")
	if r.code != 1 {
		t.Errorf("exit %d", r.code)
	}
	mustContain(t, r.out, "there is no release before "+current(t))
	f.untouched(t)
	for want, tags := range map[string][]string{"0.0.9-beta.10": {"bkit-v9.2.0", "bkit-v0.0.9-beta.9", "bkit-v0.0.9-beta.10"}, "0.0.8": {"bkit-v0.0.7", "bkit-v0.0.8", "bkit-v0.0.9-beta.1", "bkit-v" + current(t)}} {
		g := releases(t, newBkit, tags...)
		r = g.detached(t, g.bkit, "update", "--rollback")
		mustContain(t, r.out, "/kit/bkit-v"+want+"/blood/install.sh | KIT_VERSION="+want+" KIT_INSTALL_DIR=")
		if r.code != 0 {
			t.Errorf("exit %d\n%s", r.code, r.out)
		}
		g.untouched(t)
	}

	f.write(t, "install/bkit.previous", "#!/bin/sh\nexit 1\n", 0o755)
	r = f.detached(t, f.bkit, "update", "--rollback")
	if r.code != 1 {
		t.Errorf("rolled back to a broken bkit\n%s", r.out)
	}
	mustContain(t, r.out, "does not run as kit")
	f.tidy(t, "install/bkit install/bkit.previous install/kit")

	current := f.read(t, "install/bkit")
	older := "#!/bin/sh\necho 0.0.9\n"
	f.write(t, "install/bkit.previous", older, 0o755)
	if r = f.detached(t, f.bkit, "update", "--rollback"); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, r.out, "back to kit 0.0.9")
	if f.read(t, "install/bkit") != older || f.read(t, "install/bkit.previous") != current {
		t.Error("the two were not swapped")
	}
	f.tidy(t, "install/bkit install/bkit.previous install/kit")
}
