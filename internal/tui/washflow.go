package tui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

// washItem is a list entry representing one removable worktree.
type washItem struct {
	name             string
	emoji            string
	path             string
	branch           string
	head             string
	dirty            bool
	aheadCount       int
	unpublishedCount int
	publicationKnown bool
	hasDB            bool
	hasGtab          bool
	rexOpen          bool // a Rex session for it is open, and wash will close it
	isLegacy         bool
	displayIdx       int // 1-based shortcut index
	displayTotal     int // number of items in the picker, for label width
}

func (w washItem) Title() string {
	t := w.name
	if w.emoji != "" {
		t = w.emoji + " " + t
	}
	t = shortcutTitle(t, w.displayIdx, w.displayTotal)
	if w.isLegacy {
		t += "  " + StyleDim.Render("(legacy)")
	}
	if w.dirty {
		t += "  " + StyleWarn.Render("● dirty")
	}
	return t
}
func (w washItem) Description() string {
	bits := []string{w.path}
	if w.branch != "" && w.branch != w.name {
		bits = append(bits, "branch="+w.branch)
	}
	tags := []string{}
	if w.hasDB {
		tags = append(tags, "db")
	}
	if w.hasGtab {
		tags = append(tags, "gtab")
	}
	if w.rexOpen {
		tags = append(tags, "rex session open")
	}
	if len(tags) > 0 {
		bits = append(bits, "["+strings.Join(tags, " ")+"]")
	}
	return StyleDim.Render(strings.Join(bits, "  ·  "))
}
func (w washItem) FilterValue() string { return w.name }
func (w washItem) shortcut() string    { return shortcutLabel(w.displayIdx, w.displayTotal) }

type washStage int

const (
	washStageSelect washStage = iota
	washStageConfirm
	washStageRunning
	washStageDone
	washStageAborted
)

type washModel struct {
	layout        liftoff.Layout
	stage         washStage
	list          list.Model
	shortcuts     pickerShortcuts
	selected      washItem
	dropDB        bool
	removeGtab    bool
	confirmCursor int
	confirmArmed  bool // second-confirm latch when the branch has unmerged work

	spinner      spinner.Model
	help         help.Model
	updates      <-chan liftoff.StepUpdate
	stepTitles   []string
	stepStatuses []liftoff.StepStatus
	failed       bool
	failureErr   error

	width, height int
}

// washScanWorkers bounds concurrent git scans when building the picker.
const washScanWorkers = 6

