package parity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// install runs install.sh as `curl | bash` does, with kit going to the fixture's install/.
func (f fixture) install(t *testing.T, env ...string) result {
	t.Helper()
	script, err := os.ReadFile("../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/bash")
	cmd.Stdin = strings.NewReader(string(script))
	cmd.Dir = f.dir
	cmd.Env = append([]string{"HOME=" + f.dir + "/home", "PATH=" + f.dir + "/bin:/usr/bin:/bin:/usr/sbin:/sbin", "KIT_INSTALL_DIR=" + f.dir + "/install"}, env...)
	out, _ := cmd.CombinedOutput()
	return result{out: string(out), code: cmd.ProcessState.ExitCode()}
}

// listed makes GitHub answer with these releases, in this order.
func (f fixture) listed(t *testing.T, tags ...string) {
	t.Helper()
	body := "[\n"
	for _, tag := range tags {
		body += `  {"tag_name": "` + tag + `", "name": "x"},` + "\n"
	}
	f.write(t, "releases.json", body+"]\n", 0o644)
	curl := f.read(t, "bin/curl")
	f.write(t, "bin/curl", strings.Replace(curl, "echo \"$1\"", "case $1 in https://api.github.com/*) exec /bin/cat \""+f.dir+"/releases.json\";; esac\necho \"$1\"", 1), 0o755)
}

func TestInstallPicksTheNewestRelease(t *testing.T) {
	t.Parallel()
	for want, tags := range map[string][]string{
		"9.2.0":         {"bkit-v9.3.0-beta.1", "v10.0.0", "bkit-v9.2.0", "bkit-v9.1.10"},
		"9.2.0-beta.10": {"v10.0.0", "bkit-v9.2.0-beta.9", "bkit-v9.2.0-beta.10", "bkit-v9.2.0-rc.11"},
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			f := releases(t, "#!/bin/sh\necho "+want+"\n", "bkit-v"+want)
			f.listed(t, tags...)
			r := f.install(t)
			if r.code != 0 {
				t.Fatalf("exit %d\n%s", r.code, r.out)
			}
			mustContain(t, r.out, "installed kit "+want)
			mustContain(t, r.out, "is not on your PATH yet")
			mustContain(t, f.read(t, "install/kit"), "echo "+want)
			for range 2 {
				f.tidy(t, "install/bkit install/kit install/kit-go")
				if f.read(t, "install/kit-go") != "go kit\n" {
					t.Error("the kit that was there is gone")
				}
				// A second run must not take the new kit for the old one.
				f.install(t)
			}
		})
	}
}

// A bkit that is a link, as in a checkout, is replaced and what it led to stays as it was.
func TestInstallReplacesALinkAndNotItsTarget(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit, "bkit-v9.2.0")
	f.mkdir(t, "checkout")
	f.write(t, "checkout/bkit", "built here\n", 0o755)
	f.remove(t, "install/kit")
	if err := os.Symlink("../checkout/bkit", filepath.Join(f.dir, "install/kit")); err != nil {
		t.Fatal(err)
	}
	if r := f.install(t, "KIT_VERSION=9.2.0"); r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	if f.read(t, "install/kit") != newBkit || f.read(t, "checkout/bkit") != "built here\n" {
		t.Error("the wrong file was replaced")
	}
}

func TestInstallKeepsTheOldBkitOnAnyFailure(t *testing.T) {
	t.Parallel()
	const at = "downloads/bkit-v9.2.0/" + program
	for name, c := range map[string]struct {
		built, want string
		breakIt     func(*testing.T, fixture)
	}{
		"Intel":           {newBkit, "Apple silicon", func(t *testing.T, f fixture) { f.write(t, "bin/sysctl", "#!/bin/sh\nexit 1\n", 0o755) }},
		"old macOS":       {newBkit, "macOS 15 or newer", func(t *testing.T, f fixture) { f.write(t, "bin/sw_vers", "#!/bin/sh\necho 14.7\n", 0o755) }},
		"no download":     {newBkit, "no download for kit 9.2.0", func(t *testing.T, f fixture) { f.remove(t, at+".sha256") }},
		"broken off":      {newBkit, "broke off", func(t *testing.T, f fixture) { f.remove(t, at) }},
		"damaged":         {newBkit, "damaged", func(t *testing.T, f fixture) { f.write(t, at, newBkit[:10], 0o644) }},
		"empty checksum":  {newBkit, "damaged", func(t *testing.T, f fixture) { f.write(t, at+".sha256", "", 0o644) }},
		"does not start":  {"#!/bin/sh\nexit 1\n", "does not start", nil},
		"another version": {"#!/bin/sh\necho 0.1.0\n", "calls itself 0.1.0", nil},
		"no releases":     {newBkit, "no releases yet", func(t *testing.T, f fixture) { f.listed(t, "v9.0.0") }},
		"no network":      {newBkit, "could not ask GitHub", func(t *testing.T, f fixture) { f.listed(t); f.remove(t, "releases.json") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := releases(t, c.built, "bkit-v9.2.0")
			f.listed(t, "bkit-v9.2.0")
			if c.breakIt != nil {
				c.breakIt(t, f)
			}
			r := f.install(t)
			if r.code != 1 {
				t.Errorf("exit %d, want 1\n%s", r.code, r.out)
			}
			mustContain(t, r.out, c.want)
			f.untouched(t)
		})
	}
}

