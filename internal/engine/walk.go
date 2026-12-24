package engine

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/arturormk/syncopate/internal/rsync"
)

// Foreign is a source entry that belongs to another user.
type Foreign struct {
	Path  string // absolute
	Owner string
	// Unreadable means that this user cannot copy its contents.
	Unreadable bool
}

const foreignLen = 10 // how many of them are kept to show

// addForeign keeps the first entries, with the unreadable ones ahead: those
// are the ones that would be missing from the copy. It returns a new slice when
// it reorders, since snapshots share the old one.
func addForeign(list []Foreign, f Foreign, uid uint32) []Foreign {
	at := len(list)
	if f.Unreadable {
		at = 0
		for at < len(list) && list[at].Unreadable {
			at++
		}
	}
	if at >= foreignLen {
		return list
	}
	f.Owner = ownerName(uid)
	out := append(append(append([]Foreign(nil), list[:at]...), f), list[at:]...)
	return out[:min(len(out), foreignLen)]
}

// ownerName is the name for a user id, or the number if it has none here.
func ownerName(uid uint32) string {
	id := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(id); err == nil {
		return u.Username
	}
	return id
}

// RootGroup names the files that sit directly in the source directory.
const RootGroup = "."

// groupOf is the top-level folder a relative name belongs to.
func groupOf(name string) string {
	if i := strings.IndexByte(name, '/'); i >= 0 {
		return name[:i]
	}
	return RootGroup
}

// walk measures the source: the size of the whole operation, however much of
// it has been copied before. Like rsync, it takes files before folders, both
// sorted, and counts hard-linked data once.
func (e *Engine) walk(ctx context.Context) error {
	type inode struct{ dev, ino uint64 }
	seen := map[inode]bool{}
	uid := uint32(os.Getuid())

	check := func(path string, info os.FileInfo) {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid == uid || uid == 0 {
			return
		}
		f := Foreign{Path: path}
		if info.IsDir() || info.Mode().IsRegular() {
			f.Unreadable = unix.Access(path, unix.R_OK) != nil
		}
		e.update(func(s *Snapshot) {
			s.ForeignCount++
			if f.Unreadable {
				s.ForeignUnreadable++
			}
			s.Foreign = addForeign(s.Foreign, f, st.Uid)
		})
	}
	// rsync copies the attributes of the source directory itself, too.
	if info, err := os.Stat(e.cfg.Src); err == nil {
		check(e.cfg.Src, info)
	}

	var dir func(path, group string) error
	dir = func(path, group string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			e.update(func(s *Snapshot) { s.Unreadable++ })
		}
		var subdirs []string
		var files, bytes, count, special int64
		for _, d := range entries {
			info, err := d.Info()
			if err != nil {
				continue // it has just disappeared
			}
			count++
			st, _ := info.Sys().(*syscall.Stat_t)
			if !(d.IsDir() && d.Name() == rsync.PartialDir) {
				check(filepath.Join(path, d.Name()), info)
			}
			switch mode := info.Mode(); {
			case mode.IsDir():
				if d.Name() == rsync.PartialDir {
					count--
				} else {
					subdirs = append(subdirs, d.Name())
				}
			case mode.IsRegular():
				if st != nil && st.Nlink > 1 {
					id := inode{uint64(st.Dev), st.Ino}
					if seen[id] {
						continue
					}
					seen[id] = true
				}
				files++
				bytes += info.Size()
			case mode&(os.ModeDevice|os.ModeCharDevice) != 0:
				special++
			}
		}
		e.update(func(s *Snapshot) {
			s.SrcEntries += count
			s.TotalFiles += files
			s.TotalBytes += bytes
			s.Devices += special
			if files > 0 {
				e.group(group).Total += bytes
			}
		})
		for _, name := range subdirs {
			g := group
			if path == e.cfg.Src {
				g = name
			}
			if err := dir(filepath.Join(path, name), g); err != nil {
				return err
			}
		}
		return nil
	}
	return dir(e.cfg.Src, RootGroup)
}