// NewWashModelFor builds the wash model. If preselected is non-empty and
// matches a worktree, the picker stage is skipped and the model jumps
// straight to the confirm screen for that worktree.
func NewWashModelFor(layout liftoff.Layout, preselected string) (tea.Model, error) {
	wts, err := layout.ListWorktrees()
	if err != nil {
		return nil, err
	}
	var candidates []liftoff.Worktree
	for _, wt := range wts {
		if !wt.IsMaster(layout) && !wt.Bare {
			candidates = append(candidates, wt)
		}
	}
	// A named workspace skips the picker, so scan only that one.
	if preselected != "" {
		var matched []liftoff.Worktree
		for _, wt := range candidates {
			if wt.Name() == preselected {
				matched = append(matched, wt)
				break
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("workspace %q has no removable worktree; use `kit reconcile` for pending cleanup", preselected)
		}
		candidates = matched
	}
	cfg, err := liftoff.LoadConfig()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(candidates))
	for _, wt := range candidates {
		if cfg.Worktrees[wt.Name()].DatabaseIdentity == nil {
			names = append(names, wt.Name())
		}
	}
	var hasDB map[string]bool
	var dbErr error
	var rexOpen map[string]bool
	var lookups sync.WaitGroup
	lookups.Add(2)
	go func() {
		defer lookups.Done()
		if len(names) > 0 && liftoff.HasPostgres() {
			hasDB, dbErr = liftoff.HasDBs(names)
		}
	}()
	go func() {
		defer lookups.Done()
		if backend, err := liftoff.WorkspaceBackend(); err == nil && backend == liftoff.BackendRex {
			rexOpen, _ = liftoff.RexOpenWorkspaces()
		}
	}()
	scanned := make([]washItem, len(candidates))
	sem := make(chan struct{}, washScanWorkers)
	var scan sync.WaitGroup
	for i, wt := range candidates {
		scan.Add(1)
		sem <- struct{}{}
		go func() {
			defer scan.Done()
			defer func() { <-sem }()
			name := wt.Name()
			ahead, _ := layout.AheadBehind(wt.Path)
			remoteCount, remoteErr := liftoff.Run(wt.Path, "git", "rev-list", "--count", "HEAD", "--not", "--remotes")
			unpublished, countErr := strconv.Atoi(strings.TrimSpace(remoteCount))
			scanned[i] = washItem{
				name:             name,
				emoji:            liftoff.EmojiFor(name),
				path:             wt.Path,
				branch:           wt.Branch,
				head:             wt.Head,
				dirty:            liftoff.IsDirty(wt.Path),
				aheadCount:       ahead,
				unpublishedCount: unpublished,
				publicationKnown: remoteErr == nil && countErr == nil,
				hasGtab:          layout.HasGtab(name),
				isLegacy:         wt.HasLegacyPrefix(),
				displayIdx:       i + 1,
			}
		}()
	}
	scan.Wait()
	lookups.Wait()
	if dbErr != nil {
		return nil, dbErr
	}
	for i := range scanned {
		scanned[i].hasDB = cfg.Worktrees[scanned[i].name].DatabaseIdentity != nil || hasDB[scanned[i].name]
		scanned[i].rexOpen = rexOpen[scanned[i].name]
		scanned[i].displayTotal = len(scanned)
	}
	items := make([]list.Item, 0, len(scanned))
	var preselectedItem *washItem
	for i := range scanned {
		items = append(items, scanned[i])
		if preselected != "" && scanned[i].name == preselected {
			pinned := scanned[i]
			preselectedItem = &pinned
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no removable workspaces found")
	}
	l := list.New(items, NewListDelegate(), 0, 0)
	StyleList(&l, "kit wash — pick a workspace to delete", true)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)

	m := &washModel{
		layout:     layout,
		stage:      washStageSelect,
		list:       l,
		dropDB:     true,
		removeGtab: true,
		spinner:    sp,
		help:       NewHelp(),
	}
	if preselectedItem != nil {
		m.selected = *preselectedItem
		if !preselectedItem.hasDB {
			m.dropDB = false
		}
		if !preselectedItem.hasGtab {
			m.removeGtab = false
		}
		m.stage = washStageConfirm
	}
	return m, nil
}

func (m *washModel) Init() tea.Cmd { return tea.Batch(m.spinner.Tick, tea.RequestBackgroundColor) }

func (m *washModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		ApplyTheme(msg.IsDark(), &m.help, &m.list)
		m.spinner.Style = lipgloss.NewStyle().Foreground(colorAccent)
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(msg.Width)
		m.list.SetSize(msg.Width, msg.Height-3)
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.stage = washStageAborted
			return m, tea.Quit
		}
		if msg.String() == "?" {
			m.help.ShowAll = !m.help.ShowAll
		}
	}
	switch m.stage {
	case washStageSelect:
		return m.updateSelect(msg)
	case washStageConfirm:
		return m.updateConfirm(msg)
	case washStageRunning:
		return m.updateRunning(msg)
	case washStageDone, washStageAborted:
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.Code == tea.KeyEnter || k.Code == tea.KeyEsc || k.String() == "q" {
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m *washModel) updateSelect(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if item, handled := m.shortcuts.update(k, &m.list); handled {
			if it, ok := item.(washItem); ok {
				m.pickWash(it)
			}
			return m, nil
		}
		if m.list.FilterState() != list.Filtering {
			switch k.String() {
			case "enter":
				if it, ok := m.list.SelectedItem().(washItem); ok {
					m.pickWash(it)
					return m, nil
				}
			case "esc":
				m.stage = washStageAborted
				return m, tea.Quit
			}
		}
	}
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m *washModel) pickWash(it washItem) {
	m.selected = it
	m.confirmArmed = false
	m.dropDB = it.hasDB
	m.removeGtab = it.hasGtab
	m.confirmCursor = 0
	m.stage = washStageConfirm
}

// needsDoubleConfirm reports whether wash would destroy work that isn't safely
// in origin/<main> — unmerged commits (aheadCount) or uncommitted changes.
func (m *washModel) needsDoubleConfirm() bool {
	return m.selected.aheadCount > 0 || m.selected.dirty || !m.selected.publicationKnown || m.selected.unpublishedCount > 0
}

