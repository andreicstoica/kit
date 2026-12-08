package tui

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

// kit UI design language
//
// Every interactive prompt in kit is built from one of three primitives so
// the experience is consistent no matter which command you're in:
//
//   1. List picker  — choosing one thing from a set that may be long or
//      filterable (a worktree, an editor, an adopt candidate). Built with
//      bubbles/list via RunListPicker. Always: accent-highlighted selection,
//      1-9/0 labels for short lists (a1/b1 groups for long ones), esc/ctrl+c
//      cancels, "/" filters when enabled.
//
//   2. Select       — choosing one option from a short, fixed menu
//      (workspace layout, root menu). A hand-rolled inline bubbletea model
//      via RunSelect. Always: "> " cursor, 1-9 numeric quick-pick, options
//      visible on the first frame, esc/ctrl+c cancels.
//
//   3. Confirm      — a yes/no decision. Built with huh via RunConfirm.
//      Always affirmative-left / negative-right with consistent wording.
//
// Color tokens live in styles.go; this file holds the shared component
// builders that bind those tokens to the Charm widgets. Reach for these
// helpers rather than constructing list/huh widgets inline so a styling
// change here propagates across the whole CLI.

// TitleStyle is the bold-accent heading used atop every picker and form.
var TitleStyle = StyleTitle

// NewListDelegate returns the shared bubbles/list delegate: a default
// two-line delegate with kit's accent color on the selected row. Every
// list-based picker (RunListPicker, play, pause) uses this so selection
// highlighting looks identical everywhere. Item styles follow the current
// theme (bubbles v2 hardcodes dark styles upstream), so callers must pass
// through RestyleList/ApplyTheme on BackgroundColorMsg for light terminals.
func NewListDelegate() list.DefaultDelegate {
	d := list.NewDefaultDelegate()
	d.Styles = list.NewDefaultItemStyles(IsDark())
	d.Styles.SelectedTitle = d.Styles.SelectedTitle.
		Foreground(ColorAccent).BorderForeground(ColorAccent)
	d.Styles.SelectedDesc = d.Styles.SelectedDesc.
		Foreground(ColorAccent).BorderForeground(ColorAccent)
	return d
}

// StyleList applies kit's shared title style and help/filter defaults to a
// freshly-built list.Model.
func StyleList(l *list.Model, title string, filtering bool) {
	l.Title = title
	l.Styles.Title = TitleStyle
	l.SetShowHelp(true)
	l.SetFilteringEnabled(filtering)
	shortcutHelp(l, "")
}

// circleSpinner is a 3x3 Braille full-circle spinner (two cells wide,
// hollow center, 1-dot gap rotating clockwise around the 8-dot ring).
var circleSpinner = spinner.Spinner{
	Frames: []string{"⠮⠇", "⠧⠇", "⠯⠆", "⠯⠅", "⠯⠃", "⠏⠇", "⠫⠇", "⠭⠇"},
	FPS:    time.Second / 10,
}

// NewSpinner returns kit's shared loading spinner styled with the current
// accent color.
func NewSpinner() spinner.Model {
	return spinner.New(
		spinner.WithSpinner(circleSpinner),
		spinner.WithStyle(lipgloss.NewStyle().Foreground(colorAccent)),
	)
}

// stepMarker returns a fixed 2-cell status marker for step lists so titles
// stay aligned across pending, running, done, skipped, and failed rows.
func stepMarker(status liftoff.StepStatus, sp spinner.Model) string {
	switch status {
	case liftoff.StepRunning:
		return sp.View()
	case liftoff.StepDone:
		return StyleOK.Render(Glyph("done")) + " "
	case liftoff.StepSkipped:
		return StyleDim.Render(Glyph("skipped")) + " "
	case liftoff.StepFailed:
		return StyleErr.Render(Glyph("failed")) + " "
	default:
		return StyleDim.Render(Glyph("pending")) + " "
	}
}

// NewAltView wraps content in a fullscreen alternate-screen view. Bubble Tea
// v2 sets screen mode per view, so full-screen flows return it from every View.
func NewAltView(content string) tea.View {
	return NewAltViewWithStatus(content, nil)
}

func NewAltViewWithStatus(content string, status *tea.ProgramStatus) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ProgramStatus = status
	return v
}

