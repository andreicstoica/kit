package liftoff

import "fmt"

func RexWorkspaceName(sessionID string) (string, error) {
	if sessionID == "" {
		return "", fmt.Errorf("select a Kit workspace in Rex first")
	}
	cfg, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if cfg.Settings.RexMasterSession == sessionID {
		return "master", nil
	}
	var names []string
	for name, meta := range cfg.Worktrees {
		if meta.RexID == sessionID {
			names = append(names, name)
		}
	}
	if len(names) == 1 {
		return names[0], nil
	}
	if len(names) > 1 {
		return "", fmt.Errorf("Rex session %s has multiple Kit owners", sessionID)
	}
	imports, err := LoadRexImportMap()
	if err != nil {
		return "", err
	}
	if checkout := importedCheckout(imports, sessionID); checkout != "" {
		layout := DefaultLayout()
		if pathKey(checkout) == pathKey(layout.Master) {
			return "master", nil
		}
		for name, meta := range cfg.Worktrees {
			path := meta.Path
			if path == "" {
				path = layout.WorktreePath(name)
			}
			if pathKey(path) == pathKey(checkout) {
				names = append(names, name)
			}
		}
		if len(names) == 1 {
			return names[0], nil
		}
	}
	return "", fmt.Errorf("Rex session %s is not mapped to one Kit workspace; use Rex's sidebar or Cmd+K to select one", sessionID)
}

// importedCheckout finds the checkout the Herdr importer recorded for a Rex
// session. The import map keys checkouts by Herdr workspace ID, so the Rex
// session is first mapped back through Workspaces. Two different checkouts
// for one session resolve to none.
func importedCheckout(imports RexImportMap, sessionID string) string {
	var checkout string
	for herdrID, rexID := range imports.Workspaces {
		path := imports.Checkouts[herdrID]
		if rexID != sessionID || path == "" {
			continue
		}
		if checkout != "" && pathKey(checkout) != pathKey(path) {
			return ""
		}
		checkout = path
	}
	return checkout
}
