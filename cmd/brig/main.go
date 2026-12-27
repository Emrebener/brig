// Command brig keeps untrusted repositories in small virtual machines, one
// each, that last until they are removed.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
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
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], system{
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv,
	}))
}

// run carries out one command and returns the exit code: 1 for one that
// failed, 2 for one that was typed wrong.
func run(_ context.Context, args []string, sys system) int {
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
	}
	fmt.Fprintf(sys.stderr, "brig: there is no command %q; brig help lists them\n", args[0])
	return 2
}