func (m *washModel) updateConfirm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "up", "k":
			if m.confirmCursor > 0 {
				m.confirmCursor--
			}
		case "down", "j":
			if m.confirmCursor < m.visibleToggleCount()-1 {
				m.confirmCursor++
			}
		case "space", "tab":
			m.confirmArmed = false
			switch m.toggleAtCursor() {
			case "db":
				m.dropDB = !m.dropDB
			case "gtab":
				m.removeGtab = !m.removeGtab
			}
		case "enter":
			// Branches with unmerged/uncommitted work get force-deleted (git -D)
			// — require a second, deliberate enter before proceeding.
			if m.needsDoubleConfirm() && !m.confirmArmed {
				m.confirmArmed = true
				return m, nil
			}
			m.stage = washStageRunning
			plan := liftoff.WashPlan{
				Name:         m.selected.name,
				Branch:       m.selected.branch,
				WorktreePath: m.selected.path,
				DropDB:       m.dropDB,
				RemoveGtab:   m.removeGtab,
				ExpectedHead: m.selected.head,
				RequireClean: !m.selected.dirty,
			}
			m.stepTitles = nil
			m.stepStatuses = nil
			m.updates = m.layout.RunWash(plan)
			return m, tea.Batch(m.spinner.Tick, washNextUpdate(m.updates))
		case "esc":
			m.stage = washStageAborted
			return m, tea.Quit
		case "backspace":
			m.confirmArmed = false
			m.stage = washStageSelect
		}
	}
	return m, nil
}

type washStepMsg struct {
	upd liftoff.StepUpdate
	ok  bool
}

func washNextUpdate(ch <-chan liftoff.StepUpdate) tea.Cmd {
	return func() tea.Msg {
		u, ok := <-ch
		return washStepMsg{upd: u, ok: ok}
	}
}

func (m *washModel) updateRunning(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case washStepMsg:
		if !msg.ok {
			m.stage = washStageDone
			return m, nil
		}
		u := msg.upd
		if u.Index >= 0 {
			for len(m.stepStatuses) <= u.Index {
				m.stepStatuses = append(m.stepStatuses, liftoff.StepPending)
				m.stepTitles = append(m.stepTitles, u.Title)
			}
			if u.Title != "" {
				m.stepTitles[u.Index] = u.Title
			}
			m.stepStatuses[u.Index] = u.Status
			if u.Status == liftoff.StepFailed {
				m.failed = true
				m.failureErr = u.Err
			}
		}
		return m, washNextUpdate(m.updates)
	}
	return m, nil
}

func (m *washModel) View() tea.View {
	var body string
	switch m.stage {
	case washStageSelect:
		body = m.list.View()
	case washStageConfirm:
		body = m.viewConfirm()
	case washStageRunning:
		body = m.viewRunning()
	case washStageDone:
		body = m.viewDone()
	case washStageAborted:
		return NewAltViewWithStatus(StyleWarn.Render("cancelled.\n"), idleStatus("kit wash", "cancelled"))
	}
	status := blockedStatus("kit wash", m.selected.name)
	switch m.stage {
	case washStageRunning:
		status = workingStatus("kit wash", m.selected.name)
	case washStageDone:
		if m.failed {
			status = errorStatus("kit wash", m.selected.name)
		} else {
			status = doneStatus("kit wash", m.selected.name)
		}
	}
	return NewAltViewWithStatus(body+"\n"+renderHints(m.help, m.hints(), m.width), status)
}

// hints lists the keys the current stage handles.
func (m *washModel) hints() Hints {
	switch m.stage {
	case washStageConfirm:
		if m.confirmArmed {
			return Hints{hint("enter", "delete permanently"), hint("esc", "cancel")}
		}
		return Hints{hint("↑/↓", "move"), hint("space", "choose"), hint("enter", "wash workspace"), hint("backspace", "back"), hint("esc", "cancel")}
	case washStageRunning:
		return Hints{hint("ctrl+c", "quit")}
	case washStageDone:
		return exitHints()
	}
	return nil // the picker draws its own help
}

// visibleToggles returns the toggle ids ("db", "gtab") that should
// appear given the worktree's actual state.
func (m *washModel) visibleToggles() []string {
	var out []string
	if m.selected.hasDB {
		out = append(out, "db")
	}
	if m.selected.hasGtab {
		out = append(out, "gtab")
	}
	return out
}

