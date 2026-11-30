// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package proctree

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A swept command on Linux (Options.Sweep) runs under a REAPER: a copy of dcctl, started
// in its place, that makes itself a child subreaper (PR_SET_CHILD_SUBREAPER) and then
// starts the command as its own child. Whatever the command's tree leaves behind as it
// ends is reparented to the reaper, not to init, whatever it did to get away: a session
// of its own (setsid), an environment cleared of the sweep's mark, a double fork. When
// the command has exited, or the reaper is told to stop (SIGTERM: from RunWith when ctx
// ends, or the kernel's parent-death signal when dcctl dies), it SIGKILLs every child it
// has, reaps it, and goes on until it has none left. Only then has the tree ended: a
// descendant of a living process is the descendant of one of the reaper's children, so
// a reaper with no children has no descendants.
//
// 🔴 THE SUBREAPER IS A PROCESS OF THE RUN'S OWN, NEVER DCCTL. PR_SET_CHILD_SUBREAPER is
// process-wide: on dcctl it would make every orphan of every command dcctl runs (helm,
// tofu, kubectl, docker) dcctl's, with nothing to say which were the swept command's. A
// reaper per run adopts only what its one command left, so everything it adopts is that
// command's to end.
//
// 🔴 NO PID IS SIGNALLED THAT MAY HAVE BEEN REUSED. The reaper signals only its own
// children, and reaps them only in the loop that signals them, so between reading a
// child's pid and signalling it nothing can have reaped that child and let its pid be
// given to someone else. The goroutine that watches for exits uses waitid WNOWAIT, which
// reaps nothing.
//
// The reaper reports to RunWith through a pipe of its own (status below): whether the
// command could be started, and whether the tree was seen to end. It exits as the command
// did (the same status, or the same signal), so Cmd.Wait reads what the command did.

// reaperEnv tells a starting dcctl that it is a reaper, and which descriptor it reports
// on. The reaper drops it from the command's environment.
const reaperEnv = "DCCTL_PROCTREE_REAPER"

// reaperEnabled is a variable only so a test can run the negative control (the same
// escape with no reaper, which must leave the descendant running).
var reaperEnabled = true

// errReaperUnavailable is what RunWith returns when the reaper could not make itself a
// subreaper: the command is not run, since nothing would end what it leaves.
var errReaperUnavailable = errors.New("the command's reaper could not become a subreaper")

func init() {
	if fd, ok := os.LookupEnv(reaperEnv); ok {
		os.Exit(reaperMain(fd))
	}
}

// reaper is RunWith's end of one reaped run.
type reaper struct {
	path   string // the command, as Cmd.Path named it
	r, w   *os.File
	status chan string
	// running: the reaper was started. complete: it reported that the tree ended (or
	// that the command never started, so there was no tree).
	running, complete bool
}

// wrapInReaper rewrites cmd to start the reaper in its place, carrying the command as
// arguments. Nil, with no error, when the reaper is off (the control). Call it after
// the SysProcAttr is settled and before Start.
func wrapInReaper(cmd *exec.Cmd) (*reaper, error) {
	if !reaperEnabled || cmd.Err != nil {
		// A command that cannot be found is reported by Start as it is, and runs nothing.
		return nil, nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	rp := &reaper{path: cmd.Path, r: r, w: w, status: make(chan string, 1)}
	cmd.ExtraFiles = append(cmd.ExtraFiles, w)
	fd := 3 + len(cmd.ExtraFiles) - 1
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	kept := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, reaperEnv+"=") {
			kept = append(kept, kv)
		}
	}
	cmd.Env = append(kept, reaperEnv+"="+strconv.Itoa(fd))
	// /proc/self/exe is resolved by the kernel at exec, in dcctl: dcctl's own binary, even
	// if the file it was started from has since been replaced.
	cmd.Args = append([]string{"dcctl-proctree-reaper", cmd.Path}, cmd.Args...)
	cmd.Path = "/proc/self/exe"
	// dcctl dying asks the reaper to end the tree, rather than killing the reaper and
	// leaving what it adopted to init. (Kept off when the parent-death signal is.)
	if cmd.SysProcAttr.Pdeathsig != 0 {
		cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
	}
	return rp, nil
}

// started is called once Start has returned: dcctl's copy of the report's write end is
// closed, so the report ends when the reaper does.
func (rp *reaper) started() {
	rp.running = true
	_ = rp.w.Close()
	go func() {
		b, _ := io.ReadAll(io.LimitReader(rp.r, 128))
		rp.status <- string(b)
	}()
}

// close releases the report pipe.
func (rp *reaper) close() {
	_ = rp.w.Close()
	_ = rp.r.Close()
}

