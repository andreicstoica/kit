package liftoff

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"
)

// WashPlan captures choices for a `kit wash` run. ExpectedHead and
// RequireClean come from the scan the user confirmed; RunWash refuses to
// delete anything if the checkout or branch moved since then.
type WashPlan struct {
	Name         string
	Branch       string // actual git branch, may differ from Name; empty for a detached checkout
	WorktreePath string // resolved (could be clean ~/liftoff/<name> or legacy ~/liftoff/liftoff-<name>)
	DropDB       bool
	RemoveGtab   bool
	ExpectedHead string
	RequireClean bool
}

// verifyWashTarget confirms the checkout and branch still match the scan.
// A detached checkout has no branch, so its HEAD must still be detached.
// When the checkout folder is already gone, the branch tip stands in for
// HEAD, because deleting the branch is the step that can still lose commits.
func (l Layout) verifyWashTarget(p WashPlan) error {
	changed := errors.New("worktree changed since selection; scan again before cleanup")
	if p.ExpectedHead == "" {
		return errors.New("wash plan has no scanned HEAD; scan again before cleanup")
	}
	if !dirExists(p.WorktreePath) {
		if p.Branch == "" {
			return nil
		}
		tip, err := Run(l.Master, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Branch)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil // branch already gone
		}
		if err != nil {
			return err
		}
		if tip != p.ExpectedHead {
			return changed
		}
		return nil
	}
	head, err := Run(p.WorktreePath, "git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	branch, err := Run(p.WorktreePath, "git", "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		branch = ""
	}
	if head != p.ExpectedHead || branch != p.Branch || (p.RequireClean && IsDirty(p.WorktreePath)) {
		return changed
	}
	// Check ownership before markCleanupPending records the plan's branch:
	// after that, the record would vouch for the plan that wrote it.
	return l.verifyWorktreeOwnership(p.WorktreePath, p.Name)
}

type washStep struct {
	title string
	skip  bool
	run   func(emit func(string)) error
}

type washPhase struct {
	steps    []washStep
	parallel bool
	// stop ends the run before later phases when a step fails. Service, run
	// state, and worktree removal are safety stops: a worktree that could not
	// be removed must keep its database and config record.
	stop bool
}

// RunWash executes removal: record intent → stop services → run state → Herdr
// → worktree → branch → DB → gtab → free slot. A worktree wash is an explicit
// deletion, so its paired Herdr workspace is removed too. Failed cleanup keeps
// the config record marked for retry instead of freeing it prematurely.
func (l Layout) RunWash(p WashPlan) <-chan StepUpdate {
	ch := make(chan StepUpdate, 32)
	go func() {
		defer close(ch)
		if err := WithWorkspaceLock(databaseLockNamespace+p.Name, func() error {
			l.runWash(p, ch)
			return nil
		}); err != nil {
			ch <- StepUpdate{Title: "lock workspace database", Status: StepFailed, Err: err}
		}
	}()
	return ch
}

