package parity

// Stand-ins for Rex and Herdr. Each is this test binary started again through a script in the
// fixture's bin. State and a log of calls live in the fixture's HOME.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeWindow struct {
	ID     string      `json:"window_id"`
	Label  string      `json:"label"`
	Active bool        `json:"active"`
	Blocks []fakeBlock `json:"blocks,omitempty"`
}

type fakeBlock struct {
	ID string `json:"block_id"`
}

func (s *fakeSession) window(id string) *fakeWindow {
	for i := range s.Windows {
		if s.Windows[i].ID == id {
			return &s.Windows[i]
		}
	}
	return nil
}

func (r *fakeRexState) session(id string) *fakeSession {
	for i := range r.Sessions {
		if r.Sessions[i].ID == id {
			return &r.Sessions[i]
		}
	}
	return nil
}

// Go Kit writes the label into the script, and bkit passes it as an argument.
var goLabel = regexp.MustCompile(`window_id="([^"]*)",label="([^"]*)"`)

// once makes the first step that asks for it fail, when the knob name is set.
func once(name string) error {
	if !knob(name) {
		return nil
	}
	_ = os.Remove(home(name))
	return fmt.Errorf("injected failure")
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
	if knob("rex-down") {
		if slices.Contains(args, "--autostart=false") {
			return fmt.Errorf("server not running")
		}
		note("rex server started")
		_ = os.Remove(home("rex-down"))
	}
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
	case script == "return {session_id=rex.session_id}":
		kind = "own session"
	case strings.Contains(script, "rex.layout.horizontal"):
		kind = "simple"
	case strings.Contains(script, "session.create"):
		kind = "create"
	case strings.Contains(script, "a.argv"):
		kind = "agent"
	case strings.Contains(script, "Rex does not list this pane"):
		kind = "other panes"
	case strings.Contains(script, "block.close"):
		kind = "own tab"
	case strings.Contains(script, "new_split"):
		kind = "split"
	case strings.Contains(script, "a.marker"):
		kind = "import tab"
	case strings.Contains(script, "set_window_label"):
		kind = "label"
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
		Label   string `json:"label"`
		Marker  string `json:"marker"`
		Window  string `json:"window_id"`
		Block   string `json:"block_id"`
		Anchor  string `json:"anchor"`
		Argv    []string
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
	case kind == "agent":
		words, _ := json.Marshal(in.Argv)
		note(fmt.Sprintf("rex agent %s %q in %s: %s", in.Session, in.Label, in.CWD, words))
		if knob("rex-fail-agent") {
			return fmt.Errorf("injected failure for %s", words)
		}
		if knob("rex-agent-no-id") {
			print(map[string]any{})
			return nil
		}
		s := state.session(in.Session)
		id := fmt.Sprintf("window:%s:agent%d", in.Session, len(s.Windows))
		s.Windows = append(s.Windows, fakeWindow{ID: id, Label: in.Label})
		store("rex.json", state)
		print(map[string]string{"window_id": id})
	case kind == "own session":
		print(map[string]string{"session_id": strings.TrimPrefix(os.Getenv("REX_BLOCK"), "block:")})
	case kind == "other panes":
		note("rex other panes " + os.Getenv("REX_BLOCK"))
		if err := once("rex-fail-panes"); err != nil {
			return err
		}
		print(true)
	case kind == "own tab":
		note("rex own tab " + os.Getenv("REX_BLOCK"))
		if knob("rex-fail-own-tab") {
			return fmt.Errorf("injected failure")
		}
		print(true)
	case args[0] == "new":
		note("rex " + strings.Join(args, " "))
		s := fakeSession{ID: "session:" + args[1], Label: args[1]}
		s.Windows = []fakeWindow{{ID: "window:" + args[1], Label: "shell", Active: true, Blocks: []fakeBlock{{"block:" + args[1]}}}}
		if knob("rex-no-windows") {
			s.Windows = []fakeWindow{}
		}
		state.Sessions = append(state.Sessions, s)
		store("rex.json", state)
		print(map[string]string{"session_id": s.ID})
	case kind == "import tab":
		note("rex import tab " + in.Marker + " in " + in.CWD)
		if err := once("rex-fail-tab"); err != nil {
			return err
		}
		s := state.session(flag(args, "-s"))
		id := fmt.Sprintf("%s:%d", s.ID, len(s.Windows))
		s.Windows = append(s.Windows, fakeWindow{ID: "window:" + id, Label: in.Marker, Blocks: []fakeBlock{{"block:" + id}}})
		store("rex.json", state)
		print(map[string]any{"window_id": "window:" + id, "block_ids": []string{"block:" + id}})
	case kind == "split":
		note("rex split " + in.Anchor + " in " + in.CWD)
		if err := once("rex-fail-split"); err != nil {
			return err
		}
		s := state.session(flag(args, "-s"))
		// Rex ignores a name that it does not know, and then splits the pane in focus.
		if !strings.Contains(script, "anchor_id=") {
			in.Anchor = s.Windows[0].Blocks[0].ID
		}
		for i := range s.Windows {
			if w := &s.Windows[i]; slices.Contains(w.Blocks, fakeBlock{in.Anchor}) {
				id := fmt.Sprintf("%s+%d", in.Anchor, len(w.Blocks))
				w.Blocks = append(w.Blocks, fakeBlock{id})
				store("rex.json", state)
				if err := once("rex-lose-split"); err != nil {
					return err
				}
				print(map[string]string{"block_id": id})
				return nil
			}
		}
		return fmt.Errorf("no block %s", in.Anchor)
	case kind == "label":
		if m := goLabel.FindStringSubmatch(script); m != nil {
			in.Window, in.Label = m[1], m[2]
		}
		note(fmt.Sprintf("rex label %s %q", in.Window, in.Label))
		state.session(flag(args, "-s")).window(in.Window).Label = in.Label
		store("rex.json", state)
		print(true)
	case args[0] == "kill":
		note("rex kill " + args[1])
		// With an ID in it, only that session stays.
		if only, err := os.ReadFile(home("rex-keep")); err == nil && (len(only) == 0 || string(only) == args[1]) {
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
		if knob("rex-fail-select") {
			return fmt.Errorf("injected select failure")
		}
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

	Agent  string `json:"agent,omitempty"`
	Status string `json:"agent_status,omitempty"`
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
	case verb == "workspace close" && knob("herdr-slow-close"):
		time.Sleep(5200 * time.Millisecond)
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
