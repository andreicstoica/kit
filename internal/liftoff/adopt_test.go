package liftoff

import (
	"sort"
	"testing"
)

func TestFindAdoptCandidatesSkipsConfiguredWorktrees(t *testing.T) {
	l := newMasterRepo(t)
	addWorktree(t, l, "alpha")
	addWorktree(t, l, "beta")
	gamma := addWorktree(t, l, "gamma")
	c := &Config{Worktrees: map[string]WorktreeMeta{
		"master": {Slot: 0},
		"alpha":  {Slot: 1},
		"beta":   {Slot: 2},
	}}

	cands, err := l.FindAdoptCandidates(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || cands[0].Name != "gamma" || cands[0].Branch != "gamma" || pathKey(cands[0].Path) != pathKey(gamma) {
		t.Fatalf("candidates = %+v, want only gamma at %s", cands, gamma)
	}

	delete(c.Worktrees, "master")
	cands, err = l.FindAdoptCandidates(c)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, cand := range cands {
		names = append(names, cand.Name)
	}
	sort.Strings(names)
	if len(names) != 2 || names[0] != "gamma" || names[1] != "master" {
		t.Fatalf("candidate names = %v, want [gamma master]", names)
	}
}
