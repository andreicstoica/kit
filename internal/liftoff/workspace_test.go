package liftoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInstalledEditorsPromotesKitEditor(t *testing.T) {
	// Point KIT_EDITOR at a binary guaranteed on PATH so it's detected.
	bin := "sh"
	if _, err := exec.LookPath(bin); err != nil {
		t.Skipf("%s not on PATH", bin)
	}
	t.Setenv("KIT_EDITOR", bin)
	eds := InstalledEditors()
	if len(eds) == 0 || eds[0].Binary != bin {
		t.Fatalf("KIT_EDITOR should be promoted to front, got %+v", eds)
	}
}

// On a machine without Zed, the always-offered Zed fallback must not jump
// ahead of the user's KIT_EDITOR.
func TestInstalledEditorsKitEditorLeadsZedFallback(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "myeditor"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("KIT_EDITOR", "myeditor")
	appBundleCacheMu.Lock()
	saved := appBundleCache
	appBundleCache = map[string]bool{}
	for _, d := range editorDefs() {
		appBundleCache[d.App] = false
	}
	appBundleCache["Zed.app"], appBundleCache["Ghostty.app"] = false, false
	appBundleCacheMu.Unlock()
	t.Cleanup(func() {
		appBundleCacheMu.Lock()
		appBundleCache = saved
		appBundleCacheMu.Unlock()
	})

	eds := InstalledEditors()
	if len(eds) < 2 || eds[0].Binary != "myeditor" || eds[1].Name != "Zed" {
		t.Fatalf("want KIT_EDITOR then the Zed fallback, got %+v", eds)
	}
}
