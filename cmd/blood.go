package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/andreicstoica/kit/internal/tui"
)

// Kit's later versions are written in Blood. They are finished programs attached to releases tagged
// bkit-vX.Y.Z, which versions of `kit update` from before this file never see. Those build the
// highest v* tag with `go build .`, so a buildable Go release has to stay the highest v* tag.
const (
	bloodTagPrefix = "bkit-"
	bloodProgram   = "bkit-macos-arm64"
	bloodSizeLimit = 200 << 20
)

// highestBloodTag picks the highest Blood release, such as v1.0.0, from `git ls-remote --tags`.
func highestBloodTag(lsRemote string, betas bool) string {
	var best string
	for _, line := range strings.Split(lsRemote, "\n") {
		_, tag, ok := strings.Cut(line, "refs/tags/"+bloodTagPrefix)
		tag = strings.TrimSpace(tag)
		v, valid := parseSemver(tag)
		if !ok || !valid || (v.pre != "" && !betas) {
			continue
		}
		if best == "" || semverNewer(tag, best) {
			best = tag
		}
	}
	return best
}

// bloodRuns says why this Mac cannot run the Blood version, or nothing when it can.
func bloodRuns() string {
	if runtime.GOOS != "darwin" {
		return "it runs on macOS only"
	}
	// An Intel build of kit under Rosetta still counts, because the hardware is what matters.
	if out, err := exec.Command("sysctl", "-n", "hw.optional.arm64").Output(); err != nil || strings.TrimSpace(string(out)) != "1" {
		return "it needs an Apple silicon Mac"
	}
	out, err := exec.Command("sw_vers", "-productVersion").Output()
	version := strings.TrimSpace(string(out))
	major, _, _ := strings.Cut(version, ".")
	if n, convErr := strconv.Atoi(major); err != nil || convErr != nil || n < 15 {
		return "it needs macOS 15 or newer, and this is " + version
	}
	return ""
}

// moveToBlood replaces the program at self with the Blood release and keeps it as kit-go beside it.
// self changes only in the last step, after the new program has shown that it starts.
func moveToBlood(ctx context.Context, self, tag, releases string) (goKit string, err error) {
	if filepath.Base(self) != "kit" {
		return "", fmt.Errorf("%s is not named kit, so update leaves it alone", self)
	}
	dir := filepath.Dir(self)
	stage, err := os.MkdirTemp(dir, ".kit-update-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)

	from := releases + "/download/" + bloodTagPrefix + tag + "/" + bloodProgram
	sum, err := download(ctx, from+".sha256")
	if err != nil {
		return "", err
	}
	program, err := download(ctx, from)
	if err != nil {
		return "", err
	}
	got := sha256.Sum256(program)
	if want := strings.Fields(string(sum)); len(want) == 0 || want[0] != hex.EncodeToString(got[:]) {
		return "", errors.New("the download is damaged: its checksum does not match")
	}
	built := filepath.Join(stage, "kit")
	if err := os.WriteFile(built, program, 0o755); err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, built, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("the downloaded kit does not start: %w", err)
	}
	if v := strings.TrimSpace(string(out)); "v"+v != tag {
		return "", fmt.Errorf("release %s holds a kit that calls itself %s", tag, v)
	}

	old, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	kept := filepath.Join(stage, "kit-go")
	if err := os.WriteFile(kept, old, 0o755); err != nil {
		return "", err
	}
	goKit = filepath.Join(dir, "kit-go")
	if err := os.Rename(kept, goKit); err != nil {
		return "", err
	}
	if err := os.Rename(built, self); err != nil {
		return "", fmt.Errorf("replace %s: %w", self, err)
	}
	return goKit, nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, bloodSizeLimit))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	return data, nil
}

// updateToBlood is what `kit update` does once no newer Go release is left.
func updateToBlood(self, tag string, checkOnly bool) error {
	if why := bloodRuns(); why != "" {
		fmt.Println(tui.StyleWarn.Render(fmt.Sprintf("Kit %s cannot run on this Mac: %s. This version keeps working.", tag, why)))
		return nil
	}
	if checkOnly {
		fmt.Println(tui.StyleWarn.Render(fmt.Sprintf("Kit %s is available, rewritten in Blood — run `kit update`", tag)))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	fmt.Printf("downloading Kit %s…\n", tag)
	goKit, err := moveToBlood(ctx, self, tag, kitRepoURL+"/releases")
	if err != nil {
		return err
	}
	fmt.Println(tui.StyleOK.Render("✓ updated to " + tag + ", which is written in Blood"))
	fmt.Printf("The Go version is still here as kit-go. To go back: mv %s %s\n", goKit, self)
	return nil
}
