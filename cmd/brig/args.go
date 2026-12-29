package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// command is one command's flags, with the line that says how to use it.
type command struct {
	*flag.FlagSet
	usage string
	sys   system
}

func newCommand(sys system, name, usage string) command {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard) // parse writes the message
	return command{f, usage, sys}
}

// parse reads flags and words in any order, and wants between min and max
// words. If it returns false, the command ends with code.
func (c command) parse(args []string, min, max int) (words []string, code int, ok bool) {
	for {
		if err := c.Parse(args); errors.Is(err, flag.ErrHelp) {
			c.help(c.sys.stdout)
			return nil, 0, false
		} else if err != nil {
			return nil, c.wrong(err.Error()), false
		}
		if c.NArg() == 0 {
			break
		}
		words, args = append(words, c.Arg(0)), c.Args()[1:]
	}
	switch {
	case len(words) < min:
		return nil, c.wrong("something is missing"), false
	case len(words) > max:
		return nil, c.wrong(fmt.Sprintf("%q is too much", words[max])), false
	}
	return words, 0, true
}

// wrong says what is wrong with how the command was typed.
func (c command) wrong(what string) int {
	fmt.Fprintf(c.sys.stderr, "brig %s: %s\n", c.Name(), what)
	c.help(c.sys.stderr)
	return 2
}

func (c command) help(w io.Writer) {
	fmt.Fprintln(w, "usage:", c.usage)
	c.VisitAll(func(f *flag.Flag) {
		dashes := "--"
		if len(f.Name) == 1 {
			dashes = "-"
		}
		kind, text := flag.UnquoteUsage(f)
		if kind != "" {
			kind = " " + kind
		}
		fmt.Fprintf(w, "  %-18s %s\n", dashes+f.Name+kind, text)
	})
}
