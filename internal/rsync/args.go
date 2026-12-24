// Package rsync knows how to invoke the installed rsync and how to read what
// it prints. It holds no state about a transfer and knows nothing of the UI.
package rsync

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// PartialDir is where rsync keeps an interrupted file, inside the directory
// the file belongs to. rsync excludes directories of this name by itself.
const PartialDir = ".syncopate-partial"

// Options selects the kind of run.
type Options struct {
	DryRun   bool
	Checksum bool
	// Delete removes destination entries the source doesn't have.
	Delete bool
	// MaxDelete caps deletions when Delete is set and it is positive.
	MaxDelete int64
	// Resume makes rsync use saved partial files. For local copies rsync
	// otherwise ignores them and starts each file again.
	Resume bool
	// Caps are the optional features this rsync was built with.
	Caps Caps
}

// Args builds the argument list. Both paths must be absolute, so rsync cannot
// take them for an option or for a remote host:path.
func Args(o Options, src, dst string) []string {
	a := []string{"-aHS", "--numeric-ids"}
	if o.Caps.ACLs {
		a = append(a, "-A")
	}
	if o.Caps.Xattrs {
		a = append(a, "-X")
	}
	a = append(a,
		"-8", "--no-h", "--outbuf=L", // raw names, plain numbers, prompt output
		"--no-inc-recursive", // the whole list first, so counters are stable
		"--partial-dir="+PartialDir,
		"--out-format=@%i %l %n",
	)
	if o.DryRun {
		a = append(a, "--dry-run")
	} else {
		a = append(a, "--info=progress2")
	}
	if o.Checksum {
		a = append(a, "--checksum")
	}
	if o.Resume {
		a = append(a, "--no-whole-file")
	}
	if o.Delete {
		// Deleting first frees the space the new files may need.
		a = append(a, "--delete-before", "--filter=P /lost+found")
		if o.MaxDelete > 0 {
			a = append(a, "--max-delete="+strconv.FormatInt(o.MaxDelete, 10))
		}
	}
	return append(a, "--", slash(src), slash(dst))
}

func slash(p string) string { return strings.TrimRight(p, "/") + "/" }

// Env is the environment for rsync: a fixed locale, and none of the RSYNC_*
// variables that would change its behaviour.
func Env() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "RSYNC_") || strings.HasPrefix(kv, "LC_") ||
			strings.HasPrefix(kv, "LANG") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C")
}

// Caps are optional rsync features.
type Caps struct {
	Version      string
	ACLs, Xattrs bool
}

var versionRE = regexp.MustCompile(`rsync\s+version\s+v?(\d+)\.(\d+)(\S*)`)

// Probe asks the rsync at path for its version and features.
func Probe(path string) (Caps, error) {
	cmd := exec.Command(path, "--version")
	cmd.Env = Env()
	out, err := cmd.Output()
	if err != nil {
		return Caps{}, fmt.Errorf("cannot run %s: %w", path, err)
	}
	return parseVersion(string(out))
}

func parseVersion(out string) (Caps, error) {
	m := versionRE.FindStringSubmatch(out)
	if m == nil {
		return Caps{}, fmt.Errorf("this does not look like rsync (openrsync is not supported)")
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	c := Caps{Version: m[1] + "." + m[2] + m[3]}
	if major < 3 || major == 3 && minor < 1 {
		return c, fmt.Errorf("rsync %s is too old: version 3.1 or newer is needed", c.Version)
	}
	c.ACLs = strings.Contains(out, " ACLs") && !strings.Contains(out, "no ACLs")
	c.Xattrs = strings.Contains(out, " xattrs") && !strings.Contains(out, "no xattrs")
	return c, nil
}
