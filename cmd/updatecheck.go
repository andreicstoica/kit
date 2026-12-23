package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andreicstoica/kit/internal/liftoff"
	"github.com/andreicstoica/kit/internal/tui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const updateCheckInterval = 24 * time.Hour

// commandsThatSkipUpdateNudge never print the update hint — the updater itself,
// shell completion, and help/version output stay clean.
var commandsThatSkipUpdateNudge = map[string]bool{
	"update":           true,
	"completion":       true,
	"__complete":       true,
	"__completeNoDesc": true,
	"help":             true,
	"man":              true,
	"rex":              true,
	"slots":            true,
	"links":            true,
	"doctor":           true,
	"setup":            true,
}

type updateCheckCache struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest"`
	Blood   string    `json:"blood,omitempty"`
	// By is the version that asked. One from before Blood knows nothing of it, so a new version
	// asks again instead of waiting out the day.
	By string `json:"by,omitempty"`
}

func updateCheckPath() string {
	return filepath.Join(filepath.Dir(liftoff.ConfigPath()), "update-check.json")
}

// maybeNudgeUpdate prints a one-line "update available" hint on stderr for
// interactive runs, refreshing the remote tag at most once per day. It never
// blocks meaningfully (tight network timeout) and never fails the command —
// the hint goes to stderr so stdout stays clean for scripts.
func maybeNudgeUpdate(cmd *cobra.Command) {
	if skipsUpdateNudge(cmd) {
		return
	}
	// Only nag humans — keep piped/scripted/coding-tool output clean.
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return
	}
	cur := Version()
	// Don't nag local/unreleased builds — they're intentionally ahead of tags.
	if cur == "dev" || cur == "" || strings.Contains(cur, "-dirty") || strings.Contains(cur, "devel") {
		return
	}

	cache := readUpdateCache()
	if cache.By != cur || time.Since(cache.Checked) > updateCheckInterval {
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		tags, err := remoteTags(ctx)
		cancel()
		cache.Checked, cache.By = time.Now(), cur
		if err == nil {
			cache.Latest = highestTag(tags)
			cache.Blood = highestBloodTag(tags, false)
		}
		writeUpdateCache(cache)
	}

	// Only nag when the remote tag is strictly NEWER than what we're running.
	// A plain inequality test fires backwards on local/release builds that are
	// ahead of a stale cached tag (e.g. cache says v0.1.5 while we run v0.1.6),
	// printing a nonsensical "v0.1.5 available (you have v0.1.6)".
	if semverNewer(cache.Latest, baseVersion(cur)) {
		fmt.Fprintln(os.Stderr, tui.StyleWarn.Render(
			fmt.Sprintf("kit %s available (you have %s) — run `kit update`", cache.Latest, cur)))
	} else if cache.Blood != "" && bloodRuns() == "" {
		fmt.Fprintln(os.Stderr, tui.StyleWarn.Render(
			fmt.Sprintf("kit %s available, rewritten in Blood — run `kit update`", cache.Blood)))
	}
}

// skipsUpdateNudge checks the command and its parents, so subcommands such as
// `kit slots renumber` stay quiet too.
func skipsUpdateNudge(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if commandsThatSkipUpdateNudge[c.Name()] {
			return true
		}
	}
	return false
}

// semverNewer reports whether tag a is a strictly higher version than b.
// It is false when either side does not parse, so an unknown version string
// never produces an update hint.
func semverNewer(a, b string) bool {
	c, ok := compareVersions(a, b)
	return ok && c > 0
}

// compareVersions orders two release tags by semver precedence: dotted
// numeric fields compared field by field (zero-padded, so v0.1.6.1 is above
// v0.1.6), then a release above its own prereleases (v0.3.9 > v0.3.9-rc.1).
// Build metadata after "+" is ignored. ok is false when either side does not
// parse.
func compareVersions(a, b string) (cmp int, ok bool) {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka || !okb {
		return 0, false
	}
	for i := 0; i < max(len(pa.fields), len(pb.fields)); i++ {
		va, vb := 0, 0
		if i < len(pa.fields) {
			va = pa.fields[i]
		}
		if i < len(pb.fields) {
			vb = pb.fields[i]
		}
		if va != vb {
			return sign(va - vb), true
		}
	}
	switch {
	case pa.pre == "" && pb.pre == "":
		return 0, true
	case pa.pre == "":
		return 1, true
	case pb.pre == "":
		return -1, true
	}
	return comparePrerelease(pa.pre, pb.pre), true
}

type semver struct {
	fields []int
	pre    string
}

func parseSemver(v string) (semver, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ := strings.Cut(v, "-")
	if v == "" {
		return semver{}, false
	}
	parts := strings.Split(v, ".")
	out := semver{fields: make([]int, len(parts)), pre: pre}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, false
		}
		out.fields[i] = n
	}
	return out, true
}

// comparePrerelease applies semver rule 11: identifiers compared left to
// right, numeric ones numerically and below alphanumeric ones, and a shorter
// list below a longer one it prefixes (rc.2 < rc.10, rc < rc.1).
func comparePrerelease(a, b string) int {
	ia, ib := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < min(len(ia), len(ib)); i++ {
		na, errA := strconv.Atoi(ia[i])
		nb, errB := strconv.Atoi(ib[i])
		switch {
		case errA == nil && errB == nil:
			if na != nb {
				return sign(na - nb)
			}
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		default:
			if c := strings.Compare(ia[i], ib[i]); c != 0 {
				return c
			}
		}
	}
	return sign(len(ia) - len(ib))
}

func sign(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

func readUpdateCache() updateCheckCache {
	var c updateCheckCache
	data, err := os.ReadFile(updateCheckPath())
	if err != nil {
		return c
	}
	_ = json.Unmarshal(data, &c)
	return c
}

func writeUpdateCache(c updateCheckCache) {
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(updateCheckPath()), 0o755)
	_ = os.WriteFile(updateCheckPath(), data, 0o644)
}
