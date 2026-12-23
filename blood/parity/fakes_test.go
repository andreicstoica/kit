package parity

// Stand-ins for Rex and Herdr. Each is this test binary started again through a script in the
// fixture's bin. State and a log of calls live in the fixture's HOME.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeWindow struct {
	ID     string `json:"window_id"`
	Label  string `json:"label"`
	Active bool   `json:"active"`
}

type fakeSession struct {
	ID      string       `json:"session_id"`
	Label   string       `json:"label"`
	Windows []fakeWindow `json:"windows"`
}

type fakeRexState struct {
	Sessions []fakeSession `json:"sessions"`
}

// use puts the fake of a program in the fixture's bin.
func (f fixture) use(t *testing.T, program string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nexec env KIT_FAKE=%s '%s' -test.run='^TestFakeProgram$' -- \"$@\"\n", program, os.Args[0])
	f.write(t, "bin/"+program, script, 0o755)
}

func TestFakeProgram(t *testing.T) {
	program := os.Getenv("KIT_FAKE")
	if program == "" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	var err error
	switch program {
	case "rex":
		err = fakeRex(args)
	case "herdr":
		err = fakeHerdr(args)
	case "createdb", "pg_dump", "psql":
		err = fakePostgres(program, args)
	}
	var ended failure
	if errors.As(err, &ended) {
		fmt.Fprintln(os.Stderr, ended.text)
		os.Exit(ended.code)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func home(name string) string { return filepath.Join(os.Getenv("HOME"), name) }

func knob(name string) bool { _, err := os.Stat(home(name)); return err == nil }

func note(line string) {
	file, err := os.OpenFile(home("calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer file.Close()
	fmt.Fprintln(file, line)
}

func load(name string, into any) {
	if data, err := os.ReadFile(home(name)); err == nil {
		if err := json.Unmarshal(data, into); err != nil {
			panic(err)
		}
	}
}

func store(name string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(home(name), data, 0o600); err != nil {
		panic(err)
	}
}

func flag(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

func fakeRex(args []string) error {
	kept := args[:0]
	for _, a := range args {
		if a != "--autostart=false" {
			kept = append(kept, a)
		}
	}
	args = kept
	state := fakeRexState{Sessions: []fakeSession{}}
	load("rex.json", &state)
	print := func(v any) { _ = json.NewEncoder(os.Stdout).Encode(v) }

	script := flag(args, "-e")
	kind := ""
	switch {
	case script == "":
	case strings.Contains(script, "rex.layout.horizontal"):
		kind = "simple"
	case strings.Contains(script, "session.create"):
		kind = "create"
	case strings.Contains(script, "session.new_window"):
		kind = "ensure"
	default:
		kind = "snapshot"
	}
	var in struct {
		Name    string `json:"name"`
		CWD     string `json:"cwd"`
		Command string `json:"command"`
		Session string `json:"session_id"`
		Tabs    []struct{ Label, Command string }
	}
	if raw := flag(args, "--args"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return err
		}
	}

	switch {
	case args[0] == "ls":
		note("rex ls")
		print(state)
	case kind == "snapshot":
		note("rex snapshot " + in.Session)
		out := fakeRexState{Sessions: []fakeSession{}}
		for _, s := range state.Sessions {
			if in.Session == "" || in.Session == s.ID {
				out.Sessions = append(out.Sessions, s)
			}
		}
		print(out)
	case kind == "create" || kind == "simple":
		if knob("rex-fail-create") {
			return fmt.Errorf("injected create failure")
		}
		if knob("rex-slow-create") {
			time.Sleep(700 * time.Millisecond)
			load("rex.json", &state)
		}
		s := fakeSession{ID: "session:" + in.Name, Label: in.Name}
		var opened []map[string]string
		add := func(label, command string) {
			id := fmt.Sprintf("window:%s:%d", in.Name, len(s.Windows))
			s.Windows = append(s.Windows, fakeWindow{ID: id, Label: label, Active: len(s.Windows) == 0})
			opened = append(opened, map[string]string{"window_id": id})
			note(fmt.Sprintf("rex %s %s %q in %s: %s", kind, in.Name, label, in.CWD, command))
		}
		if kind == "simple" {
			add("", in.Command)
		}
		for _, tab := range in.Tabs {
			add(tab.Label, tab.Command)
		}
		state.Sessions = append(state.Sessions, s)
		store("rex.json", state)
		print(map[string]any{"session_id": s.ID, "initial_windows": opened})
	case kind == "ensure":
		for i := range state.Sessions {
			if state.Sessions[i].ID != in.Session {
				continue
			}
			for _, tab := range in.Tabs {
				note(fmt.Sprintf("rex tab %s %q: %s", in.Session, tab.Label, tab.Command))
				w := fakeWindow{ID: fmt.Sprintf("window:%s:%s", in.Session, tab.Label), Label: tab.Label}
				state.Sessions[i].Windows = append(state.Sessions[i].Windows, w)
			}
		}
		store("rex.json", state)
		print(true)
	case args[0] == "kill":
		note("rex kill " + args[1])
		if knob("rex-keep") {
			return nil
		}
		left := []fakeSession{}
		for _, s := range state.Sessions {
			if s.ID != args[1] {
				left = append(left, s)
			}
		}
		state.Sessions = left
		store("rex.json", state)
	case args[0] == "client":
		if knob("rex-no-app") {
			print(map[string]any{"clients": []any{}})
			return nil
		}
		print(map[string]any{"clients": []any{map[string]any{"client_id": "client:app", "info": map[string]string{"kind": "app"}}}})
	case args[0] == "-C":
		note("rex " + strings.Join(args, " "))
	default:
		return fmt.Errorf("fake rex: unexpected %v", args)
	}
	return nil
}

type fakeSpace struct {
	ID       string `json:"workspace_id"`
	Label    string `json:"label"`
	Worktree struct {
		Path string `json:"checkout_path,omitempty"`
	} `json:"worktree"`
}

type fakeTab struct {
	ID    string `json:"tab_id"`
	Space string `json:"workspace_id"`
	Label string `json:"label"`
}

type fakePane struct {
	ID    string `json:"pane_id"`
	Tab   string `json:"tab_id"`
	Space string `json:"workspace_id"`
	CWD   string `json:"cwd"`
}

type fakeHerd struct {
	Next       int         `json:"next"`
	Workspaces []fakeSpace `json:"workspaces"`
	Tabs       []fakeTab   `json:"tabs"`
	Panes      []fakePane  `json:"panes"`
}

func fakeHerdr(args []string) error {
	herd := fakeHerd{Workspaces: []fakeSpace{}, Tabs: []fakeTab{}, Panes: []fakePane{}}
	verb := strings.Join(args[:min(2, len(args))], " ")
	switch {
	case knob("herdr-down"):
		return fmt.Errorf("server not running")
	case verb == "workspace focus" && knob("herdr-fail-focus"):
		return fmt.Errorf("injected focus failure")
	case verb == "workspace focus" && knob("herdr-slow-focus"):
		note("herdr focusing")
		time.Sleep(time.Second)
	case verb == "workspace create" && knob("herdr-new-config"):
		// The config changes while the workspace is being made.
		data, err := os.ReadFile(home("herdr-new-config"))
		if err == nil {
			err = os.WriteFile(filepath.Join(os.Getenv("KIT_STATE_DIR"), "config.toml"), data, 0o600)
		}
		if err != nil {
			return err
		}
	}
	load("herdr.json", &herd)
	id := func(prefix string) string { herd.Next++; return fmt.Sprintf("%s%d", prefix, herd.Next) }
	switch verb {
	case "api snapshot":
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"result": map[string]any{"snapshot": herd}})
		return nil
	case "workspace create":
		space := fakeSpace{ID: id("w"), Label: flag(args, "--label")}
		herd.Workspaces = append(herd.Workspaces, space)
		tab := fakeTab{ID: id("t"), Space: space.ID, Label: "1"}
		herd.Tabs = append(herd.Tabs, tab)
		herd.Panes = append(herd.Panes, fakePane{ID: id("p"), Tab: tab.ID, Space: space.ID, CWD: flag(args, "--cwd")})
	case "workspace rename":
		for i := range herd.Workspaces {
			if herd.Workspaces[i].ID == args[2] {
				herd.Workspaces[i].Label = args[3]
			}
		}
	case "tab rename":
		for i := range herd.Tabs {
			if herd.Tabs[i].ID == args[2] {
				herd.Tabs[i].Label = args[3]
			}
		}
	case "tab create":
		tab := fakeTab{ID: id("t"), Space: flag(args, "--workspace"), Label: flag(args, "--label")}
		herd.Tabs = append(herd.Tabs, tab)
		herd.Panes = append(herd.Panes, fakePane{ID: id("p"), Tab: tab.ID, Space: tab.Space, CWD: flag(args, "--cwd")})
	case "pane split":
		for _, p := range herd.Panes {
			if p.ID == args[2] {
				herd.Panes = append(herd.Panes, fakePane{ID: id("p"), Tab: p.Tab, Space: p.Space, CWD: flag(args, "--cwd")})
				break
			}
		}
	case "workspace close":
		if !knob("herdr-keep") {
			left := []fakeSpace{}
			for _, w := range herd.Workspaces {
				if w.ID != args[2] {
					left = append(left, w)
				}
			}
			herd.Workspaces = left
		}
	case "pane run", "workspace focus":
	default:
		if args[0] != "--session" {
			return fmt.Errorf("fake herdr: unexpected %v", args)
		}
	}
	note("herdr " + strings.Join(args, " "))
	store("herdr.json", herd)
	return nil
}