func (l Layout) runWash(p WashPlan, ch chan<- StepUpdate) {
	dbName := DBName(p.Name)
	// washDB/skipDB are resolved before any destructive step runs (see
	// the first step): a disputed database must block the worktree
	// removal, not surface after it. The env proof is read while the
	// checkout still exists.
	var washDB string
	var skipDB bool
	var stateMu sync.Mutex
	failed := false
	markFailed := func() { stateMu.Lock(); failed = true; stateMu.Unlock() }

	phases := []washPhase{
		{
			stop: true,
			steps: []washStep{
				{
					title: "stop running services",
					run: func(emit func(string)) error {
						cfg, err := LoadConfig()
						if err != nil {
							return err
						}
						if cfg.Worktrees[p.Name].DatabaseCreateIntent != nil {
							return uncertainDatabaseCreation(p.Name)
						}
						if err := l.verifyWashTarget(p); err != nil {
							return err
						}
						if err := markCleanupPending(p); err != nil {
							return err
						}
						if p.DropDB {
							db, skip, err := resolveCleanupDB(p.Name, p.WorktreePath)
							if err != nil {
								return err
							}
							washDB, skipDB = db, skip
						}
						st, _ := LoadConfig()
						var slot int
						if st != nil {
							if meta, ok := st.Worktrees[p.Name]; ok {
								slot = meta.Slot
							}
						}
						ports := PortsForSlot(slot)
						var alive []Service
						for _, svc := range AllServices {
							if StatusOf(p.Name, svc, ports).Alive {
								alive = append(alive, svc)
							}
						}
						if len(alive) == 0 {
							emit("nothing running")
							return nil
						}
						var mu sync.Mutex
						var firstErr error
						var wg sync.WaitGroup
						snap := SnapshotProcs(p.Name, alive)
						for _, svc := range alive {
							wg.Add(1)
							go func() {
								defer wg.Done()
								err := snap.Stop(p.Name, svc)
								mu.Lock()
								defer mu.Unlock()
								if err != nil && firstErr == nil {
									firstErr = err
								}
								emit("stopped " + svc.Label())
							}()
						}
						wg.Wait()
						return firstErr
					},
				},
				{
					title: "remove service run state",
					run:   func(emit func(string)) error { return RemoveRunDir(p.Name) },
				},
			},
		},
		{
			steps: []washStep{
				{
					title: "remove Herdr workspace",
					run: func(emit func(string)) error {
						// CloseManagedWorkspaces covers both backends from their
						// persisted mappings, so no backend switch strands a
						// workspace: a stale Herdr space is closed even when Rex
						// is selected, and vice versa.
						if !hasSavedManagedWorkspace(p.Name) {
							emit("no saved workspace; nothing to remove")
							return nil
						}
						if cfg, err := LoadConfig(); err == nil && !HerdrAvailable() {
							if m := cfg.Worktrees[p.Name]; m.HerdrID != "" || m.HerdrSpace != "" {
								emit("Herdr not installed; dropping its saved mapping")
							}
						}
						return CloseManagedWorkspaces(p.Name, p.WorktreePath)
					},
				},
			},
		},
		{
			stop: true,
			steps: []washStep{
				{
					title: "remove worktree " + p.WorktreePath,
					run: func(emit func(string)) error {
						if err := l.verifyWorktreeOwnership(p.WorktreePath, p.Name); err != nil {
							return err
						}
						return l.RemoveWorktree(p.WorktreePath, emit)
					},
				},
			},
		},
		{
			parallel: true,
			steps: []washStep{
				{
					title: "delete branch " + p.Branch,
					skip:  p.Branch == "",
					run:   func(emit func(string)) error { return l.DeleteBranch(p.Branch, emit) },
				},
				{
					title: "drop database " + dbName,
					skip:  !p.DropDB,
					run: func(emit func(string)) error {
						if skipDB {
							emit("no owned database to drop")
							return nil
						}
						return dropOwnedDatabase(p.Name, washDB, emit)
					},
				},
				{
					title: "remove gtab workspace",
					skip:  !p.RemoveGtab,
					run:   func(emit func(string)) error { return l.RemoveGtab(p.Name) },
				},
			},
		},
		{
			steps: []washStep{
				{
					title: "free port slot",
					run: func(emit func(string)) error {
						stateMu.Lock()
						incomplete := failed
						stateMu.Unlock()
						if incomplete {
							return errors.New("cleanup incomplete; keeping config for retry")
						}
						return WithConfigLock(func(c *Config) error {
							c.FreeSlot(p.Name)
							return nil
						})
					},
				},
			},
		},
	}

	index := 0
	runStep := func(i int, s washStep) bool {
		if s.skip {
			ch <- StepUpdate{Index: i, Title: s.title, Status: StepSkipped}
			return true
		}
		ch <- StepUpdate{Index: i, Title: s.title, Status: StepRunning}
		start := time.Now()
		err := s.run(func(line string) {
			ch <- StepUpdate{Index: i, Title: s.title, Status: StepRunning, Line: line}
		})
		if err != nil {
			ch <- StepUpdate{Index: i, Title: s.title, Status: StepFailed, Err: fmt.Errorf("%w", err), Elapsed: time.Since(start)}
			markFailed()
			return false
		}
		ch <- StepUpdate{Index: i, Title: s.title, Status: StepDone, Elapsed: time.Since(start)}
		return true
	}

	for _, phase := range phases {
		passed := true
		if phase.parallel {
			results := make([]bool, len(phase.steps))
			var wg sync.WaitGroup
			for j, s := range phase.steps {
				i := index
				index++
				wg.Add(1)
				go func(j, i int, s washStep) {
					defer wg.Done()
					results[j] = runStep(i, s)
				}(j, i, s)
			}
			wg.Wait()
			for _, ok := range results {
				passed = passed && ok
			}
		} else {
			for _, s := range phase.steps {
				i := index
				index++
				if !runStep(i, s) {
					passed = false
					break
				}
			}
		}
		if !passed && phase.stop {
			return
		}
	}
}

func (l Layout) RunWashBlocking(p WashPlan) error {
	var errs []error
	for update := range l.RunWash(p) {
		if update.Status == StepFailed && update.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", update.Title, update.Err))
		}
	}
	return errors.Join(errs...)
}

func markCleanupPending(p WashPlan) error {
	return WithConfigLock(func(c *Config) error {
		meta := c.Worktrees[p.Name]
		meta.CleanupPending = true
		meta.Cleanup = &CleanupIntent{DropDB: p.DropDB, RemoveGtab: p.RemoveGtab}
		if meta.Branch == "" {
			meta.Branch = p.Branch
		}
		if meta.Path == "" {
			meta.Path = p.WorktreePath
		}
		c.Worktrees[p.Name] = meta
		return nil
	})
}
