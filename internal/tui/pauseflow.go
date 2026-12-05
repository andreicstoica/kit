package tui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

type pauseStage int

const (
	pauseStagePicker pauseStage = iota
	pauseStageConfirm
	pauseStageRun
	pauseStageDone
	pauseStageAborted
)

type pauseModel struct {
	layout liftoff.Layout
	stage  pauseStage

	picker    list.Model
	shortcuts pickerShortcuts
	chosen    playWtItem // reuse the play picker item type
	running   []liftoff.Service

	updates  <-chan liftoff.PlayUpdate
	statuses map[liftoff.Service]liftoff.StepStatus
	failed   bool

	spinner       spinner.Model
	help          help.Model
	width, height int

	preselectedName string
	onlyServices    []liftoff.Service
}

// PauseConfig captures `kit pause` invocation — name preselected (skip picker)
// + optional service filter.
type PauseConfig struct {
	Name string
	Only []liftoff.Service
}

// NewPauseModel constructs the pause flow.
func NewPauseModel(layout liftoff.Layout, cfg PauseConfig) (tea.Model, error) {
	m := &pauseModel{
		layout:          layout,
		stage:           pauseStagePicker,
		statuses:        map[liftoff.Service]liftoff.StepStatus{},
		preselectedName: cfg.Name,
		onlyServices:    cfg.Only,
	}
	name := cfg.Name
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)
	m.spinner = sp
	m.help = NewHelp()

	if name != "" {
		path, err := layout.ResolveWorktreePath(name)
		if err != nil {
			return nil, err
		}
		slot, err := slotFor(name)
		if err != nil {
			return nil, err
		}
		m.chosen = playWtItem{name: name, path: path, slot: slot, emoji: liftoff.EmojiFor(name)}
		m.running, err = m.discoverRunning(name)
		if err != nil {
			return nil, err
		}
		if len(m.running) == 0 {
			return nil, fmt.Errorf("no services running for %s", name)
		}
		m.stage = pauseStageConfirm
		return m, nil
	}

	items, err := buildPauseItems(layout)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errors.New("no running services to stop")
	}
	pl := list.New(items, NewListDelegate(), 0, 0)
	StyleList(&pl, "kit pause — stop services", true)
	m.picker = pl
	return m, nil
}

// slotFor resolves a worktree's port slot. Unadopted feature worktrees have
// no slot: probing slot 0 would target master's services, so this errors.
func slotFor(name string) (int, error) {
	cfg, err := liftoff.LoadConfig()
	if err != nil {
		return 0, err
	}
	return cfg.SlotFor(name)
}

func (m *pauseModel) discoverRunning(name string) ([]liftoff.Service, error) {
	return runningServices(name, m.onlyServices)
}

// runningServices returns name's live services, narrowed to only when given.
func runningServices(name string, only []liftoff.Service) ([]liftoff.Service, error) {
	slot, err := slotFor(name)
	if err != nil {
		return nil, err
	}
	ports := liftoff.PortsForSlot(slot)
	var out []liftoff.Service
	for _, svc := range liftoff.AllServices {
		if liftoff.IsServiceAlive(name, svc, ports) {
			out = append(out, svc)
		}
	}
	if len(only) > 0 {
		filter := map[liftoff.Service]bool{}
		for _, s := range only {
			filter[s] = true
		}
		// celery + beat are paired — stopping one must stop the other.
		if filter[liftoff.SvcCelery] {
			filter[liftoff.SvcBeat] = true
		}
		var trimmed []liftoff.Service
		for _, s := range out {
			if filter[s] {
				trimmed = append(trimmed, s)
			}
		}
		out = trimmed
	}
	return out, nil
}

func buildPauseItems(layout liftoff.Layout) ([]list.Item, error) {
	return collectPlayWtItems(layout, func(it playWtItem) bool {
		return it.running > 0
	})
}

func (m *pauseModel) Init() tea.Cmd { return tea.Batch(m.spinner.Tick, tea.RequestBackgroundColor) }

func (m *pauseModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		ApplyTheme(msg.IsDark(), &m.help, &m.picker)
		m.spinner.Style = lipgloss.NewStyle().Foreground(colorAccent)
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(msg.Width)
		if m.picker.Items() != nil {
			m.picker.SetSize(msg.Width, msg.Height-3)
		}
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.stage = pauseStageAborted
			return m, tea.Quit
		}
		if msg.String() == "?" {
			m.help.ShowAll = !m.help.ShowAll
		}
	}
	switch m.stage {
	case pauseStagePicker:
		return m.updatePicker(msg)
	case pauseStageConfirm:
		return m.updateConfirm(msg)
	case pauseStageRun:
		return m.updateRun(msg)
	case pauseStageDone, pauseStageAborted:
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.Code == tea.KeyEnter || k.Code == tea.KeyEsc || k.String() == "q" {
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m *pauseModel) updatePicker(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if item, handled := m.shortcuts.update(k, &m.picker); handled {
			if it, ok := item.(playWtItem); ok {
				running, err := m.discoverRunning(it.name)
				if err == nil {
					m.chosen = it
					m.running = running
					m.stage = pauseStageConfirm
				}
			}
			return m, nil
		}
		if m.picker.FilterState() == list.Filtering {
			var cmd tea.Cmd
			m.picker, cmd = m.picker.Update(msg)
			return m, cmd
		}
		switch k.String() {
		case "enter":
			if it, ok := m.picker.SelectedItem().(playWtItem); ok {
				running, err := m.discoverRunning(it.name)
				if err == nil {
					m.chosen = it
					m.running = running
					m.stage = pauseStageConfirm
				}
				return m, nil
			}
		case "esc":
			m.stage = pauseStageAborted
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.picker, cmd = m.picker.Update(msg)
	return m, cmd
}

func (m *pauseModel) updateConfirm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "y", "Y", "enter":
			plan := liftoff.PausePlan{
				Worktree: m.chosen.name,
				Services: m.running,
				Ports:    liftoff.PortsForSlot(m.chosen.slot),
			}
			m.updates = m.layout.RunPause(plan)
			m.stage = pauseStageRun
			return m, tea.Batch(m.spinner.Tick, playNext(m.updates))
		case "n", "N", "esc":
			m.stage = pauseStageAborted
			return m, tea.Quit
		case "backspace":
			if m.preselectedName == "" {
				m.stage = pauseStagePicker
			}
		}
	}
	return m, nil
}

