package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/andreicstoica/kit/internal/liftoff"
)

func decodeBrailleGrid(t *testing.T, frame string) [4][4]bool {
	t.Helper()
	runes := []rune(frame)
	if len(runes) != 2 {
		t.Fatalf("frame %q has %d runes, want 2", frame, len(runes))
	}
	dotMasks := [2][4]rune{
		{0x01, 0x02, 0x04, 0x40},
		{0x08, 0x10, 0x20, 0x80},
	}
	var grid [4][4]bool
	for cell, r := range runes {
		if r < 0x2800 || r > 0x28FF {
			t.Fatalf("frame %q rune %U is outside Unicode Braille block", frame, r)
		}
		bits := r - 0x2800
		for dx := range 2 {
			for dy := range 4 {
				if bits&dotMasks[dx][dy] != 0 {
					grid[dy][cell*2+dx] = true
				}
			}
		}
	}
	return grid
}

func TestCircleSpinnerFrames(t *testing.T) {
	frames := NewSpinner().Spinner.Frames
	wantGaps := [][2]int{
		{0, 0}, {1, 0}, {2, 0}, {2, 1},
		{2, 2}, {1, 2}, {0, 2}, {0, 1},
	}
	if len(frames) != len(wantGaps) {
		t.Fatalf("got %d frames, want %d", len(frames), len(wantGaps))
	}
	ring := map[[2]int]bool{}
	for _, pt := range wantGaps {
		ring[pt] = true
	}

	for i, f := range frames {
		if w := lipgloss.Width(f); w != 2 {
			t.Errorf("frame %d (%q) width = %d, want 2", i, f, w)
		}
		grid := decodeBrailleGrid(t, f)
		for row := range 4 {
			if grid[row][3] {
				t.Errorf("frame %d (%q) lights col 3 at row %d; must stay within 3x3", i, f, row)
			}
		}
		for col := range 4 {
			if grid[3][col] {
				t.Errorf("frame %d (%q) lights row 3 at col %d; must stay within 3x3", i, f, col)
			}
		}
		if grid[1][1] {
			t.Errorf("frame %d (%q) lights center (1,1); must be hollow", i, f)
		}

		lit := 0
		var missing [][2]int
		for pt := range ring {
			if grid[pt[1]][pt[0]] {
				lit++
			} else {
				missing = append(missing, pt)
			}
		}
		if lit != 7 || len(missing) != 1 || missing[0] != wantGaps[i] {
			t.Errorf("frame %d (%q): lit=%d missing=%v, want 7 lit and gap at %v", i, f, lit, missing, wantGaps[i])
		}
	}
}

func TestStepMarkerConsistentWidth(t *testing.T) {
	sp := NewSpinner()
	statuses := []liftoff.StepStatus{
		liftoff.StepPending,
		liftoff.StepRunning,
		liftoff.StepDone,
		liftoff.StepSkipped,
		liftoff.StepFailed,
	}
	for _, st := range statuses {
		got := stepMarker(st, sp)
		if w := lipgloss.Width(got); w != 2 {
			t.Errorf("status %v marker %q width = %d, want 2", st, got, w)
		}
		if st == liftoff.StepRunning && !strings.Contains(got, "⠮⠇") {
			t.Errorf("running marker %q does not contain first 3x3 circle frame ⠮⠇", got)
		}
	}
}

func TestPlayModelUsesCircleSpinner(t *testing.T) {
	t.Setenv("KIT_STATE_DIR", t.TempDir())
	layout := liftoff.Layout{Root: t.TempDir(), Master: t.TempDir()}
	built, err := NewPlayModel(layout, PlayConfig{Name: "master"})
	if err != nil {
		t.Fatal(err)
	}
	pm := built.(*playModel)
	if !slices.Equal(pm.spinner.Spinner.Frames, circleSpinner.Frames) {
		t.Fatalf("spinner frames = %v, want %v", pm.spinner.Spinner.Frames, circleSpinner.Frames)
	}

	pm.stage = playStagePreparing
	if view := pm.View().Content; !strings.Contains(view, "⠮⠇") {
		t.Errorf("preparing view does not render 3x3 circle frame:\n%s", view)
	}

	pm.stage = playStageRun
	pm.runOrder = []liftoff.Service{liftoff.SvcApp}
	pm.runStatuses[liftoff.SvcApp] = liftoff.StepRunning
	if view := pm.View().Content; !strings.Contains(view, "⠮⠇") {
		t.Errorf("run view does not render 3x3 circle frame:\n%s", view)
	}
}
