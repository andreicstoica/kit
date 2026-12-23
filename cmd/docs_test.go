package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var (
	codeSpanRE = regexp.MustCompile("`([^`\n]+)`")
	mdLinkRE   = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	envVarRE   = regexp.MustCompile(`\bKIT_[A-Z][A-Z0-9_]*\b`)
	// A Go string literal names a variable for os.Getenv or a wrapper; scripts
	// read with $VAR, ${VAR}, or getenv("VAR").
	goEnvReadRE     = regexp.MustCompile(`"(KIT_[A-Z][A-Z0-9_]*)"`)
	scriptEnvReadRE = regexp.MustCompile(`(?:\$\{?|getenv\(["'])(KIT_[A-Z][A-Z0-9_]*)`)
	headingRE       = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*$`)
	shellSepRE      = regexp.MustCompile(`&&|\|\||[|;]`)
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func docFiles(t *testing.T) []string {
	t.Helper()
	root := repoRoot(t)
	var files []string
	for _, pattern := range []string{"*.md", "cmd/skills/*/SKILL.md"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		t.Fatal("no documentation files found")
	}
	return files
}

func docCommandSnippets(text string) []string {
	var snippets []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			snippets = append(snippets, line)
			continue
		}
		for _, m := range codeSpanRE.FindAllStringSubmatch(line, -1) {
			snippets = append(snippets, m[1])
		}
	}
	return snippets
}

func kitInvocations(snippet string) [][]string {
	if i := strings.Index(snippet, "#"); i >= 0 {
		snippet = snippet[:i]
	}
	var out [][]string
	for _, part := range shellSepRE.Split(snippet, -1) {
		fields := strings.Fields(part)
		for i, f := range fields {
			if f != "kit" {
				continue
			}
			var argv []string
			for _, a := range fields[i+1:] {
				if a == "kit" {
					break
				}
				argv = append(argv, strings.Trim(a, "\"'"))
			}
			out = append(out, argv)
			break
		}
	}
	return out
}

func isPlaceholder(arg string) bool {
	return strings.HasPrefix(arg, "<") || strings.HasPrefix(arg, "[") ||
		(strings.ToUpper(arg) == arg && strings.ToLower(arg) != arg)
}

func hasFlag(cmd *cobra.Command, token string) bool {
	cmd.InitDefaultHelpFlag()
	name, _, _ := strings.Cut(token, "=")
	for _, flags := range []*pflag.FlagSet{cmd.Flags(), cmd.InheritedFlags()} {
		if long, ok := strings.CutPrefix(name, "--"); ok {
			if flags.Lookup(long) != nil {
				return true
			}
		} else if len(name) == 2 && flags.ShorthandLookup(name[1:]) != nil {
			return true
		}
	}
	return false
}

// Cobra adds the help and version flags and the completion command at
// Execute time.
var initDefaultCommands sync.Once

func checkInvocation(argv []string) error {
	initDefaultCommands.Do(func() {
		rootCmd.InitDefaultVersionFlag()
		rootCmd.InitDefaultCompletionCmd()
	})
	var positional []string
	for _, a := range argv {
		if strings.HasPrefix(a, "-") {
			break
		}
		positional = append(positional, a)
	}
	if len(positional) > 0 && isPlaceholder(positional[0]) {
		return nil
	}
	cmd, rest, err := rootCmd.Find(positional)
	if err != nil {
		return err
	}
	if cmd == rootCmd && len(rest) > 0 {
		return fmt.Errorf("unknown command %q", rest[0])
	}
	for _, a := range argv[len(positional):] {
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		if !hasFlag(cmd, a) {
			return fmt.Errorf("%q has no flag %s", cmd.CommandPath(), a)
		}
	}
	return nil
}

func TestDocumentedCommandsAndFlagsExist(t *testing.T) {
	root := repoRoot(t)
	for _, path := range docFiles(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		for _, snippet := range docCommandSnippets(string(data)) {
			for _, argv := range kitInvocations(snippet) {
				if err := checkInvocation(argv); err != nil {
					t.Errorf("%s: `kit %s`: %v", rel, strings.Join(argv, " "), err)
				}
			}
		}
	}
}

func TestDocumentedEnvVarsAreReadByCode(t *testing.T) {
	root := repoRoot(t)
	inCode := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".blood", ".claude", "dist", "vhs":
				return filepath.SkipDir
			}
			return nil
		}
		readRE := scriptEnvReadRE
		switch {
		case strings.HasSuffix(path, ".md"), strings.HasSuffix(path, "_test.go"):
			return nil
		case strings.HasSuffix(path, ".go"):
			readRE = goEnvReadRE
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range readRE.FindAllStringSubmatch(string(data), -1) {
			inCode[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range docFiles(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		seen := map[string]bool{}
		for _, v := range envVarRE.FindAllString(string(data), -1) {
			if !inCode[v] && !seen[v] {
				seen[v] = true
				t.Errorf("%s documents %s, but no source file reads it", rel, v)
			}
		}
	}
}

// githubAnchor approximates GitHub's heading slug rules.
func githubAnchor(heading string) string {
	heading = strings.ToLower(heading)
	var b strings.Builder
	for _, r := range heading {
		switch {
		case r == ' ' || r == '-':
			b.WriteRune('-')
		case r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestDocumentationLinksResolve(t *testing.T) {
	root := repoRoot(t)
	anchors := map[string]map[string]bool{}
	anchorsFor := func(path string) map[string]bool {
		if a, ok := anchors[path]; ok {
			return a
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		a := map[string]bool{}
		for _, m := range headingRE.FindAllStringSubmatch(string(data), -1) {
			a[githubAnchor(m[1])] = true
		}
		anchors[path] = a
		return a
	}
	for _, path := range docFiles(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		for _, m := range mdLinkRE.FindAllStringSubmatch(string(data), -1) {
			link := m[1]
			if strings.Contains(link, "://") {
				continue
			}
			target, anchor, _ := strings.Cut(link, "#")
			targetPath := path
			if target != "" {
				targetPath = filepath.Join(filepath.Dir(path), target)
				if _, err := os.Stat(targetPath); err != nil {
					t.Errorf("%s links to missing file %s", rel, target)
					continue
				}
			}
			if anchor != "" && strings.HasSuffix(targetPath, ".md") && !anchorsFor(targetPath)[anchor] {
				t.Errorf("%s links to missing anchor %s", rel, link)
			}
		}
	}
}

func TestKitInvocationsParsing(t *testing.T) {
	got := kitInvocations("cd x && kit play feat --only app,api | tee log # kit nope")
	want := [][]string{{"play", "feat", "--only", "app,api"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if err := checkInvocation([]string{"tear"}); err == nil {
		t.Fatal("removed command `kit tear` should fail")
	}
	if err := checkInvocation([]string{"play", "x", "--no-such-flag"}); err == nil {
		t.Fatal("unknown flag should fail")
	}
	if err := checkInvocation([]string{"play", "x", "--only", "app"}); err != nil {
		t.Fatal(err)
	}
	if err := checkInvocation([]string{"play", "x", "--", "--not-a-kit-flag"}); err != nil {
		t.Fatalf("arguments after -- are not kit flags: %v", err)
	}
}