func (m *pauseModel) updateRun(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case playUpdMsg:
		if !msg.ok {
			m.stage = pauseStageDone
			return m, nil
		}
		u := msg.upd
		m.statuses[u.Service] = u.Status
		if u.Status == liftoff.StepFailed {
			m.failed = true
		}
		return m, playNext(m.updates)
	}
	return m, nil
}

func (m *pauseModel) View() tea.View {
	var body string
	switch m.stage {
	case pauseStagePicker:
		body = m.picker.View()
	case pauseStageConfirm:
		body = m.viewConfirm()
	case pauseStageRun:
		body = m.viewRun()
	case pauseStageDone:
		body = m.viewDone()
	case pauseStageAborted:
		return NewAltViewWithStatus(StyleWarn.Render("cancelled.\n"), idleStatus("kit pause", "cancelled"))
	}
	status := blockedStatus("kit pause", m.chosen.name)
	switch m.stage {
	case pauseStageRun:
		status = workingStatus("kit pause", m.chosen.name)
	case pauseStageDone:
		if m.failed {
			status = errorStatus("kit pause", m.chosen.name)
		} else {
			status = doneStatus("kit pause", m.chosen.name)
		}
	}
	return NewAltViewWithStatus(body+"\n"+renderHints(m.help, m.hints(), m.width), status)
}

// hints lists the keys the current stage handles.
func (m *pauseModel) hints() Hints {
	switch m.stage {
	case pauseStageConfirm:
		return Hints{hint("enter/y", "stop selected"), hint("n/esc", "cancel"), hint("backspace", "back")}
	case pauseStageRun:
		return Hints{hint("ctrl+c", "quit")}
	case pauseStageDone:
		return exitHints()
	}
	return nil // the picker draws its own help
}

func (m *pauseModel) viewConfirm() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit pause — "+m.chosen.name) + "\n\n")
	b.WriteString("Apps to stop:\n")
	for _, s := range m.running {
		b.WriteString("  " + StyleWarn.Render(Glyph("running")) + "  " + s.Label() + "\n")
	}
	return b.String()
}

func (m *pauseModel) viewRun() string {
	var b strings.Builder
	b.WriteString(StyleTitle.Render("kit pause — "+m.chosen.name) + "\n\n")
	for _, svc := range m.running {
		st := m.statuses[svc]
		var marker string
		switch st {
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
		b.WriteString(fmt.Sprintf("  %s  %s\n", marker, svc.Label()))
	}
	return b.String()
}

func (m *pauseModel) viewDone() string {
	if m.failed {
		return StyleErr.Render("✗ kit pause had failures") + "\n"
	}
	return StyleOK.Render("✓ "+m.chosen.name+" paused.") + "\n"
}

// RunPauseTUI is the cobra entry point.
func RunPauseTUI(layout liftoff.Layout, cfg PauseConfig) error {
	m, err := NewPauseModel(layout, cfg)
	if err != nil {
		return err
	}
	final, runErr := tea.NewProgram(m).Run()
	if runErr != nil {
		return runErr
	}
	if pm, ok := final.(*pauseModel); ok && pm.failed {
		return errors.New("kit pause reported a failure")
	}
	return nil
}

// PauseAll stops every service across every worktree, printing progress
// as plain text (no TUI). Used by `kit pause --all`.
func PauseAll(layout liftoff.Layout) error {
	st, err := liftoff.LoadConfig()
	if err != nil {
		return err
	}
	names := []string{"master"}
	for name := range st.Worktrees {
		if !liftoff.IsMaster(name) {
			names = append(names, name)
		}
	}
	count := 0
	for _, name := range names {
		slot, err := st.SlotFor(name)
		if err != nil {
			continue // no slot allocated, so no services were started
		}
		ports := liftoff.PortsForSlot(slot)
		for _, svc := range liftoff.AllServices {
			if !liftoff.IsServiceAlive(name, svc, ports) {
				continue
			}
			// PID may be 0/stale for reloaded services detected by port; the
			// port fallback below still catches them.
			fmt.Printf("  stopping %s/%s (pid %d)\n", name, svc.Label(), liftoff.StatusOf(name, svc, ports).PID)
			_ = liftoff.StopService(name, svc)
			if port := liftoff.ServicePort(svc, ports); port > 0 && liftoff.PortListening(port) {
				if err := liftoff.KillServiceListeners(name, svc, port); err != nil {
					fmt.Println(StyleErr.Render("  ✗ " + err.Error()))
				}
			}
			count++
		}
	}
	// Sweep orphans not in state.
	owner, pid := liftoff.FindCeleryOwner()
	if owner != "" {
		fmt.Printf("  stopping orphan celery for %s (pid %d)\n", owner, pid)
		snap := liftoff.SnapshotProcs(owner, []liftoff.Service{liftoff.SvcCelery, liftoff.SvcBeat})
		_ = snap.Stop(owner, liftoff.SvcCelery)
		_ = snap.Stop(owner, liftoff.SvcBeat)
	}
	if count == 0 {
		fmt.Println("nothing to stop")
	}
	return nil
}
