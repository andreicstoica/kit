package parity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What kit does side by side, or in a quicker way, to keep play and wash short.

func TestPlayAsksRabbitMQsWebInterfaceFirst(t *testing.T) {
	t.Parallel()
	name := wt + "web"
	f := services(t, map[string]int{name: idleSlot()})
	// A vhost has to be there before anyone gets rights in it, as with the real one.
	f.write(t, "bin/curl", `#!/bin/sh
for url; do :; done
echo "$url" >> "$HOME/curl.log"
case $url in */vhosts/*) : > "$HOME/vhost";; *) [ -e "$HOME/vhost" ] || exit 22;; esac
`, 0o755)
	f.ok(t, f.bkit, "play", name, "--only", "api")
	api := "http://localhost:15672/api/"
	first := api + "permissions/kit-" + name + "/guest\n"
	if got := f.read(t, "home/curl.log"); got != first+api+"vhosts/kit-"+name+"\n"+first {
		t.Errorf("a new vhost took\n%s", got)
	}
	f.ok(t, f.bkit, "pause", name)
	f.remove(t, "home/curl.log")
	f.ok(t, f.bkit, "play", name, "--only", "api")
	if got := f.read(t, "home/curl.log"); got != first {
		t.Errorf("a known vhost took\n%s", got)
	}
	if f.exists("bin/rabbitmqctl.log") {
		t.Error("rabbitmqctl ran although the web interface answered")
	}
}

func TestPlayGoesOnWithoutRabbitMQsWebInterface(t *testing.T) {
	t.Parallel()
	name := wt + "noweb"
	f := services(t, map[string]int{name: idleSlot()})
	set, add := "set_permissions -p kit-"+name+" guest .* .* .*\n", "add_vhost kit-"+name+"\n"
	for _, want := range []string{set + add + set, set} {
		mustContain(t, f.ok(t, f.bkit, "play", name, "--only", "api"), "celery broker: vhost kit-"+name)
		if got := f.read(t, "bin/rabbitmqctl.log"); !strings.HasSuffix(got, want) || len(got) > len(set+add+set)+len(set) {
			t.Errorf("rabbitmqctl got\n%s", got)
		}
		f.ok(t, f.bkit, "pause", name)
	}
}

// refusingGit is a Git that removes no worktree while home/refuse exists.
func (f fixture) refusingGit(t *testing.T) {
	t.Helper()
	f.write(t, "bin/git", `#!/bin/sh
case "$*" in "worktree remove"*) [ -e "$HOME/refuse" ] && { echo "git says no" >&2; exit 128; };; esac
exec /usr/bin/git "$@"
`, 0o755)
	f.write(t, "home/refuse", "", 0o644)
}

func TestWashPutsTheFolderBackWhenGitRefuses(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "refused"
	dir := f.feature(t, name)
	f.land(t, name)
	f.refusingGit(t)
	r := f.run(t, f.bkit, "root", "wash", name, "--yes")
	if r.code != 1 || !strings.Contains(r.err, "git says no") {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	if got := f.git(t, dir, "status", "--porcelain"); got != "" || f.exists("root/."+name+".kit-washed") {
		t.Errorf("the folder is not as it was: %s", got)
	}
	f.remove(t, "home/refuse")
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
}

// A run that was killed can leave the folder where it waits to be deleted, with or without a new
// one in its place.
func TestWashDeletesWhatAnInterruptedOneLeft(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{true, false} {
		t.Run(map[bool]string{true: "moved", false: "beside"}[moved], func(t *testing.T) {
			t.Parallel()
			f := repo(t)
			// Without the folder, only Postgres can say that no database goes with it.
			f.postgres(t)
			name := wt + "left"
			dir := f.feature(t, name)
			f.land(t, name)
			bin := filepath.Join(f.dir, "root", "."+name+".kit-washed")
			if moved {
				f.set(t, name, "cleanup_pending = true")
				if err := os.Rename(dir, bin); err != nil {
					t.Fatal(err)
				}
			} else {
				f.mkdir(t, "root/."+name+".kit-washed/old")
			}
			if r := f.run(t, f.bkit, "root", "wash", name, "--yes"); r.code != 0 {
				t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
			}
			f.gone(t, name)
			if f.exists("root/." + name + ".kit-washed") {
				t.Error("the folder still waits to be deleted")
			}
		})
	}
}

// The slot stays until the files are gone, so that wash can be run again.
func TestWashSaysWhenFilesCannotBeDeleted(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "stuck"
	dir := f.feature(t, name)
	f.write(t, "root/"+name+"/pids", "", 0o644)
	f.land(t, name)
	f.mkdir(t, "root/"+name+"/node_modules/fast")
	f.write(t, "root/"+name+"/node_modules/fast/x", "", 0o644)
	stuck := filepath.Join("node_modules", "fast")
	if err := os.Chmod(filepath.Join(dir, stuck), 0o500); err != nil {
		t.Fatal(err)
	}
	bin := "root/." + name + ".kit-washed"
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(f.dir, bin, stuck), 0o700) })
	r := f.run(t, f.bkit, "root", "wash", name, "--yes")
	if r.code != 1 || !strings.Contains(r.err, "could not be deleted completely") {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	mustContain(t, f.read(t, "state/config.toml"), name)
	if err := os.Chmod(filepath.Join(f.dir, bin, stuck), 0o700); err != nil {
		t.Fatal(err)
	}
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
}

func TestWashLeavesGraphiteOutForABranchItDoesNotKnow(t *testing.T) {
	t.Parallel()
	f := repo(t)
	name := wt + "untracked"
	f.feature(t, name)
	f.land(t, name)
	f.write(t, "root/liftoff-app-master/.git/.graphite_repo_config", "{}", 0o644)
	f.write(t, "bin/gt", "#!/bin/sh\necho \"$*\" >> \"$HOME/gt.log\"\necho '{\"master\": {\"trunk\": true}}'\n", 0o755)
	f.ok(t, f.bkit, "wash", name, "--yes")
	f.gone(t, name)
	if got := f.read(t, "home/gt.log"); strings.Contains(got, "delete") {
		t.Errorf("gt got\n%s", got)
	}
}
