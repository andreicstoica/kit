package tui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

type mergedStage int

const (
	mergedStageSelect mergedStage = iota
	mergedStageConfirm
	mergedStageRun
	mergedStageDone
	mergedStageAborted
)

type mergedModel struct {
	layout     liftoff.Layout
	stage      mergedStage
	candidates []liftoff.MergedCandidate
	warnings   []string
	selected   map[int]bool
	cursor     int

	results    map[string]string // name -> status string
	spinner    spinner.Model
	help       help.Model
	failed     bool
	failureErr error

	width, height int
}

// newMergedModel constructs the merged-wash flow.
func newMergedModel(layout liftoff.Layout) (tea.Model, error) {
	scan, err := layout.ScanMergedWorktrees()
	if err != nil {
		return nil, err
	}
	if len(scan.Candidates) == 0 {
		if len(scan.Warnings) > 0 {
			return nil, fmt.Errorf("no old workspaces found (%s)", strings.Join(scan.Warnings, "; "))
		}
		return nil, errors.New("no old workspaces found")
	}
	sel := map[int]bool{}
	for i, c := range scan.Candidates {
		// Only a candidate with landed work and a clean checkout is safe to
		// wash by default; anything else needs an explicit selection.
		sel[i] = c.Safe()
	}
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)
	return &mergedModel{
		layout:     layout,
		stage:      mergedStageSelect,
		candidates: scan.Candidates,
		warnings:   scan.Warnings,
		selected:   sel,
		results:    map[string]string{},
		spinner:    sp,
		help:       NewHelp(),
	}, nil
}

func (m *mergedModel) Init() tea.Cmd { return tea.Batch(m.spinner.Tick, tea.RequestBackgroundColor) }

type mergedRunMsg struct {
	results map[string]string
	err     error
}

func (m *mergedModel) startRun() tea.Cmd {
	return func() tea.Msg {
		results := map[string]string{}
		var errs []error
		for i, c := range m.candidates {
			if !m.selected[i] {
				continue
			}
			err := mergedWashOne(m.layout, c)
			status := "removed"
			if err != nil {
				status = "failed: " + err.Error()
				errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			}
			results[c.Name] = status
		}
		return mergedRunMsg{results: results, err: errors.Join(errs...)}
	}
}

func mergedWashOne(layout liftoff.Layout, c liftoff.MergedCandidate) error {
	return layout.RunWashBlocking(liftoff.WashPlan{
		Name:         c.Name,
		Branch:       c.Branch,
		WorktreePath: c.Path,
		DropDB:       true,
		RemoveGtab:   true,
		ExpectedHead: c.Head,
		RequireClean: !c.Dirty,
	})
}

func (m *mergedModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		ApplyTheme(msg.IsDark(), &m.help)
		m.spinner.Style = lipgloss.NewStyle().Foreground(colorAccent)
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(msg.Width)
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.stage = mergedStageAborted
			return m, tea.Quit
		}
		if msg.String() == "?" {
			m.help.ShowAll = !m.help.ShowAll
		}
	case mergedRunMsg:
		m.results = msg.results
		m.failed = msg.err != nil
		m.failureErr = msg.err
		m.stage = mergedStageDone
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if m.stage == mergedStageRun {
			return m, cmd
		}
	}

	switch m.stage {
	case mergedStageSelect:
		return m.updateSelect(msg)
	case mergedStageConfirm:
		return m.updateConfirm(msg)
	case mergedStageDone, mergedStageAborted:
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.Code == tea.KeyEnter || k.Code == tea.KeyEsc || k.String() == "q" {
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m *mergedModel) updateSelect(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.candidates)-1 {
				m.cursor++
			}
		case "space", "tab":
			m.selected[m.cursor] = !m.selected[m.cursor]
		case "a":
			for i := range m.candidates {
				m.selected[i] = true
			}
		case "n":
			for i := range m.candidates {
				m.selected[i] = false
			}
		case "enter":
			anySelected := false
			for _, v := range m.selected {
				if v {
					anySelected = true
					break
				}
			}
			if anySelected {
				m.stage = mergedStageConfirm
			}
		case "esc":
			m.stage = mergedStageAborted
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m *mergedModel) updateConfirm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "y", "Y", "enter":
			m.stage = mergedStageRun
			return m, tea.Batch(m.spinner.Tick, m.startRun())
		case "n", "N", "esc":
			m.stage = mergedStageAborted
			return m, tea.Quit
		case "backspace":
			m.stage = mergedStageSelect
		}
	}
	return m, nil
}

