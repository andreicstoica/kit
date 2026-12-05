package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

func TestPlayModelFitsWindowSize(t *testing.T) {
	layout := liftoff.Layout{Root: t.TempDir(), Master: t.TempDir()}
	m, err := NewPlayModel(layout, PlayConfig{Name: "master"})
	if err != nil {
		t.Fatalf("NewPlayModel: %v", err)
	}
	for _, size := range []struct{ w, h int }{{80, 24}, {50, 15}} {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
		content := updated.(interface{ View() tea.View }).View().Content
		if content == "" {
			t.Fatalf("empty view at %dx%d", size.w, size.h)
		}
		lines := strings.Split(content, "\n")
		if len(lines) > size.h {
			t.Errorf("%dx%d: view has %d lines", size.w, size.h, len(lines))
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w > size.w {
				t.Errorf("%dx%d: line %d is %d columns: %q", size.w, size.h, i, w, line)
			}
		}
	}
}
