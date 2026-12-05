package liftoff

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func setStateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("KIT_STATE_DIR", dir)
	return dir
}

func TestWithConfigLock_ConcurrentAllocateDistinctSlots(t *testing.T) {
	setStateDir(t)
	const n = 16
	slots := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("wt-%d", i)
			err := WithConfigLock(func(c *Config) error {
				s, err := c.AllocateSlot(name, nil) // nil portsFree: skip OS probe in tests
				if err != nil {
					return err
				}
				slots[i] = s
				return nil
			})
			if err != nil {
				t.Errorf("WithConfigLock[%d] = %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	// Every goroutine must get a distinct slot — no collision under contention.
	seen := map[int]bool{}
	for i, s := range slots {
		if s == 0 {
			t.Errorf("wt-%d got slot 0", i)
		}
		if seen[s] {
			t.Errorf("slot %d allocated twice", s)
		}
		seen[s] = true
	}

	// And the persisted file must contain all n entries (no lost writes).
	c, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Worktrees) != n {
		t.Errorf("persisted worktrees = %d, want %d", len(c.Worktrees), n)
	}
}

func TestLoadState_Empty(t *testing.T) {
	setStateDir(t)
	s, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if s.Schema != configSchema {
		t.Errorf("Schema = %d, want %d", s.Schema, configSchema)
	}
	if len(s.Worktrees) != 0 {
		t.Errorf("expected empty worktrees, got %d", len(s.Worktrees))
	}
}

func TestState_RoundTrip(t *testing.T) {
	dir := setStateDir(t)
	s, _ := LoadConfig()
	now := time.Now().UTC().Truncate(time.Second)
	s.Worktrees["voice-agent"] = WorktreeMeta{Slot: 1, Created: now, LastUsed: now}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.toml")); err != nil {
		t.Fatalf("config.toml not written: %v", err)
	}
	s2, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Worktrees["voice-agent"]
	if !ok {
		t.Fatal("worktree missing after reload")
	}
	if got.Slot != 1 {
		t.Errorf("Slot = %d, want 1", got.Slot)
	}
	if !got.Created.Equal(now) {
		t.Errorf("Created mismatch: %v vs %v", got.Created, now)
	}
}

func TestState_AllocateSlot_Sequential(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	a, err := s.AllocateSlot("a", nil)
	if err != nil || a != 1 {
		t.Errorf("first alloc = %d, %v; want 1, nil", a, err)
	}
	b, err := s.AllocateSlot("b", nil)
	if err != nil || b != 2 {
		t.Errorf("second alloc = %d, %v; want 2, nil", b, err)
	}
	c, err := s.AllocateSlot("c", nil)
	if err != nil || c != 3 {
		t.Errorf("third alloc = %d, %v; want 3, nil", c, err)
	}
}

func TestState_AllocateSlot_FillGap(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	_, _ = s.AllocateSlot("a", nil)
	_, _ = s.AllocateSlot("b", nil)
	_, _ = s.AllocateSlot("c", nil)
	s.FreeSlot("b")
	got, err := s.AllocateSlot("d", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Errorf("after freeing slot 2, expected reuse, got %d", got)
	}
}

func TestState_AllocateSlot_Idempotent(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	a, _ := s.AllocateSlot("voice-agent", nil)
	again, err := s.AllocateSlot("voice-agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	if again != a {
		t.Errorf("re-alloc returned %d, want stable %d", again, a)
	}
}

func TestState_AllocateSlot_PortsFreeBumps(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	// Slot 1 reports busy; slot 2 free.
	got, err := s.AllocateSlot("a", func(slot int) bool { return slot >= 2 })
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Errorf("expected bump to 2, got %d", got)
	}
}

func TestState_TouchLastUsed(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Worktrees["a"] = WorktreeMeta{Slot: 1, LastUsed: old}
	s.TouchLastUsed("a")
	if got := s.Worktrees["a"]; !got.LastUsed.After(old) || got.Slot != 1 {
		t.Errorf("after touch = %+v, want same slot and LastUsed after %v", got, old)
	}
}

