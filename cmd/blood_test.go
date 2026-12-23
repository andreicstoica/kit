package cmd

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHighestBloodTag(t *testing.T) {
	listed := "a\trefs/tags/v9.0.0\nb\trefs/tags/bkit-v1.2.0\nc\trefs/tags/bkit-v1.10.0\nd\trefs/tags/bkit-v2.0.0-beta.1\n"
	if got := highestBloodTag(listed, false); got != "v1.10.0" {
		t.Errorf("release: %q", got)
	}
	if got := highestBloodTag(listed, true); got != "v2.0.0-beta.1" {
		t.Errorf("beta: %q", got)
	}
	if got := highestBloodTag("a\trefs/tags/v9.0.0\nd\trefs/tags/bkit-v2.0.0-beta.1\n", false); got != "" {
		t.Errorf("no release: %q", got)
	}
	// The Go release that everybody has to pass through is still the one found among v* tags.
	if got := highestTag(listed); got != "v9.0.0" {
		t.Errorf("Go release: %q", got)
	}
}

func TestMoveToBlood(t *testing.T) {
	const good = "#!/bin/sh\necho 1.0.0\n"
	sum := func(s string) string { return fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(s)), bloodProgram) }
	for name, c := range map[string]struct{ program, sum, file, want string }{
		"moves":           {good, sum(good), "kit", ""},
		"damaged":         {good[:12], sum(good), "kit", "damaged"},
		"empty checksum":  {good, "", "kit", "damaged"},
		"missing":         {"", sum(good), "kit", "404"},
		"does not start":  {"#!/bin/sh\nexit 1\n", sum("#!/bin/sh\nexit 1\n"), "kit", "does not start"},
		"another version": {"#!/bin/sh\necho 0.9.0\n", sum("#!/bin/sh\necho 0.9.0\n"), "kit", "calls itself 0.9.0"},
		"another name":    {good, sum(good), "kit-dev", "not named kit"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch at := "/download/bkit-v1.0.0/" + bloodProgram; {
				case r.URL.Path == at+".sha256":
					fmt.Fprint(w, c.sum)
				case r.URL.Path == at && c.program != "":
					fmt.Fprint(w, c.program)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			self := filepath.Join(dir, c.file)
			if err := os.WriteFile(self, []byte("go kit"), 0o755); err != nil {
				t.Fatal(err)
			}
			kept, err := moveToBlood(context.Background(), self, "v1.0.0", server.URL)
			now, readErr := os.ReadFile(self)
			if readErr != nil {
				t.Fatal(readErr)
			}
			entries, _ := os.ReadDir(dir)
			if c.want == "" {
				old, _ := os.ReadFile(kept)
				if err != nil || string(now) != good || string(old) != "go kit" || filepath.Base(kept) != "kit-go" || len(entries) != 2 {
					t.Errorf("%v, kit %q, %s %q, %d files", err, now, kept, old, len(entries))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			if string(now) != "go kit" || len(entries) != 1 {
				t.Errorf("kit became %q, with %d files", now, len(entries))
			}
		})
	}
}