func (m *washModel) visibleToggleCount() int { return len(m.visibleToggles()) }

func (m *washModel) toggleAtCursor() string {
	v := m.visibleToggles()
	if m.confirmCursor < 0 || m.confirmCursor >= len(v) {
		return ""
	}
	return v[m.confirmCursor]
}

func (m *washModel) viewConfirm() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit wash — "+m.selected.name) + "\n\n")
	b.WriteString("Workspace folder: " + m.selected.path + "\n")
	b.WriteString("Code branch:      " + m.selected.branch + "\n")
	if m.selected.dirty {
		b.WriteString(StyleWarn.Render("⚠ Unsaved local file changes will be lost.") + "\n")
	}
	if m.selected.aheadCount > 0 {
		b.WriteString(StyleWarn.Render(fmt.Sprintf("⚠ %d commit(s) are not on %s.",
			m.selected.aheadCount, m.layout.MainBranch)) + "\n")
	}
	if m.selected.publicationKnown {
		b.WriteString(fmt.Sprintf("%d commit(s) absent from cached remote refs.\n", m.selected.unpublishedCount))
	} else {
		b.WriteString("Remote publication status: unknown.\n")
	}
	b.WriteString("Cached refs can be stale. Fetch and verify pushed work before removing it.\n")
	b.WriteString("Remote branches are not deleted. The local checkout and branch are removed.\n")
	b.WriteString("\n")
	toggles := m.visibleToggles()
	if len(toggles) == 0 {
		b.WriteString(StyleDim.Render("Kit will remove the workspace folder, code branch, and paired Herdr space (when present).") + "\n")
	}
	for i, id := range toggles {
		cursor := "  "
		if m.confirmCursor == i {
			cursor = "> "
		}
		box := "[ ]"
		if (id == "db" && m.dropDB) || (id == "gtab" && m.removeGtab) {
			box = StyleOK.Render("[x]")
		}
		label := ""
		switch id {
		case "db":
			label = "Delete private database " + liftoff.DBName(m.selected.name)
		case "gtab":
			label = "Remove saved Ghostty workspace"
		}
		b.WriteString(cursor + box + " " + label + "\n")
	}
	b.WriteString("\n")
	if m.confirmArmed {
		b.WriteString(StyleWarn.Render("Press Enter again to permanently delete this workspace.") + "\n")
	}
	return b.String()
}

func (m *washModel) viewRunning() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit wash — "+m.selected.name) + "\n\n")
	for i, t := range m.stepTitles {
		var marker string
		switch m.stepStatuses[i] {
		case liftoff.StepRunning:
			marker = m.spinner.View()
		case liftoff.StepDone:
			marker = StyleOK.Render(Glyph("done"))
		case liftoff.StepSkipped:
			marker = StyleDim.Render(Glyph("skipped"))
		case liftoff.StepFailed:
			marker = StyleErr.Render(Glyph("failed"))
		default:
			marker = StyleDim.Render(Glyph("pending"))
		}
		b.WriteString(fmt.Sprintf("  %s  %s\n", marker, t))
	}
	if m.failed {
		b.WriteString("\n" + StyleErr.Render("failed: "+m.failureErr.Error()) + "\n")
	}
	return b.String()
}

func (m *washModel) viewDone() string {
	if m.failed {
		return StyleErr.Render("✗ kit wash failed: "+m.failureErr.Error()) + "\n"
	}
	var b strings.Builder
	b.WriteString(StyleOK.Render("✓ "+m.selected.name+" washed.") + "\n")
	return b.String()
}

// RunWashTUIFor runs wash with an optional pre-selected worktree. Empty
// preselected falls back to the picker (the original behavior).
func RunWashTUIFor(layout liftoff.Layout, preselected string) error {
	if !layout.MasterIsRepo() {
		return fmt.Errorf("master repo not found at %s", layout.Master)
	}
	m, err := NewWashModelFor(layout, preselected)
	if err != nil {
		return err
	}
	final, runErr := tea.NewProgram(m).Run()
	if runErr != nil {
		return runErr
	}
	if wm, ok := final.(*washModel); ok && wm.failed {
		return errors.New("kit wash reported a failure")
	}
	return nil
}
