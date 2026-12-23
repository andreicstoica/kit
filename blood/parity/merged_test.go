package parity

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The cases of Go Kit's merged_test.go, pr_test.go and mergedflow_test.go, on whole worktrees.

// github puts a gh in place that knows the pull requests in the file `prs`, one `branch STATE number
// head` a line. It answers both Go Kit's REST calls and bkit's one GraphQL query.
func (f fixture) github(t *testing.T) {
	t.Helper()
	f.write(t, "prs", "", 0o644)
	f.write(t, "bin/gh", `#!/bin/sh
prs="`+f.dir+`/prs"
echo "$1 $2" >> "`+f.dir+`/gh-calls"
of() {
	awk -v b="$1" -v style="$2" '$1==b {
		if (style == "graphql") printf "%s{\"number\":%s,\"state\":\"%s\",\"headRefOid\":\"%s\",\"headRepository\":{\"nameWithOwner\":\"t/repo\"}}", sep, $3, $2, $4
		else printf "%s{\"number\":%s,\"state\":\"%s\",\"merged_at\":\"%s\",\"head\":{\"ref\":\"%s\",\"sha\":\"%s\",\"repo\":{\"full_name\":\"t/repo\"}}}", sep, $3, ($2 == "OPEN" ? "open" : "closed"), ($2 == "MERGED" ? "2026-01-01T00:00:00Z" : ""), $1, $4
		sep = ","
	}' "$prs"
}
if [ "$1" = repo ]; then echo '{"nameWithOwner":"t/repo"}'; exit; fi
if [ "$2" = graphql ]; then
	printf '{"data":{"repository":{"nameWithOwner":"t/repo"'
	for a in "$@"; do case "$a" in b[0-9]*=*)
		nodes=$(of "${a#*=}" graphql)
		printf ',"%s":{"totalCount":%s,"nodes":[%s]}' "${a%%=*}" "$(awk -v b="${a#*=}" '$1==b' "$prs" | wc -l | tr -d ' ')" "$nodes"
	esac; done
	echo '}}}'
	exit
fi
for a in "$@"; do case "$a" in head=t:*) printf '[[%s]]' "$(of "${a#head=t:}" rest)";; esac; done
`, 0o755)
}

// pr records a pull request for the branch as it is now.
func (f fixture) pr(t *testing.T, branch, state, number string) {
	t.Helper()
	head := strings.TrimSpace(f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "rev-parse", branch))
	old, _ := os.ReadFile(filepath.Join(f.dir, "prs"))
	f.write(t, "prs", string(old)+branch+" "+state+" "+number+" "+head+"\n", 0o644)
}

func (f fixture) push(t *testing.T, dir, branch string) {
	t.Helper()
	f.git(t, dir, "push", "-q", "-u", "origin", branch)
}

var ticked = regexp.MustCompile(`\[(x| )\][^\[\r\n]{0,12}?(` + wt + `[a-z]+)`)

// goMerged is what Go Kit's screen lists, and which of those it ticks.
func (f fixture) goMerged(t *testing.T) map[string]bool {
	t.Helper()
	k := f
	k.bkit = f.kit
	s := k.open(t, "wash", "--merged")
	s.wait("enter")
	s.press("\x1b")
	s.end(0)
	out := map[string]bool{}
	for _, m := range ticked.FindAllStringSubmatch(s.text(), -1) {
		out[m[2]] = m[1] == "x"
	}
	return out
}

