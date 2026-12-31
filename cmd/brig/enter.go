package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Emrebener/brig/internal/sshconn"
)

func runEnter(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "enter", "brig enter NAME [-L PORT]")
	var ports []int
	cmd.Func("L", "make this `PORT` of the VM reachable on 127.0.0.1 here; can be given again", func(text string) error {
		port, err := strconv.Atoi(text)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("a port is a number from 1 to 65535")
		}
		ports = append(ports, port)
		return nil
	})
	words, code, ok := cmd.parse(args, 1, 1)
	if !ok {
		return code
	}
	vm, err := find(ctx, words[0])
	if err != nil {
		return sys.fail(err)
	}
	if err := ready(ctx, sys, vm); err != nil {
		return sys.fail(err)
	}
	if err := shell(sys, vm.Name, ports); err != nil {
		return sys.fail(err)
	}
	return 0
}

func runCopy(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "cp", "brig cp SRC DST, where one of them is NAME:PATH")
	words, code, ok := cmd.parse(args, 2, 2)
	if !ok {
		return code
	}
	c, err := sshconn.ParseCopy(words[0], words[1])
	if err != nil {
		return cmd.wrong(err.Error())
	}
	if c.Into() {
		if err := sshconn.CheckSource(c.From); err != nil {
			return sys.fail(err)
		}
	}
	vm, err := find(ctx, c.Name)
	if err != nil {
		return sys.fail(err)
	}
	if err := ready(ctx, sys, vm); err != nil {
		return sys.fail(err)
	}
	if code, err = attached(sys, sshconn.SCP(keysDir(sys, vm.Name), c)); err != nil {
		return sys.fail(err)
	}
	return code // scp has said what is wrong
}
