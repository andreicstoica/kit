// Command fakesvc stands in for yarn, uvicorn, celery and rabbitmqctl in the
// parity tests. The name it is started under picks the behavior. Files in the
// working directory change it: "die" makes it exit at once, "stubborn" makes
// it ignore SIGTERM.
package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func main() {
	name := filepath.Base(os.Args[0])
	if name == "rabbitmqctl" {
		log := filepath.Join(filepath.Dir(os.Args[0]), "rabbitmqctl.log")
		before, _ := os.ReadFile(log)
		appendLine(log, strings.Join(os.Args[1:], " "))
		// As the real one does for a vhost that nobody has added.
		if os.Args[1] == "set_permissions" && !strings.Contains(string(before), "add_vhost "+os.Args[3]+"\n") {
			fmt.Fprintln(os.Stderr, "Virtual host does not exist")
			os.Exit(65)
		}
		return
	}
	// A test that fails to stop us must not leave us behind.
	time.AfterFunc(180*time.Second, func() { os.Exit(3) })
	fmt.Println(name, "started")
	if exists("die") {
		os.Exit(1)
	}
	if exists("stubborn") {
		signal.Ignore(syscall.SIGTERM)
	}
	appendLine("pids", fmt.Sprint(os.Getpid()))
	if len(os.Args) > 1 && os.Args[1] == "child" {
		select {}
	}
	// A grandchild in its own group escapes a plain group kill.
	child := exec.Command(os.Args[0], "child")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		panic(err)
	}
	for i, a := range os.Args {
		if a == "--port" {
			l, err := net.Listen("tcp", "127.0.0.1:"+os.Args[i+1])
			if err != nil {
				panic(err)
			}
			for {
				if c, err := l.Accept(); err == nil {
					c.Close()
				}
			}
		}
	}
	select {}
}
