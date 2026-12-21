package liftoff

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	configSchema   = 2
	configFileName = "config.toml"
	maxSlot        = 99
)

// Settings is the durable, user-facing config block. Each field maps to an
// existing env-var override; env wins at read time when set. Persisted by
// `kit setup` and editable by hand.
type Settings struct {
	Root                   string `toml:"root,omitempty"`
	MasterDir              string `toml:"master_dir,omitempty"`
	GtabDir                string `toml:"gtab_dir,omitempty"`
	MainBranch             string `toml:"main_branch,omitempty"`
	PyVenv                 string `toml:"py_venv,omitempty"`
	CeleryConcurrency      int    `toml:"celery_concurrency,omitempty"`
	CeleryMaxTasksPerChild int    `toml:"celery_max_tasks_per_child,omitempty"`
	Editor                 string `toml:"editor,omitempty"`
	LiftoffRepo            string `toml:"liftoff_repo,omitempty"`
	HerdrSession           string `toml:"herdr_session,omitempty"`
	HerdrLayout            string `toml:"herdr_layout,omitempty"`
	WorkspaceBackend       string `toml:"workspace_backend,omitempty"`
	WorkspaceLayout        string `toml:"workspace_layout,omitempty"`
	RexMasterSession       string `toml:"rex_master_session_id,omitempty"`
	RexMasterShellWindow   string `toml:"rex_master_shell_window_id,omitempty"`
}

// CleanupIntent keeps retry behavior within the user's original cleanup choices.
type CleanupIntent struct {
	DropDB     bool `toml:"drop_db"`
	RemoveGtab bool `toml:"remove_gtab"`
}

// WorktreeMeta is the persisted record for one worktree in config.toml.
type WorktreeMeta struct {
	Slot                 int                   `toml:"slot"`
	Created              time.Time             `toml:"created"`
	LastUsed             time.Time             `toml:"last_used"`
	Branch               string                `toml:"branch,omitempty"`        // actual git branch (may differ from key)
	Path                 string                `toml:"path,omitempty"`          // worktree path (for adoption troubleshooting)
	Adopted              bool                  `toml:"adopted,omitempty"`       // true when added via kit adopt (vs kit design)
	DatabaseName         string                `toml:"database_name,omitempty"` // exact Kit-owned DB; retained during partial cleanup
	DatabaseDeferred     bool                  `toml:"database_deferred,omitempty"`
	DatabaseIdentity     *DatabaseIdentity     `toml:"database_identity,omitempty"`
	DatabaseCreateIntent *DatabaseCreateIntent `toml:"database_create_intent,omitempty"`
	HerdrSpace           string                `toml:"space,omitempty"` // durable Herdr workspace label
	HerdrID              string                `toml:"herdr_workspace_id,omitempty"`
	HerdrLayout          string                `toml:"layout,omitempty"`
	RexID                string                `toml:"rex_session_id,omitempty"`
	RexLayout            string                `toml:"rex_layout,omitempty"`
	RexShellWindow       string                `toml:"rex_shell_window_id,omitempty"`
	LastOpened           time.Time             `toml:"last_opened,omitempty"`
	PreferredAgents      []string              `toml:"preferred_agents,omitempty"`
	Cleanup              *CleanupIntent        `toml:"cleanup,omitempty"`
	CleanupPending       bool                  `toml:"cleanup_pending,omitempty"`
	Parked               bool                  `toml:"parked,omitempty"`
}

// HerdrLayout describes the tabs Kit materializes inside a Herdr workspace.
// Tab names are intentionally user-facing; Kit owns the commands each
// built-in tab runs.
type WorkspaceLayout struct {
	Tabs []string `toml:"tabs"`
}

// HerdrLayout is retained for existing configuration and callers.
type HerdrLayout = WorkspaceLayout

// Config is the on-disk shape of ~/.config/kit/config.toml.
type Config struct {
	Schema    int                     `toml:"schema"`
	Settings  Settings                `toml:"settings,omitempty"`
	Worktrees map[string]WorktreeMeta `toml:"worktrees,omitempty"`
	Layouts   map[string]HerdrLayout  `toml:"layouts,omitempty"`
}

// State is the legacy name for Config; kept as a type alias so callers
// don't have to change in lockstep. Prefer Config in new code.
type State = Config

// IsMaster reports whether name is the master worktree, which rides slot 0
// by convention and never needs adoption.
func IsMaster(name string) bool { return name == "master" }

