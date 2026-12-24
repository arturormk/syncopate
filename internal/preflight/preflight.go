// Package preflight decides whether a source and destination are safe to use,
// before anything is written.
package preflight

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ID identifies a directory regardless of its path.
type ID struct{ Dev, Ino uint64 }

// Report is the result of a successful check.
type Report struct {
	Src, Dst     string // absolute, with symbolic links resolved
	srcID, dstID ID
	DstMount     Mount
	// Confirm lists doubts the user has to accept before writing.
	Confirm []string
	// Notices are worth knowing but don't need an answer.
	Notices []string
}

// System is the machine state the checks consult.
type System struct {
	Mounts []Mount
	Fstab  []string
	Home   string
	UID    int
}

// Current reads the state of this machine.
func Current() System {
	home, _ := os.UserHomeDir()
	return System{
		Mounts: ParseMountinfo(readFile("/proc/self/mountinfo")),
		Fstab:  ParseFstab(readFile("/etc/fstab")),
		Home:   home,
		UID:    os.Getuid(),
	}
}

var (
	// Never a destination, whatever is mounted there.
	forbidden = []string{"/boot", "/dev", "/etc", "/proc", "/sys"}
	// Not a destination unless a separate disk is mounted inside.
	system = []string{"/bin", "/lib", "/lib32", "/lib64", "/libx32", "/opt", "/root", "/run", "/sbin", "/snap", "/usr", "/var"}
	// Where disks get mounted; writing here with no disk mounted is a mistake.
	mountAreas = []string{"/mnt", "/media", "/run/media"}
	pseudo     = map[string]bool{"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
		"cgroup": true, "cgroup2": true, "securityfs": true, "debugfs": true, "tracefs": true,
		"efivarfs": true, "configfs": true, "pstore": true, "bpf": true, "mqueue": true,
		"hugetlbfs": true, "autofs": true, "squashfs": true, "iso9660": true}
	poor = map[string]bool{"vfat": true, "msdos": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true}
)

// Check validates the two paths. An error means the copy must not go ahead.
func Check(sys System, src, dst string) (*Report, error) {
	s, sid, err := directory(sys, "source", src)
	if err != nil {
		return nil, err
	}
	d, did, err := directory(sys, "destination", dst)
	if err != nil {
		return nil, err
	}
	r := &Report{Src: s, Dst: d, srcID: sid, dstID: did, DstMount: mountOf(sys.Mounts, d)}

	if sid == did {
		return nil, fmt.Errorf("source and destination are the same directory: %s", d)
	}
	if contains(sid, d) {
		return nil, fmt.Errorf("the destination %s is inside the source %s, so the copy would copy itself", d, s)
	}
	if contains(did, s) {
		return nil, fmt.Errorf("the source %s is inside the destination %s, so the copy could overwrite its own source", s, d)
	}
	if err := unix.Access(s, unix.R_OK|unix.X_OK); err != nil {
		return nil, fmt.Errorf("cannot read the source %s: %w", s, err)
	}
	if err := r.location(sys); err != nil {
		return nil, err
	}
	if r.DstMount.ReadOnly {
		return nil, fmt.Errorf("the destination %s is on a filesystem mounted read-only (%s)", d, r.DstMount.Point)
	}
	if err := unix.Access(d, unix.W_OK|unix.X_OK); err != nil {
		return nil, fmt.Errorf("cannot write to the destination %s: %w", d, err)
	}

	switch t := r.DstMount.Type; {
	case t == "tmpfs" || t == "ramfs":
		r.Confirm = append(r.Confirm, "The destination is in memory ("+t+"): the copy will be gone after a reboot.")
	case poor[t]:
		r.Confirm = append(r.Confirm, "The destination filesystem ("+t+") may not keep owners, permissions, links or extended attributes.")
	}
	if sid.Dev == did.Dev {
		r.Notices = append(r.Notices, "Source and destination are on the same filesystem: this copy won't survive a failure of that disk.")
	}
	if sys.UID != 0 {
		r.Notices = append(r.Notices, "Only root can copy system extended attributes, such as file capabilities. This rarely matters for personal files.")
	}
	return r, nil
}

