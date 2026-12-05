package cmd

import (
	"fmt"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/andreicstoica/kit/internal/liftoff"
	"github.com/andreicstoica/kit/internal/tui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var linksCmd = &cobra.Command{
	Use:     "links [name]",
	Aliases: []string{"ports", "urls"},
	Short:   "Show the URLs for a worktree",
	Long: "**links** prints the localhost URLs assigned to a worktree's port " +
		"slot. Pass a name, or run from inside a worktree, or pick one from " +
		"the list. Useful for pasting into Slack/Linear/notes without " +
		"recomputing `3000 + slot*10`.",
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: completeWorktreeNames,
	RunE:              runLinks,
}

func init() {
	rootCmd.AddCommand(linksCmd)
}

func runLinks(cmd *cobra.Command, args []string) error {
	layout := liftoff.DefaultLayout()
	name, err := resolveTarget(layout, args, "kit links — pick a kit")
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
		fmt.Println(tui.StyleWarn.Render(fmt.Sprintf("%s has no port slot — run `kit design` flow or `kit play` to allocate one.", name)))
		return nil
	}

	ports := liftoff.PortsForSlot(slot)

	emoji := liftoff.EmojiFor(name)
	if name == "master" {
		emoji = "🏠"
	}
	header := emoji + " " + name
	if slot > 0 {
		header += "  " + tui.StyleDim.Render(fmt.Sprintf("slot %d", slot))
	} else {
		header += "  " + tui.StyleDim.Render("slot 0 · master")
	}
	fmt.Println(tui.StyleHi.Render(header))

	rows := []struct {
		Svc  string
		URL  string
		Port int
		live bool
	}{
		{"app", urlFor(ports.App, ""), ports.App, liftoff.PortListening(ports.App)},
		{"admin", urlFor(ports.Admin, ""), ports.Admin, liftoff.PortListening(ports.Admin)},
		{"api", urlFor(ports.API, "/api"), ports.API, liftoff.PortListening(ports.API)},
		{"admin_be", urlFor(ports.AdminBE, "/api"), ports.AdminBE, liftoff.PortListening(ports.AdminBE)},
		{"mcp", urlFor(ports.MCP, ""), ports.MCP, liftoff.PortListening(ports.MCP)},
	}

	cellHdr := lipgloss.NewStyle().Bold(true).Foreground(tui.ColorAccent).Padding(0, 1)
	cellSvc := lipgloss.NewStyle().Padding(0, 1).Foreground(tui.ColorMuted)
	cellURLLive := lipgloss.NewStyle().Padding(0, 1).Foreground(tui.ColorOK).Bold(true)
	cellURLDead := lipgloss.NewStyle().Padding(0, 1).Foreground(tui.ColorDim)
	cellState := lipgloss.NewStyle().Padding(0, 1).Foreground(tui.ColorDim)

	tbl := table.New().
		Border(lipgloss.HiddenBorder()).
		BorderRow(false).
		BorderColumn(false).
		StyleFunc(func(r, c int) lipgloss.Style {
			if r == table.HeaderRow {
				return cellHdr
			}
			row := rows[r]
			live := row.live
			switch c {
			case 0:
				return cellSvc
			case 1:
				if live {
					return cellURLLive
				}
				return cellURLDead
			case 2:
				return cellState
			}
			return cellSvc
		}).
		Headers("SERVICE", "URL", "STATE")

	clickable := term.IsTerminal(int(os.Stdout.Fd()))
	for _, r := range rows {
		state := "stopped"
		if r.live {
			state = "● running"
		}
		url := r.URL
		if clickable && r.live {
			url = hyperlink(r.URL, r.URL)
		}
		tbl.Row(r.Svc, url, state)
	}

	fmt.Println(tbl.Render())
	if line := celeryBrokerLine(name, ports); line != "" {
		fmt.Println(tui.StyleDim.Render(line))
	}
	fmt.Println(tui.StyleDim.Render("logs: " + liftoff.RunDirPath(name)))
	fmt.Println(tui.StyleDim.Render("tip: " + strings.Join([]string{
		"kit play " + name,
		"kit pause " + name,
		"kit open " + name,
	}, " · ")))
	return nil
}

func hyperlink(url, text string) string {
	return "\x1b]8;;" + url + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

func urlFor(port int, suffix string) string {
	return fmt.Sprintf("http://localhost:%d%s", port, suffix)
}

// celeryBrokerLine names the broker the worktree's running backend services
// were launched with, or "" when none is running.
func celeryBrokerLine(name string, ports liftoff.Ports) string {
	for _, svc := range []liftoff.Service{liftoff.SvcCelery, liftoff.SvcAPI, liftoff.SvcAdminBE, liftoff.SvcMCP} {
		if !liftoff.IsServiceAlive(name, svc, ports) {
			continue
		}
		broker := liftoff.RecordedBroker(name, svc)
		if broker == "" {
			return "celery broker: not isolated by kit"
		}
		return "celery broker: vhost " + broker[strings.LastIndex(broker, "/")+1:]
	}
	return ""
}
