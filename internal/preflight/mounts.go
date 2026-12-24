package preflight

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Mount is one entry of /proc/self/mountinfo.
type Mount struct {
	Dev      string // major:minor
	Point    string
	Type     string
	Source   string
	ReadOnly bool
}

// ParseMountinfo reads the format described in proc_pid_mountinfo(5).
func ParseMountinfo(text string) []Mount {
	var ms []Mount
	for _, line := range strings.Split(text, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 6 || len(r) < 2 {
			continue
		}
		m := Mount{Dev: l[2], Point: unoctal(l[4]), Type: r[0], Source: unoctal(r[1])}
		opts := l[5]
		if len(r) > 2 {
			opts += "," + r[2]
		}
		for _, o := range strings.Split(opts, ",") {
			m.ReadOnly = m.ReadOnly || o == "ro"
		}
		ms = append(ms, m)
	}
	return ms
}

// ParseFstab returns the mount points an fstab lists.
func ParseFstab(text string) []string {
	var ps []string
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[0][0] != '#' && strings.HasPrefix(f[1], "/") {
			ps = append(ps, filepath.Clean(unoctal(f[1])))
		}
	}
	return ps
}

// unoctal decodes the \040 notation of the mount tables.
func unoctal(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// within reports whether path is dir or lies below it, by name.
func within(path, dir string) bool {
	return dir == "/" || path == dir || strings.HasPrefix(path, dir+"/")
}

// mountOf finds the mount that holds path. Later mounts hide earlier ones.
func mountOf(ms []Mount, path string) Mount {
	var best Mount
	for _, m := range ms {
		if within(path, m.Point) && len(m.Point) >= len(best.Point) {
			best = m
		}
	}
	return best
}

// unmounted returns the fstab mount point above path that is not mounted.
func unmounted(fstab []string, ms []Mount, path string) string {
	for _, p := range fstab {
		if p == "/" || !within(path, p) {
			continue
		}
		found := false
		for _, m := range ms {
			found = found || m.Point == p
		}
		if !found {
			return p
		}
	}
	return ""
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}
