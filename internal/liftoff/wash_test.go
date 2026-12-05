package liftoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWashRemoval_IsIdempotent(t *testing.T) {
	l := newMasterRepo(t)
	path := addWorktree(t, l, "gone")
	if err := l.RemoveWorktree(path, nil); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteBranch("gone", nil); err != nil {
		t.Fatal(err)
	}
	if err := l.RemoveWorktree(path, nil); err != nil {
		t.Errorf("retry removing absent worktree: %v", err)
	}
	if err := l.DeleteBranch("gone", nil); err != nil {
		t.Errorf("retry deleting absent branch: %v", err)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep.txt"), []byte("unregistered data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.RemoveWorktree(path, nil); err == nil {
		t.Error("unregistered existing folder must report an error")
	}
	if _, err := os.Stat(filepath.Join(path, "keep.txt")); err != nil {
		t.Fatalf("unregistered folder was removed: %v", err)
	}
}

func TestMarkCleanupPending_RecordsUnadoptedWorktree(t *testing.T) {
	setStateDir(t)
	p := WashPlan{Name: "unadopted", Branch: "feature/work", WorktreePath: "/tmp/work"}
	if err := markCleanupPending(p); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := cfg.Worktrees[p.Name]
	if !ok || !meta.CleanupPending || meta.Path != p.WorktreePath || meta.Branch != p.Branch {
		t.Fatalf("cleanup intent = %+v, exists=%v; want durable retry record", meta, ok)
	}
}

func TestRunWash_RejectsChangedCandidate(t *testing.T) {
	for _, change := range []string{"commit", "untracked"} {
		t.Run(change, func(t *testing.T) {
			l := newMasterRepo(t)
			setStateDir(t)
			t.Setenv("KIT_RUN_DIR", t.TempDir())
			path := addWorktree(t, l, "changed")
			head := runGit(t, path, "rev-parse", "HEAD")
			writeFile(t, path, "new.txt", "new work after selection")
			if change == "commit" {
				runGit(t, path, "add", ".")
				runGit(t, path, "commit", "-m", "new work")
			}
			if err := l.RunWashBlocking(WashPlan{Name: "changed", Branch: "changed", WorktreePath: path, ExpectedHead: head, RequireClean: true}); err == nil {
				t.Fatal("wash accepted a changed cleanup candidate")
			}
			if _, err := os.Stat(filepath.Join(path, "new.txt")); err != nil {
				t.Fatalf("new local work was removed: %v", err)
			}
			runGit(t, l.Master, "rev-parse", "changed")
		})
	}
}

func TestRunWash_RequiresScannedHead(t *testing.T) {
	l := newMasterRepo(t)
	setStateDir(t)
	t.Setenv("KIT_RUN_DIR", t.TempDir())
	path := addWorktree(t, l, "unscanned")
	if err := l.RunWashBlocking(WashPlan{Name: "unscanned", Branch: "unscanned", WorktreePath: path}); err == nil {
		t.Fatal("wash ran without a scanned HEAD")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("unscanned worktree was removed: %v", err)
	}
}

// A detached checkout has no branch of its own. Wash must not fall back to
// deleting a branch that happens to share the folder name.
func TestRunWash_DetachedCheckoutKeepsSameNamedBranch(t *testing.T) {
	l := newMasterRepo(t)
	setStateDir(t)
	t.Setenv("KIT_RUN_DIR", t.TempDir())
	path := addWorktree(t, l, "detached")
	writeFile(t, path, "branch-only.txt", "work that lives only on the branch")
	runGit(t, path, "add", ".")
	runGit(t, path, "commit", "-m", "branch work")
	branchTip := runGit(t, path, "rev-parse", "HEAD")
	runGit(t, path, "checkout", "--detach", "master")
	head := runGit(t, path, "rev-parse", "HEAD")

	if err := l.RunWashBlocking(WashPlan{Name: "detached", WorktreePath: path, ExpectedHead: head, RequireClean: true}); err != nil {
		t.Fatalf("wash of detached checkout: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("detached checkout not removed: %v", err)
	}
	if got := runGit(t, l.Master, "rev-parse", "refs/heads/detached"); got != branchTip {
		t.Fatalf("same-named branch moved or deleted: %q, want %q", got, branchTip)
	}
}

// With the checkout folder already gone, the branch tip must still match the
// scan before wash force-deletes the branch.
func TestRunWash_MissingCheckoutRejectsMovedBranch(t *testing.T) {
	l := newMasterRepo(t)
	setStateDir(t)
	t.Setenv("KIT_RUN_DIR", t.TempDir())
	path := addWorktree(t, l, "moved")
	scanned := runGit(t, path, "rev-parse", "HEAD")
	writeFile(t, path, "later.txt", "committed after the scan")
	runGit(t, path, "add", ".")
	runGit(t, path, "commit", "-m", "later work")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := l.RunWashBlocking(WashPlan{Name: "moved", Branch: "moved", WorktreePath: path, ExpectedHead: scanned}); err == nil {
		t.Fatal("wash accepted a branch that moved after the scan")
	}
	runGit(t, l.Master, "rev-parse", "refs/heads/moved")
}

func TestRunWash_MissingCheckoutWithUnmovedBranchCompletes(t *testing.T) {
	l := newMasterRepo(t)
	setStateDir(t)
	t.Setenv("KIT_RUN_DIR", t.TempDir())
	path := addWorktree(t, l, "vanished")
	plan := scanned(t, l, WashPlan{Name: "vanished", Branch: "vanished", WorktreePath: path})
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := l.RunWashBlocking(plan); err != nil {
		t.Fatalf("wash of a vanished checkout: %v", err)
	}
	if out, err := exec.Command("git", "-C", l.Master, "rev-parse", "--verify", "--quiet", "refs/heads/vanished").Output(); err == nil {
		t.Fatalf("branch survived wash: %s", out)
	}
}
