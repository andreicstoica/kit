package cmd

import (
	"fmt"
	"strings"
	"sync"

	"github.com/andreicstoica/kit/internal/liftoff"
	"github.com/andreicstoica/kit/internal/tui"
	"github.com/spf13/cobra"
)

var (
	restartOnly      []string
	restartKeepCache bool
)

var restartCmd = &cobra.Command{
	Use:     "restart [name]",
	Aliases: []string{"bounce"},
	Short:   "Stop then start a kit's services — handy when one hangs",
	Long: "**restart** stops and re-spawns a worktree's services. With no " +
		"`--only`, it restarts exactly the services currently running, so a " +
		"hung frontend can be bounced without touching the rest.\n\n" +
		"Before re-spawning a frontend, it clears that app's Vite cache " +
		"(`node_modules/.vite`) so a stale dep-optimizer cache can't survive " +
		"the bounce — the usual reason hot-module reload stays broken. Pass " +
		"`--keep-cache` for a plain bounce that leaves the cache in place.\n\n" +
		"Headless and scriptable — prints each service's status and the log " +
		"dir on exit.",
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: completeWorktreeNames,
	RunE: func(cmd *cobra.Command, args []string) error {
		layout := liftoff.DefaultLayout()
		name, err := resolveTarget(layout, args, "kit restart — pick a kit")
		if err != nil {
			return err
		}
		if name == "" {
			return nil
		}

		cfg, err := liftoff.LoadConfig()
		if err != nil {
			return err
		}
		slot, err := cfg.SlotFor(name)
		if err != nil {
			return err
		}
		path, err := layout.ResolveWorktreePath(name)
		if err != nil {
			return err
		}
		ports := liftoff.PortsForSlot(slot)

		only, err := parseServiceList(restartOnly)
		if err != nil {
			return err
		}
		svcs := restartTargets(name, ports, only)
		if len(svcs) == 0 {
			return fmt.Errorf("nothing running for %s — use `kit play %s`", name, name)
		}

		// Stop all services in parallel — each stop is independent.
		{
			var mu sync.Mutex
			var wg sync.WaitGroup
			var stuck []string
			snap := liftoff.SnapshotProcs(name, svcs)
			for _, svc := range svcs {
				svc := svc
				wg.Add(1)
				go func() {
					defer wg.Done()
					fmt.Printf("  stopping %s…\n", svc.Label())
					if err := snap.Stop(name, svc); err != nil {
						mu.Lock()
						fmt.Println(tui.StyleErr.Render("  ✗ " + err.Error()))
						stuck = append(stuck, svc.Label())
						mu.Unlock()
						return
					}
					if port := liftoff.ServicePort(svc, ports); port > 0 && liftoff.PortListening(port) {
						if err := liftoff.KillServiceListeners(name, svc, port); err != nil {
							mu.Lock()
							fmt.Println(tui.StyleErr.Render("  ✗ " + err.Error()))
							stuck = append(stuck, svc.Label())
							mu.Unlock()
						}
					}
				}()
			}
			wg.Wait()
			// Starting next to a survivor would leave two copies running, and
			// the new one would be skipped as "already running".
			if len(stuck) > 0 {
				return fmt.Errorf("old %s still running, so no service was started; check `ps` and stop it by hand",
					strings.Join(stuck, ", "))
			}
		}

		// Wipe the Vite dep-optimizer cache for any frontend being bounced —
		// the process is stopped now, so nothing's holding it. Skipped with
		// --keep-cache. node_modules is symlinked to master, so this clears a
		// cache shared by every worktree (see liftoff.ViteCacheDir).
		if !restartKeepCache {
			for _, svc := range svcs {
				cleared, err := liftoff.ClearViteCache(path, svc)
				if err != nil {
					fmt.Println(tui.StyleErr.Render("    clear " + svc.Label() + " vite cache: " + err.Error()))
				} else if cleared != "" {
					fmt.Println(tui.StyleDim.Render("  cleared " + svc.Label() + " vite cache"))
				}
			}
		}

		plan := liftoff.PlayPlan{
			Worktree:     name,
			WorktreePath: path,
			Slot:         slot,
			Ports:        ports,
			Services:     svcs,
		}
		failed := tui.PrintPlayUpdates(cmd.OutOrStdout(), layout.RunPlay(plan))
		fmt.Println(tui.StyleDim.Render("logs: " + liftoff.RunDirPath(name)))
		if failed {
			return fmt.Errorf("kit restart %s: a service failed to start", name)
		}
		return nil
	},
}

func init() {
	restartCmd.Flags().StringSliceVar(&restartOnly, "only", nil,
		"comma-separated services to restart (default: whatever's running)")
	restartCmd.Flags().BoolVar(&restartKeepCache, "keep-cache", false,
		"don't clear the frontend Vite cache before restarting (plain bounce)")
	rootCmd.AddCommand(restartCmd)
}

// restartTargets resolves which services to bounce: the explicit --only list,
// else everything currently alive. Celery pulls in beat (they're always paired).
func restartTargets(name string, ports liftoff.Ports, only []liftoff.Service) []liftoff.Service {
	want := map[liftoff.Service]bool{}
	if len(only) > 0 {
		for _, s := range only {
			want[s] = true
		}
	} else {
		for _, s := range liftoff.AliveServices(name, ports) {
			want[s] = true
		}
	}
	if want[liftoff.SvcCelery] || want[liftoff.SvcBeat] {
		want[liftoff.SvcCelery], want[liftoff.SvcBeat] = true, true
	}
	var out []liftoff.Service
	for _, s := range liftoff.AllServices {
		if want[s] {
			out = append(out, s)
		}
	}
	return out
}
