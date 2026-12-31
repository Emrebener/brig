// Command brig keeps untrusted repositories in small virtual machines, one
// each, that last until they are removed.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// version is set when a release is built, by -ldflags "-X main.version=…".
var version = "dev"

const usage = `usage:
  brig setup                    install the root part (asks for your password)
  brig doctor                   check this computer, and say how to fix what is wrong
  brig build                    build the base image
  brig new URL [--name NAME]    create a VM, clone the repository in it, open a shell
  brig new --name NAME          the same without a repository
  brig enter NAME [-L PORT]     start the VM if needed and open a shell in it
  brig cp SRC DST               copy files; one side is NAME:PATH
  brig ls                       list the VMs
  brig stop NAME                stop a VM and keep it
  brig rm NAME [--yes]          delete a VM for good
  brig version                  print the version
brig COMMAND --help lists a command's flags.
`

// system is what a run has of the world around it.
type system struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string
	// terminal reports whether somebody types at stdin.
	terminal bool
}

// fail reports why a command did not work.
func (s system) fail(err error) int {
	if errors.Is(err, context.Canceled) {
		err = errors.New("interrupted")
	}
	fmt.Fprintln(s.stderr, "brig:", err)
	return 1
}

// ask reads one line of an answer. Ctrl+C is an answer too: an empty one.
func (s system) ask(ctx context.Context, question string) string {
	fmt.Fprint(s.stdout, question)
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(s.stdin).ReadString('\n')
		answer <- strings.TrimSpace(line)
	}()
	select {
	case line := <-answer:
		return line
	case <-ctx.Done():
		fmt.Fprintln(s.stdout)
		return ""
	}
}

func main() {
	// An interrupted build or start cleans up after itself. A second Ctrl+C ends
	// brig at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	code := run(ctx, os.Args[1:], system{
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv, terminal: isTerminal(os.Stdin),
	})
	stop()
	os.Exit(code)
}

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// run carries out one command and returns the exit code: 1 for one that
// failed, 2 for one that was typed wrong.
func run(ctx context.Context, args []string, sys system) int {
	if len(args) == 0 {
		fmt.Fprint(sys.stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(sys.stdout, usage)
		return 0
	case "version":
		fmt.Fprintln(sys.stdout, "brig", version)
		return 0
	case "setup":
		return runSetup(ctx, args[1:], sys)
	case "build":
		return runBuild(ctx, args[1:], sys)
	case "new":
		return runNew(ctx, args[1:], sys)
	case "enter":
		return runEnter(ctx, args[1:], sys)
	case "cp":
		return runCopy(ctx, args[1:], sys)
	case "ls":
		return runList(ctx, args[1:], sys)
	case "stop":
		return runStop(ctx, args[1:], sys)
	case "rm":
		return runRemove(ctx, args[1:], sys)
	case "doctor":
		return runDoctor(ctx, args[1:], sys)
	}
	fmt.Fprintf(sys.stderr, "brig: there is no command %q; brig help lists them\n", args[0])
	return 2
}