func programStatus(state tea.ProgramState, kind tea.ProgramStatusKind, title, msg string) *tea.ProgramStatus {
	return &tea.ProgramStatus{State: state, Kind: kind, App: "kit", Title: title, Message: msg}
}

func workingStatus(title, msg string) *tea.ProgramStatus {
	return programStatus(tea.ProgramStateWorking, "", title, msg)
}

func blockedStatus(title, msg string) *tea.ProgramStatus {
	return programStatus(tea.ProgramStateBlocked, tea.ProgramStatusKindQuestion, title, msg)
}

func doneStatus(title, msg string) *tea.ProgramStatus {
	return programStatus(tea.ProgramStateDone, "", title, msg)
}

func errorStatus(title, msg string) *tea.ProgramStatus {
	return programStatus(tea.ProgramStateError, "", title, msg)
}

func idleStatus(title, msg string) *tea.ProgramStatus {
	return programStatus(tea.ProgramStateIdle, "", title, msg)
}

// RestyleList reapplies kit's list chrome for the current theme.
// bubbles v2 hardcodes dark list styles at construction, so a full rebuild
// (not just title + delegate) is needed when BackgroundColorMsg reports a
// light terminal. Reads the theme SetDarkBackground already installed.
func RestyleList(l *list.Model) {
	l.Styles = list.DefaultStyles(IsDark())
	l.Styles.Title = TitleStyle
	l.Paginator.ActiveDot = l.Styles.ActivePaginationDot.String()
	l.Paginator.InactiveDot = l.Styles.InactivePaginationDot.String()
	l.SetDelegate(NewListDelegate())
}

// ApplyTheme switches the global theme from a background-color message and
// restyles the given help model and lists. Flow Updates call this on
// tea.BackgroundColorMsg so light terminals restyle without a restart.
func ApplyTheme(isDark bool, h *help.Model, lists ...*list.Model) {
	SetDarkBackground(isDark)
	if h != nil {
		*h = RestyleHelp(*h)
	}
	for _, l := range lists {
		if l != nil {
			RestyleList(l)
		}
	}
}

// KitHuhTheme is the shared huh theme for kit's selects and confirms. It
// starts from ThemeCharm (so adaptive light/dark colors are honored) and
// retints the focused accents to kit's brand green for a consistent look
// with the list pickers.
func KitHuhTheme() huh.Theme {
	return huh.ThemeFunc(func(isDark bool) *huh.Styles {
		if themePinned {
			isDark = IsDark()
		}
		t := huh.ThemeCharm(isDark)
		accent := AccentFor(isDark)
		t.Focused.Title = t.Focused.Title.Foreground(accent).Bold(true)
		t.Focused.SelectSelector = t.Focused.SelectSelector.Foreground(accent)
		t.Focused.SelectedOption = t.Focused.SelectedOption.Foreground(accent)
		buttonBG, buttonFG := lipgloss.Color("#087443"), lipgloss.Color("#FFFFFF")
		quietBG, quietFG := lipgloss.Color("#E6EAED"), lipgloss.Color("#25313A")
		if isDark {
			buttonBG, buttonFG = lipgloss.Color("#5DD39E"), lipgloss.Color("#13251C")
			quietBG, quietFG = lipgloss.Color("#313B42"), lipgloss.Color("#E4E9ED")
		}
		t.Focused.FocusedButton = t.Focused.FocusedButton.Background(buttonBG).Foreground(buttonFG).Bold(true)
		t.Focused.BlurredButton = t.Focused.BlurredButton.Background(quietBG).Foreground(quietFG)
		t.Focused.Next = t.Focused.FocusedButton
		t.Blurred.FocusedButton = t.Focused.FocusedButton
		t.Blurred.BlurredButton = t.Focused.BlurredButton
		t.Blurred.Next = t.Focused.Next
		return t
	})
}

// wrapItems re-flows a " · "-separated line so no row is wider than width,
// breaking only between items. width <= 0 means no size is known yet.
func wrapItems(line string, width int) string {
	const sep = " · "
	if width <= 0 || lipgloss.Width(line) <= width {
		return line
	}
	var rows []string
	row := ""
	for _, item := range strings.Split(line, sep) {
		switch {
		case row == "":
			row = item
		case lipgloss.Width(row+sep+item) <= width:
			row += sep + item
		default:
			rows = append(rows, row)
			row = item
		}
	}
	return strings.Join(append(rows, row), "\n")
}
