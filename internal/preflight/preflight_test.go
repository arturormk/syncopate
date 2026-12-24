package preflight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mountinfo = `31 1 0:27 /@ / rw,noatime shared:1 - btrfs /dev/nvme0n1p2 rw,ssd
27 31 0:5 / /dev rw,nosuid shared:2 - devtmpfs udev rw
40 31 8:17 / /mnt/backup rw,relatime shared:3 - btrfs /dev/sdb1 rw,compress=zstd
41 31 8:33 / /mnt/old\040disk ro,relatime shared:4 - ext4 /dev/sdc1 ro
42 31 8:49 / /var/backups rw,relatime - ext4 /dev/sdd1 rw
`

func TestMounts(t *testing.T) {
	ms := ParseMountinfo(mountinfo)
	if len(ms) != 5 || ms[3].Point != "/mnt/old disk" || !ms[3].ReadOnly || ms[2].ReadOnly {
		t.Fatalf("%+v", ms)
	}
	for path, want := range map[string]string{
		"/mnt/backup/x": "/mnt/backup", "/mnt/backup2": "/", "/dev/sda": "/dev", "/home/a": "/"} {
		if got := mountOf(ms, path).Point; got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	fstab := ParseFstab("# c\nUUID=1 / btrfs x 0 1\nUUID=2 /mnt/backup btrfs x\nUUID=3 /mnt/projects/ btrfs x\n/swap none swap sw 0 0\n")
	if got := unmounted(fstab, ms, "/mnt/projects/work"); got != "/mnt/projects" {
		t.Errorf("got %q", got)
	}
	if got := unmounted(fstab, ms, "/mnt/backup/work"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestLocation(t *testing.T) {
	sys := System{Mounts: ParseMountinfo(mountinfo), Home: "/home/me", UID: 0}
	check := func(d string) (*Report, error) {
		r := &Report{Dst: d, DstMount: mountOf(sys.Mounts, d)}
		return r, r.location(sys)
	}
	for _, d := range []string{"/", "/etc", "/etc/x", "/usr/local/x", "/boot", "/dev/shm2", "/home", "/home/me",
		"/mnt", "/media", "/var/lib", "/root"} {
		if _, err := check(d); err == nil {
			t.Errorf("%s accepted", d)
		}
	}
	for _, d := range []string{"/mnt/backup", "/mnt/backup/work", "/var/backups/x", "/home/me/copy", "/srv/x"} {
		if r, err := check(d); err != nil || len(r.Confirm) > 0 {
			t.Errorf("%s: %v %v", d, err, r.Confirm)
		}
	}
	// The disk is not mounted: the directory is on the system disk.
	if r, err := check("/mnt/projects/work"); err != nil || len(r.Confirm) != 1 {
		t.Errorf("%v %v", err, r.Confirm)
	}
}

func TestCheckPaths(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) string {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, inner, b := mk("a"), mk("a/inner"), mk("b")
	link, file := filepath.Join(root, "link"), filepath.Join(root, "file")
	os.Symlink(a, link)
	os.WriteFile(file, nil, 0o644)
	sys := Current()

	for _, c := range []struct{ src, dst, want string }{
		{a, a, "same directory"},
		{a, link, "same directory"},
		{a, inner, "inside the source"},
		{link, inner, "inside the source"},
		{inner, a, "inside the destination"},
		{a, file, "not a directory"},
		{a, "/dev/null", "is a device"},
		{a, filepath.Join(root, "none"), "mkdir -p"},
		{filepath.Join(root, "none"), b, "does not exist"},
		{a, "", "empty"},
		{a, "/proc", "refusing"},
	} {
		if _, err := Check(sys, c.src, c.dst); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s → %s: got %v, want %q", c.src, c.dst, err, c.want)
		}
	}
	r, err := Check(sys, a+"/", b)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Recheck(); err != nil {
		t.Error(err)
	}
	os.Rename(b, b+"2")
	mk("b")
	if r.Recheck() == nil {
		t.Error("a replaced destination went unnoticed")
	}
}
