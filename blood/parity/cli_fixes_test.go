package parity

import (
	"testing"
)

func TestNoSlotNamesBkit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	out := f.run(t, f.bkit, "root", "links", "unknown").out
	mustContain(t, out, "Run `bkit design` or `bkit play`")
}
