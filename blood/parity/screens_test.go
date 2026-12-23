package parity

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// screen is bkit running in a pseudo-terminal, under a shell that outlives it. Without the shell,
// bkit's exit would end the terminal session, and macOS then drops what was not read yet.
type screen struct {
	t   *testing.T
	cmd *exec.Cmd
	tty *os.File

	mu  sync.Mutex
	out bytes.Buffer
	// Where the next wait starts looking.
	seen int
	eof  chan struct{}
}

func (f fixture) open(t *testing.T, args ...string) *screen {
	t.Helper()
	if why := f.exposed(); why != "" {
		t.Fatal("refusing to run near a real Postgres: " + why)
	}
	script := `"$0" "$@"; code=$?; stty -a; echo "exit=$code"`
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, f.bkit}, args...)...)
	cmd.Dir, cmd.Env = filepath.Join(f.dir, "root"), f.env
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 110})
	if err != nil {
		t.Fatal(err)
	}
	s := &screen{t: t, cmd: cmd, tty: tty, eof: make(chan struct{})}
	go func() {
		defer close(s.eof)
		buf := make([]byte, 65536)
		for {
			n, err := tty.Read(buf)
			s.mu.Lock()
			s.out.Write(buf[:n])
			done := exitLine.Match(s.out.Bytes())
			s.mu.Unlock()
			// Restoring the terminal flushes it, which macOS can report as an empty read.
			if done || (err != nil && err != io.EOF) {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		// On macOS a process cannot finish exiting while its terminal holds output that nobody reads.
		_ = tty.Close()
		_ = cmd.Wait()
	})
	return s
}

var exitLine = regexp.MustCompile(`exit=\d+\r\n`)

func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ansi.ReplaceAllString(s.out.String(), "")
}

// wait blocks until want is drawn after the previous match. Only changed cells are redrawn, so want
// must not share its start with what was on screen before.
func (s *screen) wait(want string) {
	s.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		all := s.text()
		if at := strings.Index(all[s.seen:], want); at >= 0 {
			s.seen += at + len(want)
			return
		}
	}
	s.t.Fatalf("never drew %q; got:\n%q", want, s.text()[s.seen:])
}

func (s *screen) press(keys string) {
	s.t.Helper()
	if _, err := s.tty.WriteString(keys); err != nil {
		s.t.Fatal(err)
	}
}

// end waits for bkit to exit with code, and checks that it gave the terminal back.
func (s *screen) end(code int) {
	s.t.Helper()
	select {
	case <-s.eof:
	case <-time.After(10 * time.Second):
		s.t.Fatalf("still running; got:\n%q", s.text())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.out.String()
	_, after, left := strings.Cut(out, "\x1b[?1049l")
	if !left {
		s.t.Errorf("the alternate screen was left open:\n%q", out)
	}
	if strings.Contains(out, "-icanon") || !strings.Contains(out, "icanon") {
		s.t.Errorf("the terminal was left in raw mode:\n%q", after)
	}
	if !strings.Contains(out, fmt.Sprintf("exit=%d\r\n", code)) {
		s.t.Errorf("want exit code %d; got:\n%q", code, after)
	}
}

// signal sends sig to bkit itself, not to the shell around it.
func (s *screen) signal(sig syscall.Signal) {
	s.t.Helper()
	out, err := exec.Command("pgrep", "-P", strconv.Itoa(s.cmd.Process.Pid)).Output()
	if err != nil {
		s.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		s.t.Fatal(err)
	}
	if err := syscall.Kill(pid, sig); err != nil {
		s.t.Fatal(err)
	}
}

func TestScreensStartAndStop(t *testing.T) {
	name := wt + "screen"
	f := services(t, map[string]int{name: spare(90)})

	s := f.open(t)
	s.wait("what do you want to do?")
	s.press("1")
	s.wait("pick a worktree to start")
	s.press("/screen\r\r")
	s.wait("○ stopped")
	s.press("\r")
	s.wait(name + " is playing")
	s.press("\r")
	s.end(0)
	if len(f.living(name)) == 0 {
		t.Fatal("nothing was started")
	}

	s = f.open(t, "log", name)
	s.wait("yarn started")
	s.press("q")
	s.end(0)

	s = f.open(t, "pause", name)
	s.wait("● running")
	s.press("\r")
	s.wait(name + " is paused")
	s.press("\r")
	s.end(0)
	if left := f.living(name); len(left) > 0 {
		t.Fatalf("still running: %v", left)
	}
}

// The menu and the page it opens share one full-screen session, so the shell never shows between them.
func TestMenuPagesDoNotFlashTheShell(t *testing.T) {
	name := wt + "steady"
	f := services(t, map[string]int{name: spare(92)})
	f.ok(t, f.bkit, "play", name, "--only", "app")
	for _, c := range []struct{ item, page, leave string }{
		{"1", "pick a worktree to start", "\x1b"},
		{"2", "pick a worktree to stop", "\x1b"},
		{"4", "pick a worktree", "/steady\r\r"},
	} {
		s := f.open(t)
		s.wait("what do you want to do?")
		s.press(c.item)
		s.wait(c.page)
		s.press(c.leave)
		if c.item == "4" {
			s.wait("yarn started")
			s.press("q")
		}
		s.end(0)
		s.mu.Lock()
		if n := bytes.Count(s.out.Bytes(), []byte("\x1b[?1049h")); n != 1 {
			t.Errorf("menu item %s opened the full screen %d times, want once", c.item, n)
		}
		s.mu.Unlock()
	}
}

// Closing the screen in the middle of a stop must still finish it.
func TestClosingThePauseScreenFinishesTheStop(t *testing.T) {
	name := wt + "leave"
	f := services(t, map[string]int{name: spare(91)})
	f.write(t, "root/"+name+"/frontend/app/stubborn", "", 0o644)
	f.ok(t, f.bkit, "play", name, "--only", "app")

	s := f.open(t, "pause", name)
	s.wait("● running")
	s.press("\r")
	s.wait("ctrl+c")
	s.press("\x03")
	s.end(0)
	if left := f.living(name); len(left) > 0 {
		t.Fatalf("still running: %v", left)
	}
}

func TestTakeoverMovesTheWorker(t *testing.T) {
	a, b := wt+"owner", wt+"taker"
	f := services(t, map[string]int{a: spare(88), b: spare(89)})
	f.env = append(f.env, "CELERY_BROKER_URL=amqps://mq.example.com")
	f.ok(t, f.bkit, "play", a, "--only", "celery")

	// Answering no leaves the worker alone.
	s := f.open(t, "play", b, "--only", "celery")
	s.wait("runs the background worker")
	s.press("n")
	s.wait("exit")
	s.press("\r")
	s.end(0)
	if len(f.living(a)) == 0 || len(f.living(b)) != 0 {
		t.Fatalf("after no: owner %v, taker %v", f.living(a), f.living(b))
	}

	s = f.open(t, "play", b, "--only", "celery")
	s.wait("runs the background worker")
	s.press("y")
	s.wait("is playing")
	s.press("\r")
	s.end(0)
	if len(f.living(a)) != 0 || len(f.living(b)) == 0 {
		t.Fatalf("after yes: owner %v, taker %v", f.living(a), f.living(b))
	}
}

// Go's children inherit signal flags that Blood mistakes for handlers, which is what this checks
// besides the cleanup itself.
func TestSignalsRestoreTheTerminal(t *testing.T) {
	f := newFixture(t)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		s := f.open(t)
		s.wait("what do you want to do?")
		s.signal(sig)
		s.end(128 + int(sig))
	}
}
