// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/fatih/color"
)

// operatorValue keeps simple names readable and quotes everything else for
// display only. A quoted value is not a portable shell argument.
func operatorValue(s string) string {
	quoted := strconv.Quote(s)
	if quoted[1:len(quoted)-1] == s {
		return s
	}
	return quoted
}

// console is where a run's human-readable output goes: the doing/done lines, the
// dry-run plan, the headings, and the streamed output of the tools it runs.
//
// 🔴 IT IS HANDED TO THE CODE THAT PRINTS, NOT REACHED THROUGH os.Stdout. An install
// run gets it from its presenter (installflow.Runtime.Console) and carries it in its
// context, so a presenter that draws its own screen can take the same words as log
// lines instead of having them scribbled over its frame. Paths not yet run through an
// engine — bootstrap, upgrade, destroy — use stdConsole, which resolves os.Stdout and
// os.Stderr at each write, exactly as the fmt.Print calls it replaced did.
type console struct {
	out io.Writer // nil: os.Stdout, resolved at write time
	err io.Writer // nil: os.Stderr, resolved at write time

	children func() (io.Writer, io.Writer)

	// step, when set, is told each step as it starts: how a runner reports what a run is doing
	// (see startReporting).
	step func(string)
}

// stdConsole is the process's own streams.
var stdConsole = console{}

func consoleOf(c installflow.Console) console {
	return console{out: c.Stdout, err: c.Stderr, children: c.ChildStreams}
}

// commandStreams are the streams a tool dcctl runs writes to, behind the URL stream
// filter: a tool quoting a URL it was given quotes its credential too. flush passes on
// a last line that did not end; call it once the tool has exited.
func (c console) commandStreams() (stdout, stderr io.Writer, flush func()) {
	o, e := c.stdout(), c.stderr()
	if c.children != nil {
		o, e = c.children()
	}
	// The process's own descriptors, which plain output hands a tool so that it can see
	// the terminal (kind draws its progress for one), are passed as they are: a filter
	// in between would make the tool's output a pipe's. The tools run this way are given
	// no user-supplied URL.
	if _, ok := o.(*os.File); ok {
		if _, ok := e.(*os.File); ok {
			return o, e, func() {}
		}
	}
	fo, fe := installflow.NewURLRedactingWriter(o), installflow.NewURLRedactingWriter(e)
	return fo, fe, func() { _, _ = fo.Flush(), fe.Flush() }
}

func (c console) stdout() io.Writer {
	if c.out == nil {
		return os.Stdout
	}
	return c.out
}

func (c console) stderr() io.Writer {
	if c.err == nil {
		return os.Stderr
	}
	return c.err
}

func (c console) println(a ...any)               { fmt.Fprintln(c.stdout(), a...) }
func (c console) printf(format string, a ...any) { fmt.Fprintf(c.stdout(), format, a...) }
func (c console) print(a ...any)                 { fmt.Fprint(c.stdout(), a...) }
func (c console) doing(msg string) {
	c.began(msg)
	c.print(color.WhiteString("%s... ", msg))
}
func (c console) began(msg string) {
	if c.step != nil {
		c.step(msg)
	}
}
func (c console) done()              { c.println(color.GreenString("done.")) }
func (c console) wouldDo(msg string) { c.println(color.YellowString("[dry-run] would %s", msg)) }
func (c console) fail(what string, err error) error {
	c.println(color.RedString("failed."))
	return fmt.Errorf("%s: %w", what, err)
}

// runStreamed frames a step whose tool streams its own progress: a heading, the
// work, then an indented status line.
func (c console) runStreamed(heading, label string, work func() error) error {
	c.began(heading)
	c.println(color.WhiteString("%s:", heading))
	if err := work(); err != nil {
		return c.fail(label, err)
	}
	c.print("  ")
	c.print(color.WhiteString("%s... ", label))
	c.done()
	return nil
}

type runKey struct{}

// withRun carries an engine run, and with it the run's console, prompts and stage
// reporting, into the code below the engine. Install's callees are shared with
// bootstrap and upgrade and nearly all take a context; the run rides on it rather
// than on a parameter threaded through every one of them.
func withRun(ctx context.Context, r *installRun) context.Context {
	return context.WithValue(ctx, runKey{}, r)
}

// runFrom returns the engine run ctx carries, or nil outside one. Every method of
// *installRun is safe on nil, so code shared with the paths that run no engine
// calls it unconditionally.
func runFrom(ctx context.Context) *installRun {
	r, _ := ctx.Value(runKey{}).(*installRun)
	return r
}

// out is the console for ctx: the engine run's, or the process's own streams.
func out(ctx context.Context) console {
	if r := runFrom(ctx); r != nil {
		return r.con
	}
	return stdConsole
}
