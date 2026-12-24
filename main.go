// Syncopate copies a directory tree to another disk with rsync, and shows how
// it is going.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/arturormk/syncopate/internal/engine"
	"github.com/arturormk/syncopate/internal/preflight"
	"github.com/arturormk/syncopate/internal/rsync"
	"github.com/arturormk/syncopate/internal/ui"
)

var version = "dev"

const usage = `Usage: syncopate [options] SOURCE DESTINATION

Copies the contents of the directory SOURCE into the directory DESTINATION,
which must exist. Run the same command again to continue an interrupted copy,
or to bring the destination up to date later.

Options:
  --delete     also delete what the source no longer has, after showing it
               and asking
  --dry-run    show what would change, and change nothing
  --checksum   compare files by contents, not by size and date (reads
               everything on both sides)
  --yes        don't ask: accept deletions and warnings
  --version    print the version
  --help       print this help

Exit status: 0 done; 1 failed or cancelled; 2 wrong usage or unsafe paths;
23, 24, 25 finished but incomplete (rsync's codes); 130 interrupted.
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	var del, dry, sum, yes, ver bool
	fs := flag.NewFlagSet("syncopate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&del, "delete", false, "")
	fs.BoolVar(&dry, "dry-run", false, "")
	fs.BoolVar(&sum, "checksum", false, "")
	fs.BoolVar(&yes, "yes", false, "")
	fs.BoolVar(&ver, "version", false, "")

	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "syncopate: "+format+"\n", a...)
		return 2
	}
	paths, err := parse(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case err != nil:
		return fail("%v\nTry syncopate --help", err)
	case ver:
		fmt.Fprintln(stdout, "syncopate", version)
		return 0
	case len(paths) != 2:
		fmt.Fprint(stderr, usage)
		return 2
	}

	bin, err := exec.LookPath("rsync")
	if err != nil {
		return fail("rsync is not installed")
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return fail("%v", err)
	}
	caps, err := rsync.Probe(bin)
	if err != nil {
		return fail("%v", err)
	}
	sys := preflight.Current()
	rep, err := preflight.Check(sys, paths[0], paths[1])
	if err != nil {
		return fail("%v", err)
	}
	if del {
		if below := rep.MountsBelow(sys); len(below) > 0 {
			return fail("other filesystems are mounted inside the destination, and --delete could erase them:\n  %s", strings.Join(below, "\n  "))
		}
	}
	if !caps.ACLs || !caps.Xattrs {
		rep.Notices = append(rep.Notices, "This rsync was built without support for ACLs or extended attributes: they are not copied.")
	}

	cfg := engine.Config{
		Src: rep.Src, Dst: rep.Dst, Rsync: bin, Caps: caps, Preflight: rep,
		DryRun: dry, Checksum: sum, Delete: del, Yes: yes, LogDir: logDir(),
	}
	tty := isTerminal(os.Stdin) && isTerminal(os.Stdout) && os.Getenv("TERM") != "dumb"
	if dry && !tty {
		// Into a pipe or a file, the preview is the complete list.
		cfg.OnChange = func(it rsync.Item) { fmt.Fprintf(stdout, "%-11s %s\n", it.Code, ui.Clean(it.Name)) }
	}
	eng := engine.Start(cfg)

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		for range sigs {
			eng.Stop()
		}
	}()

	needsApproval := false
	out := stdout
	if tty {
		if err := ui.Run(eng, rep.Src, rep.Dst, del, sum); err != nil {
			fmt.Fprintln(stderr, "syncopate: the terminal interface failed:", err)
			eng.Stop()
		}
	} else {
		if dry {
			out = stderr
		}
		needsApproval = ui.Plain(stderr, eng, 30*time.Second)
	}
	<-eng.Done()

	s := eng.Snapshot()
	if tty && dry {
		list(out, "To copy", s.Changes, s.PendingFiles)
		list(out, "To delete", s.DeleteNames, s.Deletes)
	}
	ui.Summary(out, s, rep.Src, rep.Dst)
	if needsApproval {
		fmt.Fprintln(stderr, "syncopate: this copy needs approval: run it in a terminal, or add --yes to accept the above")
	}
	switch s.Outcome {
	case engine.Completed, engine.UpToDate, engine.Previewed:
		return 0
	case engine.Interrupted:
		return 130
	case engine.Incomplete:
		if s.ExitCode != 0 {
			return s.ExitCode
		}
		return 23
	}
	return 1
}

// parse accepts options before, between and after the paths.
func parse(fs *flag.FlagSet, args []string) (paths []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return paths, nil
		}
		if used := len(args) - len(rest); used > 0 && args[used-1] == "--" {
			return append(paths, rest...), nil
		}
		paths, args = append(paths, rest[0]), rest[1:]
	}
}

func list(w io.Writer, title string, names []string, total int64) {
	if total == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s:\n", title)
	shown := names[:min(20, len(names))]
	for _, n := range shown {
		fmt.Fprintln(w, "  "+ui.Clean(n))
	}
	if more := total - int64(len(shown)); more > 0 {
		fmt.Fprintf(w, "  and %s more (send the output to a file or a pipe for the complete list)\n", ui.Count(more))
	}
}

func logDir() string {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "syncopate")
}

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