// location refuses system directories and spots a missing backup disk.
func (r *Report) location(sys System) error {
	d, mp := r.Dst, r.DstMount.Point
	refuse := func(why string) error {
		return fmt.Errorf("refusing to write to %s: %s", d, why)
	}
	if pseudo[r.DstMount.Type] {
		return refuse("it is on a " + r.DstMount.Type + " filesystem, which doesn't store ordinary files")
	}
	for _, p := range forbidden {
		if within(d, p) {
			return refuse("it is part of the operating system")
		}
	}
	if d == "/" {
		return refuse("it is the root of the running system")
	}
	if d == "/home" || sys.Home != "" && d == filepath.Clean(sys.Home) {
		return refuse("it is a home directory in use; choose a directory inside it")
	}
	for _, p := range mountAreas {
		if d == p && mp != p {
			return refuse("this is where disks are mounted; choose a mounted disk inside it")
		}
	}
	// A mount deeper than the system directory is a disk of its own.
	for _, p := range system {
		if within(d, p) && !(within(mp, p) && mp != p) && !(sys.UID != 0 && within(d, "/var/tmp")) {
			return refuse("it is part of the operating system")
		}
	}
	for _, p := range mountAreas {
		if within(d, p) && !within(mp, p) {
			r.Confirm = append(r.Confirm, fmt.Sprintf(
				"No disk is mounted at %s: the data would go to the filesystem of %s (%s). Is the backup disk connected and mounted?",
				d, mp, r.DstMount.Source))
			break
		}
	}
	return nil
}

// MountsBelow lists filesystems mounted inside the destination: deleting
// there would reach into other disks.
func (r *Report) MountsBelow(sys System) []string {
	var ps []string
	for _, m := range sys.Mounts {
		if m.Point != r.Dst && within(m.Point, r.Dst) {
			ps = append(ps, m.Point)
		}
	}
	return ps
}

// Recheck fails if either path now leads to a different directory, as when a
// disk was unmounted while the user was deciding.
func (r *Report) Recheck() error {
	for _, c := range []struct {
		what, path string
		id         ID
	}{{"source", r.Src, r.srcID}, {"destination", r.Dst, r.dstID}} {
		id, _, err := stat(c.path)
		if err != nil {
			return fmt.Errorf("the %s is no longer available: %w", c.what, err)
		}
		if id != c.id {
			return fmt.Errorf("the %s %s changed since it was checked; was a disk unmounted?", c.what, c.path)
		}
	}
	return nil
}

// Free returns the bytes available to this user in the destination.
func (r *Report) Free() (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(r.Dst, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * st.Bsize, nil
}

func directory(sys System, what, path string) (string, ID, error) {
	abs, err := filepath.Abs(path)
	if path == "" || err != nil {
		return "", ID{}, fmt.Errorf("the %s path is empty or invalid", what)
	}
	// First, so that the advice is to mount the disk, not to create a directory.
	// Stat triggers an automounter, if there is one.
	_, statErr := os.Stat(abs)
	real, evalErr := filepath.EvalSymlinks(abs)
	for _, p := range []string{abs, real} {
		if m := unmounted(sys.Fstab, sys.Mounts, p); p != "" && m != "" {
			return "", ID{}, fmt.Errorf("the %s %s belongs to %s, which is in /etc/fstab but is not mounted\n  mount it first: mount %s", what, abs, m, m)
		}
	}
	if os.IsNotExist(statErr) {
		msg := fmt.Sprintf("the %s %s does not exist", what, abs)
		if what == "destination" {
			parent := filepath.Dir(abs)
			for {
				if _, err := os.Stat(parent); err == nil || parent == "/" {
					break
				}
				parent = filepath.Dir(parent)
			}
			msg += fmt.Sprintf("\n  it would be on the filesystem mounted at %s; if that is the right disk, create it:\n  mkdir -p %s",
				mountOf(sys.Mounts, parent).Point, quote(abs))
		}
		return "", ID{}, fmt.Errorf("%s", msg)
	}
	if statErr != nil {
		return "", ID{}, fmt.Errorf("cannot use the %s: %w", what, statErr)
	}
	if evalErr != nil {
		return "", ID{}, fmt.Errorf("cannot use the %s: %w", what, evalErr)
	}
	id, st, err := stat(real)
	if err != nil {
		return "", ID{}, err
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		return real, id, nil
	case syscall.S_IFBLK, syscall.S_IFCHR:
		msg := fmt.Sprintf("the %s %s is a device, not a directory", what, real)
		dev := fmt.Sprintf("%d:%d", unix.Major(uint64(st.Rdev)), unix.Minor(uint64(st.Rdev)))
		for _, m := range sys.Mounts {
			if m.Dev == dev || m.Source == real {
				msg += "\n  its filesystem is mounted at " + m.Point
				break
			}
		}
		return "", ID{}, fmt.Errorf("%s", msg)
	}
	return "", ID{}, fmt.Errorf("the %s %s is not a directory", what, real)
}

func stat(path string) (ID, *syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return ID{}, nil, fmt.Errorf("%s: %w", path, err)
	}
	return ID{uint64(st.Dev), st.Ino}, &st, nil
}

// contains reports whether path lies below the directory id. It compares
// identities, not names, so bind mounts don't fool it.
func contains(id ID, path string) bool {
	for path != "/" {
		path = filepath.Dir(path)
		if p, _, err := stat(path); err == nil && p == id {
			return true
		}
	}
	return false
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