// SlotFor returns name's port slot. Master rides slot 0; a feature worktree
// without an allocated slot is an error, because slot 0 is master's band and
// probing it would target master's services.
func (c *Config) SlotFor(name string) (int, error) {
	if IsMaster(name) {
		return 0, nil
	}
	if c != nil {
		if meta, ok := c.Worktrees[name]; ok && meta.Slot > 0 {
			return meta.Slot, nil
		}
	}
	return 0, fmt.Errorf("%s has no slot — run `kit play %s` first", name, name)
}

// ConfigPath returns ~/.config/kit/config.toml (honoring KIT_STATE_DIR).
func ConfigPath() string {
	return filepath.Join(configDir(), configFileName)
}

func configDir() string {
	if v := os.Getenv("KIT_STATE_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "kit")
}

// LoadConfig reads config.toml. Missing file returns an empty Config.
func LoadConfig() (*Config, error) {
	c := &Config{Schema: configSchema, Worktrees: map[string]WorktreeMeta{}, Layouts: map[string]HerdrLayout{}}
	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return nil, err
	}
	if _, err := toml.Decode(string(data), c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ConfigPath(), err)
	}
	if c.Worktrees == nil {
		c.Worktrees = map[string]WorktreeMeta{}
	}
	if c.Layouts == nil {
		c.Layouts = map[string]HerdrLayout{}
	}
	if c.Schema == 0 {
		c.Schema = configSchema
	}
	return c, nil
}

// Save writes config.toml atomically.
func (c *Config) Save() error {
	path := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if c.Schema == 0 {
		c.Schema = configSchema
	}
	enc := toml.NewEncoder(f)
	if err := enc.Encode(c); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// lockTimeout bounds the wait for the lock so a crashed holder surfaces as an
// error rather than a hang.
const lockTimeout = 5 * time.Second

// WithConfigLock serializes a config read-modify-write across concurrent kit
// processes via an exclusive flock on config.lock (a dedicated file, so Save's
// rename can't swap the locked inode). Loads, runs mutate, saves under the lock.
//
// Non-reentrant: mutate must not call WithConfigLock again (flock would
// deadlock). Keep slow side effects out of mutate.
func WithConfigLock(mutate func(*Config) error) error {
	dir := configDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lockPath := filepath.Join(dir, "config.lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	fd := int(f.Fd())
	deadline := time.Now().Add(lockTimeout)
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("lock %s: %w", lockPath, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("config busy: timed out acquiring %s", lockPath)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)

	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	if err := mutate(cfg); err != nil {
		return err
	}
	return cfg.Save()
}

// AllocateSlot picks the lowest unused slot ≥ 1 and persists it.
// portsFree is called per candidate slot to verify all ports in the band are
// bindable; pass nil to skip the check (tests).
func (c *Config) AllocateSlot(name string, portsFree func(slot int) bool) (int, error) {
	if existing, ok := c.Worktrees[name]; ok && existing.Slot > 0 {
		return existing.Slot, nil
	}
	used := map[int]bool{0: true}
	for _, m := range c.Worktrees {
		if m.Slot > 0 {
			used[m.Slot] = true
		}
	}
	for slot := 1; slot <= maxSlot; slot++ {
		if used[slot] {
			continue
		}
		if portsFree != nil && !portsFree(slot) {
			continue
		}
		now := time.Now().UTC()
		existing := c.Worktrees[name]
		existing.Slot = slot
		if existing.Created.IsZero() {
			existing.Created = now
		}
		existing.LastUsed = now
		c.Worktrees[name] = existing
		return slot, nil
	}
	return 0, fmt.Errorf("no free slot ≤ %d (you have a lot of worktrees!)", maxSlot)
}

// FreeSlot removes a worktree's record. Idempotent.
func (c *Config) FreeSlot(name string) {
	delete(c.Worktrees, name)
}

// TouchLastUsed updates the LastUsed timestamp for a worktree.
// No-op if the worktree is absent.
func (c *Config) TouchLastUsed(name string) {
	m, ok := c.Worktrees[name]
	if !ok {
		return
	}
	m.LastUsed = time.Now().UTC()
	c.Worktrees[name] = m
}

// SortedNames returns worktree names sorted by LastUsed descending,
// then by Slot ascending as a tiebreaker.
func (c *Config) SortedNames() []string {
	names := make([]string, 0, len(c.Worktrees))
	for n := range c.Worktrees {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		mi, mj := c.Worktrees[names[i]], c.Worktrees[names[j]]
		if !mi.LastUsed.Equal(mj.LastUsed) {
			return mi.LastUsed.After(mj.LastUsed)
		}
		return mi.Slot < mj.Slot
	})
	return names
}