func (m *mergedModel) View() tea.View {
	var body string
	switch m.stage {
	case mergedStageSelect:
		body = m.viewSelect()
	case mergedStageConfirm:
		body = m.viewConfirm()
	case mergedStageRun:
		body = StyleTitle.Render("kit wash --merged — running") + "\n\n  " + m.spinner.View() + " deleting selected workspaces…"
	case mergedStageDone:
		body = m.viewDone()
	case mergedStageAborted:
		return NewAltViewWithStatus(StyleWarn.Render("cancelled.\n"), idleStatus("kit wash", "cancelled"))
	}
	status := blockedStatus("kit wash", "merged")
	if m.stage == mergedStageRun {
		status = workingStatus("kit wash", "merged")
	} else if m.stage == mergedStageDone {
		status = doneStatus("kit wash", "merged")
		if m.failed {
			status = errorStatus("kit wash", "merged")
		}
	}
	return NewAltViewWithStatus(body+"\n"+renderHints(m.help, m.hints(), m.width), status)
}

// hints lists the keys the current stage handles.
func (m *mergedModel) hints() Hints {
	switch m.stage {
	case mergedStageSelect:
		return Hints{hint("↑/↓", "move"), hint("space", "choose"), hint("a", "all"), hint("n", "none"), hint("enter", "continue"), hint("esc", "cancel")}
	case mergedStageConfirm:
		return Hints{hint("enter/y", "delete selected"), hint("n/esc", "cancel"), hint("backspace", "back")}
	case mergedStageRun:
		return Hints{hint("ctrl+c", "quit")}
	case mergedStageDone:
		return exitHints()
	}
	return nil
}

func (m *mergedModel) viewSelect() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit wash --merged — pick old workspaces") + "\n\n")
	for _, warning := range m.warnings {
		b.WriteString(StyleWarn.Render("! "+warning) + "\n")
	}
	if len(m.warnings) > 0 {
		b.WriteString("\n")
	}
	for i, c := range m.candidates {
		cursor := "  "
		if i == m.cursor {
			cursor = "> "
		}
		box := "[ ]"
		if m.selected[i] {
			box = StyleOK.Render("[x]")
		}
		emoji := liftoff.EmojiFor(c.Name)
		if emoji != "" {
			emoji += " "
		}
		line := fmt.Sprintf("%s%s %s%s  %s", cursor, box, emoji, c.Name, StyleDim.Render("("+c.Reason+")"))
		for _, blocker := range c.Blockers() {
			line += "  " + StyleWarn.Render("● "+blocker)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func (m *mergedModel) viewConfirm() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit wash --merged — confirm") + "\n\n")
	count, dirtyCount := 0, 0
	for i, c := range m.candidates {
		if !m.selected[i] {
			continue
		}
		count++
		line := "  " + StyleErr.Render("✗") + " " + c.Name + StyleDim.Render(" — "+c.Reason)
		if c.Dirty {
			dirtyCount++
		}
		for _, blocker := range c.Blockers() {
			line += "  " + StyleWarn.Render("● "+blocker)
		}
		b.WriteString(line + "\n")
	}
	b.WriteString(fmt.Sprintf("\nDelete %d old workspace(s)? Kit will stop them, delete their folders, and remove their branches.\n", count))
	if dirtyCount > 0 {
		b.WriteString(StyleWarn.Render(fmt.Sprintf("⚠ %d of them have uncommitted changes that will be permanently lost.", dirtyCount)) + "\n")
	}
	return b.String()
}

func (m *mergedModel) viewDone() string {
	var b strings.Builder
	if m.failed {
		b.WriteString(StyleErr.Render("✗ kit wash --merged failed") + "\n\n")
	} else {
		b.WriteString(StyleOK.Render("✓ kit wash --merged complete") + "\n\n")
	}
	for name, status := range m.results {
		marker := StyleOK.Render(Glyph("done"))
		if strings.HasPrefix(status, "failed") {
			marker = StyleErr.Render(Glyph("failed"))
		}
		b.WriteString(fmt.Sprintf("  %s  %s — %s\n", marker, name, status))
	}
	return b.String()
}

// RunMergedWashTUI is the cobra entry point.
func RunMergedWashTUI(layout liftoff.Layout) error {
	m, err := newMergedModel(layout)
	if err != nil {
		return err
	}
	final, runErr := tea.NewProgram(m).Run()
	if runErr != nil {
		return runErr
	}
	if mm, ok := final.(*mergedModel); ok && mm.failed {
		return mm.failureErr
	}
	return nil
}
