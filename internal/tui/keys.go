package tui

import (
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// KeyMap is the shared keybinding registry for kit TUIs.
type KeyMap struct {
	Up      key.Binding
	Down    key.Binding
	Toggle  key.Binding
	Enter   key.Binding
	Back    key.Binding
	Filter  key.Binding
	Yes     key.Binding
	No      key.Binding
	Cancel  key.Binding
	HelpKey key.Binding
	Quit    key.Binding
}

// ShortHelp returns the keys that always appear in the footer.
func (k KeyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Enter, k.Back, k.Quit, k.HelpKey}
}

// FullHelp returns the keys shown when help is expanded.
func (k KeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.Enter, k.Back},
		{k.Toggle, k.Filter, k.Yes, k.No},
		{k.Cancel, k.HelpKey, k.Quit},
	}
}

// DefaultKeymap is the keymap used by every flow.
var DefaultKeymap = KeyMap{
	Up: key.NewBinding(
		key.WithKeys("up", "k"),
		key.WithHelp("↑/k", "up"),
	),
	Down: key.NewBinding(
		key.WithKeys("down", "j"),
		key.WithHelp("↓/j", "down"),
	),
	Toggle: key.NewBinding(
		key.WithKeys(" ", "tab"),
		key.WithHelp("space", "toggle"),
	),
	Enter: key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "select / continue"),
	),
	Back: key.NewBinding(
		key.WithKeys("backspace"),
		key.WithHelp("backspace", "back"),
	),
	Filter: key.NewBinding(
		key.WithKeys("/"),
		key.WithHelp("/", "filter"),
	),
	Yes: key.NewBinding(
		key.WithKeys("y", "Y"),
		key.WithHelp("y", "yes"),
	),
	No: key.NewBinding(
		key.WithKeys("n", "N"),
		key.WithHelp("n", "no"),
	),
	Cancel: key.NewBinding(
		key.WithKeys("esc"),
		key.WithHelp("esc", "cancel"),
	),
	HelpKey: key.NewBinding(
		key.WithKeys("?"),
		key.WithHelp("?", "help"),
	),
	Quit: key.NewBinding(
		key.WithKeys("ctrl+c", "q"),
		key.WithHelp("q/ctrl+c", "quit"),
	),
}

// HandleCommonKey processes the universal ?-help and ctrl+c keys.
// Returns (handled, quit). Mutates help.ShowAll on `?`.
// Each flow's Update should call this before its own KeyPressMsg switch.
func HandleCommonKey(msg tea.KeyPressMsg, h *help.Model) (handled, quit bool) {
	switch {
	case msg.String() == "ctrl+c":
		return true, true
	case msg.String() == "?":
		h.ShowAll = !h.ShowAll
		return true, false
	}
	return false, false
}

// NewHelp returns a configured help.Model for kit TUIs.
func NewHelp() help.Model {
	return RestyleHelp(help.Model{
		ShowAll:        false,
		ShortSeparator: " · ",
		FullSeparator:  "   ",
	})
}

// RestyleHelp (re)applies kit's help styling for the current theme.
// Call after SetDarkBackground so BackgroundColorMsg restyles live help.
func RestyleHelp(h help.Model) help.Model {
	h.Styles = help.DefaultStyles(IsDark())
	h.Styles.ShortKey = h.Styles.ShortKey.Foreground(colorAccent).Bold(true)
	h.Styles.ShortDesc = h.Styles.ShortDesc.Foreground(colorMuted)
	h.Styles.FullKey = h.Styles.FullKey.Foreground(colorAccent).Bold(true)
	h.Styles.FullDesc = h.Styles.FullDesc.Foreground(colorMuted)
	h.Styles.Ellipsis = h.Styles.Ellipsis.Foreground(colorDim)
	return h
}

// Hints is the footer for one screen state: exactly the keys that state
// handles, with wording for that state. Flows build one per stage instead of
// showing the shared KeyMap next to a hand-written help line.
type Hints []key.Binding

// ShortHelp and FullHelp let a Hints value stand in for help.KeyMap.
func (h Hints) ShortHelp() []key.Binding  { return h }
func (h Hints) FullHelp() [][]key.Binding { return [][]key.Binding{h} }

// hint builds a display-only binding.
func hint(keys, desc string) key.Binding {
	return key.NewBinding(key.WithKeys(keys), key.WithHelp(keys, desc))
}

// confirmHints is the footer for a yes/no prompt.
func confirmHints(yes, no string) Hints {
	return Hints{hint("enter/y", yes), hint("n", no), hint("esc", "cancel")}
}

// exitHints is the footer for a finished run.
func exitHints() Hints { return Hints{hint("enter", "exit")} }

// renderHints draws hints in the help model's styles, wrapping between items
// so no row is wider than width (width <= 0 means unknown, no wrapping).
func renderHints(h help.Model, hints Hints, width int) string {
	if len(hints) == 0 {
		return ""
	}
	items := make([]string, 0, len(hints))
	for _, b := range hints {
		items = append(items, h.Styles.ShortKey.Render(b.Help().Key)+" "+h.Styles.ShortDesc.Render(b.Help().Desc))
	}
	return wrapItems(strings.Join(items, " · "), width)
}