// finish reads the reaper's report, once the reaper has been reaped, and records whether
// the tree was seen to end. It returns the error Start would have returned had the
// command been started directly (it could not be executed), or errReaperUnavailable;
// nil when the command ran.
func (rp *reaper) finish() error {
	var got string
	select {
	case got = <-rp.status:
	case <-time.After(200 * time.Millisecond):
		// The reaper is gone, but something holds its report open: nothing it said can
		// be taken for a complete sweep.
		return nil
	}
	var errno, swept int
	if _, err := fmt.Sscanf(got, "%d %d", &errno, &swept); err != nil {
		return nil // no report: the reaper was killed before it made one
	}
	switch {
	case errno == -1:
		rp.complete = true // nothing was started
		return errReaperUnavailable
	case errno != 0:
		rp.complete = true
		return &os.PathError{Op: "fork/exec", Path: rp.path, Err: syscall.Errno(errno)}
	}
	rp.complete = swept == 1
	return nil
}

// stop asks the reaper to end the tree now.
func (rp *reaper) stop(pid int) { _ = syscall.Kill(pid, syscall.SIGTERM) }

// reaperMain is the reaper: os.Args[1] is the command's path, os.Args[2:] its argv. It
// returns the reaper's exit status (after a signal the command died of has been raised
// on the reaper itself, when it can be).
func reaperMain(fdText string) int {
	fd, err := strconv.Atoi(fdText)
	if err != nil || fd < 3 || len(os.Args) < 3 {
		return 125
	}
	syscall.CloseOnExec(fd)
	report := os.NewFile(uintptr(fd), "proctree-reaper-report")
	say := func(errno, swept int) {
		_, _ = fmt.Fprintf(report, "%d %d\n", errno, swept)
		_ = report.Close()
	}
	_ = os.Unsetenv(reaperEnv)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		say(-1, 0)
		return 125
	}
	// Every descriptor below the report's is the command's: stdin, stdout, stderr and the
	// caller's ExtraFiles, at the numbers the caller gave them.
	files := make([]uintptr, fd)
	for i := range files {
		files[i] = uintptr(i)
	}
	// The reaper's main goroutine runs on the main thread (init), which lives as long as
	// the reaper, so the command's parent-death signal is bound to the reaper's life.
	pid, err := syscall.ForkExec(os.Args[1], os.Args[2:], &syscall.ProcAttr{
		Env: os.Environ(), Files: files, Sys: &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL},
	})
	if err != nil {
		var errno syscall.Errno
		if !errors.As(err, &errno) {
			errno = syscall.EINVAL
		}
		say(int(errno), 0)
		return 127
	}
	status, ended, swept := reap(pid, term)
	if swept {
		say(0, 1)
	} else {
		say(0, 0)
	}
	switch {
	case !ended:
		return 125
	case status.Signaled():
		signal.Reset(status.Signal())
		_ = syscall.Kill(os.Getpid(), status.Signal())
		return 128 + int(status.Signal())
	default:
		return status.ExitStatus()
	}
}

// reap waits for the command (pid) to exit or for term, then ends every child the reaper
// has until it has none, within sweepBudget. It returns the command's status, whether
// the command was reaped, and whether the reaper was left with no children at all.
func reap(pid int, term <-chan os.Signal) (status syscall.WaitStatus, ended, swept bool) {
	// The watcher only says that some child can be reaped; it reaps nothing, so every
	// reap, and every signal, happens in the loop below.
	waitable := make(chan error)
	next := make(chan struct{})
	go func() {
		for {
			var info unix.Siginfo
			err := unix.Waitid(unix.P_ALL, 0, &info, unix.WEXITED|unix.WNOWAIT, nil)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			waitable <- err
			if err != nil {
				return
			}
			<-next
		}
	}()
	ending := false
	var deadline <-chan time.Time
	end := func() {
		if !ending {
			ending = true
			deadline = time.After(sweepBudget)
		}
		killChildren()
	}
	for {
		select {
		case err := <-waitable:
			if err != nil {
				// ECHILD: no child is left, so no descendant is.
				return status, ended, errors.Is(err, unix.ECHILD)
			}
			for {
				var ws syscall.WaitStatus
				p, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
				if errors.Is(err, syscall.EINTR) {
					continue
				}
				if err != nil || p <= 0 {
					break
				}
				if p == pid {
					status, ended = ws, true
				}
			}
			if ended || ending {
				end()
			}
			next <- struct{}{}
		case <-term:
			end()
		case <-deadline:
			killChildren()
			return status, ended, false
		}
	}
}

// killChildren SIGKILLs every child of the reaper: the processes /proc names with the
// reaper as their parent. Only the reaper reaps them, and only between calls of this,
// so each pid read here is still the child's when it is signalled.
func killChildren() {
	self := os.Getpid()
	dir, err := os.Open("/proc")
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	names, _ := dir.Readdirnames(-1)
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil || pid == self {
			continue
		}
		if parentOf(pid) == self {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// parentOf is pid's parent from /proc/<pid>/stat, or 0.
func parentOf(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	// "pid (comm) state ppid ...": comm may hold spaces and parentheses, so read after
	// the last ')'.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(f[1])
	return ppid
}