// The script behind the README's command, with the inner installer and GitHub's list from the fixture.
func (f fixture) installFromReadme(t *testing.T, env ...string) result {
	t.Helper()
	f.listed(t, "bkit-v9.2.0")
	for name, from := range map[string]string{"outer.sh": "../../install.sh", "inner.sh": "../install.sh"} {
		script, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		f.write(t, name, string(script), 0o644)
	}
	f.write(t, "bin/curl", strings.Replace(f.read(t, "bin/curl"), "case $1 in", "case $1 in */main/blood/install.sh) exec /bin/cp \""+f.dir+"/inner.sh\" \"$out\";;", 1), 0o755)
	cmd := exec.Command("/bin/bash", "-c", "/bin/cat outer.sh | /bin/bash")
	cmd.Dir = f.dir
	// Without a terminal, setup only says what is missing.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append([]string{"HOME=" + f.dir + "/home", "PATH=" + f.dir + "/bin:/usr/bin:/bin:/usr/sbin:/sbin"}, env...)
	out, _ := cmd.CombinedOutput()
	return result{out: string(out), code: cmd.ProcessState.ExitCode()}
}

const setupTeller = "#!/bin/sh\n[ \"$1\" = setup ] && { echo \"setup ran as $0\"; exit 1; }\necho 9.2.0\n"

func TestTheReadmeInstallsWhereKitAlreadyIs(t *testing.T) {
	t.Parallel()
	f := releases(t, setupTeller, "bkit-v9.2.0")
	r := f.installFromReadme(t)
	mustContain(t, r.out, "setup ran as "+f.dir+"/home/.local/bin/kit")
	mustContain(t, r.out, "setup is not finished")
	if r.code != 0 || f.read(t, "home/.local/bin/kit") != setupTeller || f.read(t, "install/kit") != "go kit\n" {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}

	f = releases(t, setupTeller, "bkit-v9.2.0")
	r = f.installFromReadme(t, "PATH="+f.dir+"/bin:"+f.dir+"/install:/usr/bin:/bin:/usr/sbin:/sbin")
	if r.code != 0 || f.read(t, "install/kit") != setupTeller || f.read(t, "install/kit-go") != "go kit\n" || f.exists("home/.local") {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
}

func TestTheReadmeBuildsTheGoVersionOnOlderMacs(t *testing.T) {
	t.Parallel()
	f := releases(t, newBkit, "bkit-v9.2.0")
	f.write(t, "bin/sw_vers", "#!/bin/sh\necho 14.7\n", 0o755)
	f.write(t, "bin/brew", "#!/bin/sh\n", 0o755)
	f.write(t, "bin/go", `#!/bin/sh
case "$*" in
"env GOBIN") ;;
"env GOPATH") echo "$HOME/go";;
"install github.com/andreicstoica/kit@latest") mkdir -p "$HOME/go/bin"; printf '#!/bin/sh\necho setup of the Go version\n' > "$HOME/go/bin/kit"; chmod +x "$HOME/go/bin/kit";;
esac
`, 0o755)
	for range 2 {
		r := f.installFromReadme(t, "SHELL=/bin/zsh")
		mustContain(t, r.out, "setup of the Go version")
		if r.code != 0 || f.exists("curl.log") {
			t.Errorf("exit %d\n%s", r.code, r.out)
		}
	}
	if got := strings.Count(f.read(t, "home/.zshrc"), "/go/bin:$PATH"); got != 1 {
		t.Errorf("%d PATH lines", got)
	}
}
