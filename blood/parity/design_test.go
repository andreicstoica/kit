package parity

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// repo adds a real master checkout with an origin, so that worktrees can be created. Its fake uv
// and gt note where they ran.
func repo(t *testing.T) fixture {
	t.Helper()
	f := services(t, map[string]int{wt + "old": 1})
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	if err := os.RemoveAll(filepath.Join(master, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"frontend/app/node_modules/x", "frontend/admin/node_modules", "frontend/env", "backend"} {
		if err := os.MkdirAll(filepath.Join(master, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := "root/liftoff-app-master/"
	f.write(t, m+".gitignore", ".env\n.env.local\nnode_modules\npids\nran\n", 0o644)
	f.write(t, m+"frontend/app/package.json", "{}\n", 0o644)
	f.write(t, m+"backend/requirements.txt", "", 0o644)
	f.write(t, m+".env", "ROOT_KEY=\"a b\"\r\n", 0o644)
	f.write(t, m+"backend/.env", "SECRET=1\nSQLALCHEMY_DATABASE_NAME=liftoff # main\nLAST=2", 0o644)
	f.write(t, m+"frontend/env/.env.local", "VITE=1\n", 0o644)
	f.git(t, master, "init", "-q", "-b", "master")
	f.git(t, master, "add", ".")
	f.git(t, master, "commit", "-qm", "one")
	f.git(t, f.dir, "clone", "-q", "--bare", master, "origin.git")
	f.git(t, master, "remote", "add", "origin", filepath.Join(f.dir, "origin.git"))
	f.write(t, "bin/gt", "#!/bin/sh\necho \"$@\" > ran\n", 0o755)
	f.write(t, "bin/uv", "#!/bin/sh\necho \"$@\" > ran\n", 0o755)
	return f
}

func (f fixture) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The object IDs in `git worktree list --porcelain`, which differ between fixtures.
var stampedHead = regexp.MustCompile(`HEAD [0-9a-f]{40}`)

var stamps = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+Z`)

// made describes everything a design leaves behind.
func (f fixture) made(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(f.dir, "root", name)
	var out strings.Builder
	for _, p := range []string{".env", "backend/.env", "frontend/env/.env.local", "frontend/admin/env/.env.local", "ran", "backend/ran"} {
		info, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			out.WriteString(p + ": none\n")
			continue
		}
		mode := ""
		if strings.Contains(p, "env") {
			mode = info.Mode().String()
		}
		out.WriteString(p + ": " + mode + "\n" + f.read(t, "root/"+name+"/"+p) + "\n")
	}
	for _, p := range []string{"frontend/app/node_modules", "frontend/admin/node_modules"} {
		link, _ := os.Readlink(filepath.Join(dir, p))
		out.WriteString(p + " -> " + link + "\n")
	}
	out.WriteString(f.git(t, dir, "status", "-sb"))
	// Go Kit reads the record back, which also proves that it can.
	out.WriteString(f.record(t, name))
	return strings.ReplaceAll(out.String(), f.dir, "DIR")
}

// record is a worktree's part of the config, without order, indentation and times.
func (f fixture) record(t *testing.T, name string) string {
	t.Helper()
	f.ok(t, f.kit, "slots")
	var lines []string
	in := false
	for _, l := range strings.Split(f.read(t, "state/config.toml"), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "[worktrees."+name+"]"
		} else if in && l != "" {
			lines = append(lines, stamps.ReplaceAllString(l, "TIME"))
		}
	}
	return steps(strings.Join(lines, "\n"))
}

var slotLine = regexp.MustCompile(`(?m)^slot = \d+`)

// anySlot hides the slot. Tests that run side by side see each other's ports as taken.
func anySlot(record string) string { return slotLine.ReplaceAllString(record, "slot = N") }

func TestDesignLeavesWhatGoLeaves(t *testing.T) {
	for _, flags := range [][]string{{"--db", "none", "--backend-deps"}, {"--db", "shared"}} {
		// One at a time: two that probe the same ports at once would skip a slot.
		t.Run(flags[1], func(t *testing.T) {
			name := wt + "new"
			var made, said [2]string
			for i := range 2 {
				f := repo(t)
				bin := []string{f.kit, f.bkit}[i]
				args := append([]string{"design", "Liftoff-" + name, "--non-interactive", "--json"}, flags...)
				r := f.run(t, bin, "root", args...)
				if r.code != 0 {
					t.Fatalf("%s: exit %d\n%s", filepath.Base(bin), r.code, r.out)
				}
				made[i] = f.made(t, name)
				var got map[string]any
				if err := json.Unmarshal([]byte(r.out), &got); err != nil {
					t.Fatalf("%v in %q", err, r.out)
				}
				// Only Go Kit offers this.
				delete(got, "checkout_backend")
				text, _ := json.Marshal(got)
				said[i] = strings.ReplaceAll(string(text), f.dir, "DIR")
			}
			if made[0] != made[1] {
				t.Errorf("left behind\nkit:\n%s\nbkit:\n%s", made[0], made[1])
			}
			if said[0] != said[1] {
				t.Errorf("printed\nkit:  %s\nbkit: %s", said[0], said[1])
			}
			mustContain(t, made[1], "slot = ")
		})
	}
}

func TestDesignRefusesTakenNames(t *testing.T) {
	f := repo(t)
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "branch", wt+"branch")
	if err := os.Mkdir(filepath.Join(f.dir, "root/liftoff-"+wt+"folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := f.read(t, "state/config.toml")
	for _, name := range []string{wt + "old", wt + "branch", wt + "folder", "master", "a_b"} {
		if r := f.run(t, f.bkit, "root", "design", name, "--non-interactive"); r.code == 0 {
			t.Errorf("created %s", name)
		}
	}
	f.ok(t, f.bkit, "design", wt+"free", "--dry-run")
	if f.read(t, "state/config.toml") != before {
		t.Error("the config changed")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "root", wt+"free")); err == nil {
		t.Error("a dry run created the worktree")
	}
}

// A failed setup deletes nothing. Go Kit's wash then removes what is left.
func TestDesignFailureStaysUntilWash(t *testing.T) {
	f := repo(t)
	name := wt + "broken"
	f.write(t, "bin/uv", "#!/bin/sh\necho 'no such package: zebra' >&2\nexit 3\n", 0o755)
	r := f.run(t, f.bkit, "root", "design", name, "--non-interactive", "--backend-deps", "--db", "shared")
	if r.code != 1 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	mustContain(t, f.record(t, name), "cleanup_pending = true")
	mustContain(t, f.read(t, "run/"+name+"/design.log"), "zebra")
	if _, err := os.Stat(filepath.Join(f.dir, "root", name, "backend")); err != nil {
		t.Fatal(err)
	}

	f.postgres(t)
	// The proxies keep its update check off the network.
	k := f
	k.bkit = f.kit
	k.env = append(k.env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1")
	s := k.open(t, "wash", name)
	s.wait("enter wash workspace")
	s.press("\r")
	folder := filepath.Join(f.dir, "root", name)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(folder); os.IsNotExist(err) && !strings.Contains(f.read(t, "state/config.toml"), "broken") {
			break
		}
	}
	if _, err := os.Stat(folder); err == nil || strings.Contains(f.read(t, "state/config.toml"), "broken") {
		t.Errorf("wash left the worktree behind:\n%q", s.text())
	}

	// Without a connection nothing has been created, so nothing is recorded either.
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "remote", "set-url", "origin", "/nowhere")
	if r := f.run(t, f.bkit, "root", "design", wt+"offline", "--non-interactive"); r.code != 1 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	if strings.Contains(f.read(t, "state/config.toml"), "offline") {
		t.Error("recorded a worktree that was never made")
	}
}

func TestDesignForm(t *testing.T) {
	f := repo(t)
	name := wt + "form"
	s := f.open(t)
	s.wait("what do you want to do?")
	s.press("7")
	s.wait("create a worktree")
	s.press(wt + "old")
	s.wait("is already a worktree")
	s.press(strings.Repeat("\x7f", 3) + "form\r")
	s.wait("is ready")
	s.press("p")
	s.wait("app frontend")
	s.press("\x1b")
	s.end(0)
	got := f.made(t, name)
	mustContain(t, got, "track --parent master")
	mustContain(t, got, "pip install")
	mustContain(t, got, "node_modules -> DIR/root/liftoff-app-master")
	mustContain(t, got, "slot = ")
}

// Leaving in the middle ends the running command and says what is left.
func TestStoppingDesign(t *testing.T) {
	f := repo(t)
	name := wt + "halt"
	f.write(t, "bin/uv", "#!/bin/sh\necho $$ > pids\necho resolving\nexec sleep 30\n", 0o755)
	s := f.open(t, "design", name)
	s.wait("create a worktree")
	s.press("\r")
	s.wait("resolving")
	began := time.Now()
	s.press("\x03")
	s.end(1)
	if time.Since(began) > 5*time.Second {
		t.Error("waited for the command instead of stopping it")
	}
	mustContain(t, s.text(), "kit wash "+name)
	mustContain(t, f.record(t, name), "cleanup_pending = true")
	if left := f.living(name); len(left) > 0 {
		t.Errorf("still running: %v", left)
	}
}