func (f fixture) washable(t *testing.T) (safe, doubted map[string]bool, out string) {
	t.Helper()
	r := f.run(t, f.bkit, "root", "wash", "--merged")
	if r.code != 1 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	safe, doubted = map[string]bool{}, map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^([✓!]) .*?(`+wt+`[a-z]+)`).FindAllStringSubmatch(ansi.ReplaceAllString(r.out, ""), -1) {
		if m[1] == "✓" {
			safe[m[2]] = true
		} else {
			doubted[m[2]] = true
		}
	}
	return safe, doubted, r.out
}

// finished makes one worktree of every kind that `wash --merged` has to tell apart.
func finished(t *testing.T) fixture {
	t.Helper()
	f := repo(t)
	f.github(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")

	// Parked on an old master with a borrowed upstream, and all of its work uncommitted.
	left := f.shared(t, wt+"leftover")
	f.git(t, master, "branch", "-q", "--set-upstream-to=origin/master", wt+"leftover")
	f.write(t, "root/"+wt+"leftover/wip.txt", "uncommitted\n", 0o644)
	f.git(t, left, "add", "wip.txt")

	for _, n := range []string{"done", "quiet", "dirty", "late", "shut", "reused", "open", "wip", "locked"} {
		dir := f.feature(t, wt+n)
		f.push(t, dir, wt+n)
	}
	for _, n := range []string{"done", "quiet", "dirty", "late", "open", "locked"} {
		f.land(t, wt+n)
	}
	for _, n := range []string{"done", "dirty", "late", "locked"} {
		f.pr(t, wt+n, "MERGED", "1")
	}
	f.write(t, "root/"+wt+"dirty/notes.txt", "", 0o644)
	f.commit(t, filepath.Join(f.dir, "root", wt+"late"), "after.txt", "after the merge")
	f.pr(t, wt+"shut", "CLOSED", "2")
	f.pr(t, wt+"reused", "CLOSED", "3")
	f.commit(t, filepath.Join(f.dir, "root", wt+"reused"), "more.txt", "new work after the PR")
	f.pr(t, wt+"open", "CLOSED", "4")
	f.pr(t, wt+"open", "OPEN", "5")
	f.git(t, master, "worktree", "lock", filepath.Join(f.dir, "root", wt+"locked"))

	// Only a name says that it has a database, so nothing ticks it.
	f.postgres(t)
	f.database(t, "liftoff_zz_parity_x", 7)
	f.push(t, f.feature(t, wt+"owns"), wt+"owns")
	f.land(t, wt+"owns")
	f.pr(t, wt+"owns", "MERGED", "6")
	f.set(t, wt+"owns", `database_name = "liftoff_zz_parity_x"`)

	// Never pushed, and pushed before any commit: nothing of theirs ever landed.
	f.shared(t, wt+"fresh")
	f.push(t, f.shared(t, wt+"empty"), wt+"empty")
	return f
}

// The subtests carry the names of the Go tests whose cases they are.
func TestMergedListsWhatGoListsAndTicksNoMore(t *testing.T) {
	t.Parallel()
	f := finished(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")

	// One that bkit must list and cannot wash.
	owns := wt + "owns"
	f.git(t, master, "checkout", "-q", "-b", "elsewhere")
	f.git(t, master, "worktree", "add", "-q", filepath.Join(f.dir, "root", wt+"trunk"), "master")

	before := f.branches(t)
	safe, doubted, out := f.washable(t)
	check := func(name string, ok bool) {
		t.Run(name, func(t *testing.T) {
			if !ok {
				t.Error(out)
			}
		})
	}
	absent := func(names ...string) bool {
		for _, n := range names {
			if strings.Contains(out, wt+n) {
				return false
			}
		}
		return true
	}
	has := func(s string) bool { return strings.Contains(out, s) }
	check("ScanMergedWorktrees_SquashMergedContentIsSafe", safe[wt+"done"])
	check("ScanMergedWorktrees_UsesFetchedOriginTrunk", safe[wt+"quiet"])
	check("ScanMergedWorktrees_RewrittenMergedHeadIsSafe", safe[wt+"done"] && safe[wt+"quiet"])
	check("ScanMergedWorktrees_MarksDirty", doubted[wt+"dirty"] && has("1 uncommitted change"))
	check("ScanMergedWorktrees_KeepsPostMergeCommitsVisible", doubted[wt+"late"] && has("not in master"))
	check("ScanMergedWorktrees_KindClosedPRRequiresExactHead", doubted[wt+"shut"] && has("closed without merging") && absent("reused"))
	check("ScanMergedWorktrees_PreservesBranchWithOpenPR", absent("open"))
	check("ScanMergedWorktrees_SkipsUnpushed", absent("wip", "fresh", "empty", "leftover"))
	check("MergedCandidateBlockersOwnSafetyRule", len(safe) == 2)
	check("CannotBeWashed", has("is locked") && has("has master checked out"))
	check("MarksUnprovenDatabase", doubted[owns] && has("only its name says"))
	check("OneCallToGh", f.read(t, "gh-calls") == "api graphql\n")

	// Go Kit does not fetch and does not look for landed content without a pull request, so it may
	// list less. What it lists, bkit lists too, and bkit ticks only what Go Kit ticks or what it
	// proved by content.
	f.git(t, master, "worktree", "remove", "--force", filepath.Join(f.dir, "root", wt+"trunk"))
	goKit := f.goMerged(t)
	if len(goKit) == 0 {
		t.Fatal("could not read Go Kit's list")
	}
	for name, on := range goKit {
		if !strings.Contains(out, name) {
			t.Errorf("Go Kit lists %s and bkit does not\n%s", name, out)
		}
		if safe[name] && !on {
			t.Errorf("bkit ticks %s and Go Kit does not", name)
		}
		if on && !safe[name] && name != owns {
			t.Errorf("Go Kit ticks %s and bkit does not\n%s", name, out)
		}
	}
	if f.branches(t) != before {
		t.Error("looking changed a branch")
	}
}

// Git can be told not to list new files, and washing would still delete them.
func TestMergedSeesFilesThatStatusHides(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	name := wt + "hidden"
	f.push(t, f.feature(t, name), name)
	f.land(t, name)
	f.pr(t, name, "MERGED", "1")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "config", "status.showUntrackedFiles", "no")
	f.write(t, "root/"+name+"/notes.txt", "", 0o644)
	safe, doubted, out := f.washable(t)
	if len(safe) != 0 || !doubted[name] {
		t.Errorf("safe %v\n%s", safe, out)
	}
}

// Pushed before its first commit, while master moved on: it may be set up for work to come.
func TestMergedDoesNotTickAnUnusedWorktree(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	name := wt + "unused"
	f.push(t, f.shared(t, name), name)
	f.push(t, f.feature(t, wt+"done"), wt+"done")
	f.land(t, wt+"done")
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "pull", "-q", "origin", "master")
	safe, doubted, out := f.washable(t)
	if !safe[wt+"done"] || safe[name] || !doubted[name] {
		t.Errorf("safe %v, doubted %v\n%s", safe, doubted, out)
	}
	mustContain(t, out, "no commits of its own")
}

func TestMergedYesWashesOnlyWhatIsProven(t *testing.T) {
	t.Parallel()
	f := finished(t)
	heads := f.branches(t)
	out := f.ok(t, f.bkit, "wash", "--merged", "--yes")
	for _, n := range []string{"done", "quiet"} {
		f.gone(t, wt+n)
		mustContain(t, out, wt+n+" is washed")
	}
	for _, n := range []string{"dirty", "late", "shut", "reused", "open", "wip", "locked", "owns", "fresh", "empty", "leftover"} {
		if !f.exists("root/" + wt + n + "/backend") {
			t.Errorf("%s is gone\n%s", n, out)
		}
	}
	// The command in the summary brings the commits back.
	m := regexp.MustCompile(`git branch (` + wt + `done) ([0-9a-f]{12})`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no way back in\n%s", out)
	}
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "branch", m[1], m[2])
	if !strings.Contains(heads, m[1]+" "+m[2]) {
		t.Errorf("%s was at another commit than %s", m[1], m[2])
	}
}

// Go Kit: ScanMergedWorktrees_ReportsPRLookupFailureAsWarning and UnverifiedWhenTrunkIsUnreadable.
func TestMergedUnknownIsNeverSafe(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, say string
		break_    func(*testing.T, fixture)
	}{
		{"gh fails", "pull requests are unknown", func(t *testing.T, f fixture) {
			f.write(t, "bin/gh", "#!/bin/sh\necho 'authentication failed' >&2\nexit 1\n", 0o755)
		}},
		{"gh is missing", "gh is not installed", func(t *testing.T, f fixture) {
			if err := os.Remove(filepath.Join(f.dir, "bin/gh")); err != nil {
				t.Fatal(err)
			}
		}},
		{"gh talks nonsense", "cannot read", func(t *testing.T, f fixture) {
			f.write(t, "bin/gh", "#!/bin/sh\necho '{}'\n", 0o755)
		}},
		{"main cannot be fetched", "could not be fetched", func(t *testing.T, f fixture) {
			f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "remote", "set-url", "origin", filepath.Join(f.dir, "nowhere"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := repo(t)
			f.github(t)
			name := wt + "done"
			dir := f.feature(t, name)
			f.push(t, dir, name)
			f.land(t, name)
			f.git(t, dir, "fetch", "-q", "origin")
			f.pr(t, name, "MERGED", "1")
			c.break_(t, f)
			r := f.run(t, f.bkit, "root", "wash", "--merged", "--yes")
			if r.code != 1 || !f.exists("root/"+name+"/backend") {
				t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
			}
			mustContain(t, r.out+r.err, c.say)
		})
	}
}

// Work merged into the local main alone is not in the fetched one.
func TestMergedOnlyHereIsNotTicked(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	name := wt + "local"
	dir := f.feature(t, name)
	f.push(t, dir, name)
	f.git(t, filepath.Join(f.dir, "root/liftoff-app-master"), "merge", "-q", "--no-ff", "--no-edit", name)
	safe, doubted, out := f.washable(t)
	if len(safe) != 0 || !doubted[name] {
		t.Errorf("safe %v\n%s", safe, out)
	}
	mustContain(t, out, "not in origin/master")
}

// Go Kit: TestMergedWash_ReportsFailedCandidate.
func TestMergedOneFailureDoesNotStopTheRest(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	first, second := wt+"aaa", wt+"bbb"
	for _, n := range []string{first, second} {
		dir := f.feature(t, n)
		f.push(t, dir, n)
		f.land(t, n)
		f.pr(t, n, "MERGED", "1")
	}
	f.write(t, "root/liftoff-app-master/.git/refs/heads/"+first+".lock", "", 0o644)
	r := f.run(t, f.bkit, "root", "wash", "--merged", "--yes")
	if r.code != 1 {
		t.Fatalf("exit %d\n%s%s", r.code, r.out, r.err)
	}
	mustContain(t, r.out, first+" was not completely washed")
	mustContain(t, r.out, "bkit wash "+first)
	mustContain(t, r.out, second+" is washed")
	mustContain(t, r.err, "1 worktree could not be washed")
	mustContain(t, f.branches(t), first)
	f.gone(t, second)
}

// Washing the bottom of a stack keeps what is on it, and each next one is looked at again.
func TestMergedStack(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	f.graphite(t)
	// The worktrees added by hand have no settings, so only Postgres can rule out a database.
	f.postgres(t)
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	low, mid, high, loose := wt+"a", wt+"b", wt+"c", wt+"d"
	f.feature(t, low)
	for _, b := range [][2]string{{mid, low}, {high, mid}, {loose, low}} {
		dir := filepath.Join(f.dir, "root", b[0])
		f.git(t, master, "worktree", "add", "-q", dir, "-b", b[0], b[1])
		f.commit(t, dir, b[0]+".txt", b[0])
		f.gt(t, "root/"+b[0], "track", "--parent", b[1])
	}
	f.git(t, master, "worktree", "remove", filepath.Join(f.dir, "root", loose))
	f.land(t, low)
	f.pr(t, low, "MERGED", "1")
	f.land(t, mid)
	f.pr(t, mid, "MERGED", "2")

	out := f.ok(t, f.bkit, "wash", "--merged", "--yes")
	f.gone(t, low)
	f.gone(t, mid)
	mustContain(t, out, "Restacked "+loose)
	if !f.exists("root/" + high + "/" + high + ".txt") {
		t.Error("the top of the stack is gone")
	}
	log := f.gt(t, "root/liftoff-app-master", "log", "short")
	if strings.Contains(log, low) || strings.Contains(log, mid) || !strings.Contains(log, high) || !strings.Contains(log, loose) {
		t.Errorf("Graphite lists\n%s", log)
	}
	if got := strings.TrimSpace(f.gt(t, "root/"+high, "parent")); got != "master" {
		t.Errorf("the parent of the top is %q", got)
	}
}

func TestMergedCustomMergeDriverIsUnverified(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	name := wt + "merge"
	master := filepath.Join(f.dir, "root/liftoff-app-master")
	f.git(t, master, "config", "merge.ours.driver", "true")
	f.git(t, master, "config", "merge.default", "ours")
	f.commit(t, master, "a.txt", "one")
	f.git(t, master, "push", "-q", "origin", "HEAD:master")
	dir := f.shared(t, name)
	f.commit(t, dir, "a.txt", "unmerged work")
	f.commit(t, master, "a.txt", "another change")
	f.git(t, master, "push", "-q", "origin", "HEAD:master")
	f.pr(t, name, "MERGED", "1")
	safe, doubted, out := f.washable(t)
	if len(safe) != 0 || !doubted[name] {
		t.Errorf("safe %v\n%s", safe, out)
	}
	mustContain(t, out, "could not check")
}

func TestMergedScreen(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	done, shut := wt+"done", wt+"shut"
	for _, n := range []string{done, shut} {
		f.push(t, f.feature(t, n), n)
	}
	f.land(t, done)
	f.pr(t, done, "MERGED", "1")
	f.pr(t, shut, "CLOSED", "2")

	s := f.open(t, "wash", "--merged")
	s.wait("closed without merging")
	s.press("\r")
	s.wait("Branches on GitHub stay.")
	s.press("\x1b")
	s.end(0)
	mustContain(t, s.text(), "nothing was removed")
	if !f.exists("root/"+done) || !f.exists("root/"+shut) {
		t.Fatal("it removed something")
	}

	// Everything, so the closed one asks twice.
	s = f.open(t, "wash", "--merged")
	s.wait("closed without merging")
	s.press("a\r")
	s.wait("Branches on GitHub stay.")
	s.press("\r")
	s.wait("for good.")
	s.press("\r")
	s.wait(shut + " is washed")
	s.press("\r")
	s.end(0)
	mustContain(t, s.text(), "git branch "+done)
	f.gone(t, done)
	f.gone(t, shut)
}

// Graphite's merge queue lands the work as a new commit and closes the pull request.
func TestClosedByTheMergeQueueCountsAsLanded(t *testing.T) {
	t.Parallel()
	f := repo(t)
	f.github(t)
	queued, dirty, shut := wt+"queued", wt+"dirty", wt+"shut"
	for i, n := range []string{queued, dirty, shut} {
		f.push(t, f.feature(t, n), n)
		if n != shut {
			f.land(t, n)
		}
		f.pr(t, n, "CLOSED", strconv.Itoa(i+1))
	}
	f.write(t, "root/"+dirty+"/notes.txt", "", 0o644)

	safe, doubted, out := f.washable(t)
	if !safe[queued] || !doubted[dirty] || !doubted[shut] {
		t.Errorf("safe %v, doubted %v", safe, doubted)
	}
	mustContain(t, out, "PR #1 landed in master")
	mustContain(t, out, "PR #2 landed in master")
	mustContain(t, out, "PR #3 closed without merging")

	// The question names what would be lost.
	s := f.open(t, "wash", "--merged")
	s.wait("closed without merging")
	s.press("a\r")
	s.wait("Branches on GitHub stay.")
	s.press("\x1b")
	s.end(0)
	mustContain(t, s.text(), "?? notes.txt")
}