func TestState_TouchLastUsed_Missing(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	s.TouchLastUsed("nope")
	if _, ok := s.Worktrees["nope"]; ok {
		t.Error("touching an unknown worktree created a record")
	}
}

func TestConfig_Schema2_NewFieldsRoundTrip(t *testing.T) {
	setStateDir(t)
	c, _ := LoadConfig()
	c.Worktrees["beta"] = WorktreeMeta{
		Slot:           3,
		Branch:         "acs/beta-cleanup",
		Path:           "/Users/acs/liftoff/beta",
		Adopted:        true,
		CleanupPending: true,
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	c2, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	m := c2.Worktrees["beta"]
	if m.Branch != "acs/beta-cleanup" || m.Path == "" || !m.Adopted || !m.CleanupPending {
		t.Fatalf("schema-2 fields not preserved: %+v", m)
	}
	if c2.Schema != 2 {
		t.Fatalf("schema not bumped to 2: %d", c2.Schema)
	}
}

func TestConfig_SettingsRoundTrip(t *testing.T) {
	setStateDir(t)
	c, _ := LoadConfig()
	c.Settings.Root = "/Users/acs/liftoff"
	c.Settings.Editor = "zed"
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	c2, _ := LoadConfig()
	if c2.Settings.Root != "/Users/acs/liftoff" || c2.Settings.Editor != "zed" {
		t.Fatalf("settings not preserved: %+v", c2.Settings)
	}
}

func TestState_SortedNames_RecencyFirst(t *testing.T) {
	setStateDir(t)
	s, _ := LoadConfig()
	now := time.Now().UTC()
	s.Worktrees["old"] = WorktreeMeta{Slot: 1, LastUsed: now.Add(-2 * time.Hour)}
	s.Worktrees["new"] = WorktreeMeta{Slot: 2, LastUsed: now}
	s.Worktrees["mid"] = WorktreeMeta{Slot: 3, LastUsed: now.Add(-1 * time.Hour)}
	got := s.SortedNames()
	want := []string{"new", "mid", "old"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, n := range want {
		if got[i] != n {
			t.Errorf("[%d] = %s, want %s", i, got[i], n)
		}
	}
}

func TestDressSlotStepRecordsCreatedAndSkipsTakenSlots(t *testing.T) {
	setStateDir(t)
	if err := WithConfigLock(func(c *Config) error {
		c.Worktrees["taken"] = WorktreeMeta{Slot: 1}
		c.Worktrees["fresh"] = WorktreeMeta{DatabaseName: "liftoff_fresh"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var slot int
	for _, s := range (Layout{}).planSteps(DressPlan{Name: "fresh"}, &slot) {
		if s.kind == "slot" {
			if err := s.run(func(string) {}); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	meta := cfg.Worktrees["fresh"]
	if slot < 2 || meta.Slot != slot || meta.Created.IsZero() || meta.DatabaseName != "liftoff_fresh" {
		t.Fatalf("slot=%d meta=%+v; want slot>=2, Created set, DatabaseName kept", slot, meta)
	}
}

func TestPyVenvPrecedence(t *testing.T) {
	setStateDir(t)
	t.Setenv("KIT_PY_VENV", "")
	if err := WithConfigLock(func(c *Config) error {
		c.Settings.PyVenv = "/opt/venvs/liftoff"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := pyVenv(); got != "/opt/venvs/liftoff" {
		t.Fatalf("pyVenv with py_venv setting = %q", got)
	}
	t.Setenv("KIT_PY_VENV", "/env/wins")
	if got := pyVenv(); got != "/env/wins" {
		t.Fatalf("pyVenv with KIT_PY_VENV = %q", got)
	}
	if got := venvBin("python"); got != "python" {
		t.Fatalf("venvBin without the binary = %q, want PATH fallback", got)
	}
}
