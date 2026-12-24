package engine

import (
	"bytes"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arturormk/syncopate/internal/rsync"
)

type fixture struct {
	t        *testing.T
	src, dst string
	bin      string
	caps     rsync.Caps
}

func setup(t *testing.T) *fixture {
	bin, err := exec.LookPath("rsync")
	if err != nil {
		t.Skip("rsync is not installed")
	}
	caps, err := rsync.Probe(bin)
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	f := &fixture{t, filepath.Join(root, "src"), filepath.Join(root, "dst"), bin, caps}
	f.must(os.Mkdir(f.src, 0o755))
	f.must(os.Mkdir(f.dst, 0o755))
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(path string, size int) {
	f.t.Helper()
	b := make([]byte, size)
	rand.Read(b)
	f.must(os.MkdirAll(filepath.Dir(path), 0o755))
	f.must(os.WriteFile(path, b, 0o644))
}

// slow limits rsync's speed, in kB/s.
func (f *fixture) slow(kbps string) string {
	p := filepath.Join(f.t.TempDir(), "rsync")
	f.must(os.WriteFile(p, []byte("#!/bin/sh\nexec "+f.bin+" --bwlimit="+kbps+" \"$@\"\n"), 0o755))
	return p
}

func (f *fixture) start(mod func(*Config)) *Engine {
	c := Config{Src: f.src, Dst: f.dst, Rsync: f.bin, Caps: f.caps}
	if mod != nil {
		mod(&c)
	}
	return Start(c)
}

func (f *fixture) run(want Outcome, mod func(*Config)) Snapshot {
	f.t.Helper()
	e := f.start(mod)
	select {
	case <-e.Done():
	case <-time.After(time.Minute):
		e.Kill()
		f.t.Fatal("timed out")
	}
	s := e.Snapshot()
	if s.Outcome != want {
		f.t.Fatalf("outcome %d, want %d: %s %v", s.Outcome, want, s.Detail, s.Errors)
	}
	return s
}

// same has an independent rsync compare both sides by contents and attributes.
func (f *fixture) same() {
	f.t.Helper()
	cmd := exec.Command(f.bin, "-aHAXnic", "--delete", "--numeric-ids", f.src+"/", f.dst+"/")
	out, err := cmd.CombinedOutput()
	if err != nil || len(bytes.TrimSpace(out)) > 0 {
		f.t.Errorf("the copy differs: %v\n%s", err, out)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestCopyUpdateAndSync(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/a/one", 300_000)
	f.write(f.src+"/b c/ñ 漢\n\\#012 'q\" $x*", 1000)
	f.write(f.src+"/ -rf", 10)
	f.write(f.src+"/bad\xffutf", 10)
	f.write(f.src+"/empty", 0)
	f.must(os.Mkdir(f.src+"/emptydir", 0o700))
	f.must(os.Symlink("a/one", f.src+"/sym"))
	f.must(os.Link(f.src+"/a/one", f.src+"/hard"))
	f.must(os.Chmod(f.src+"/a/one", 0o640))
	_ = exec.Command("setfacl", "-m", "u:1:r", f.src+"/empty").Run()
	f.must(os.Truncate(f.src+"/empty", 5_000_000)) // sparse

	s := f.run(Completed, nil)
	f.same()
	if want := int64(300_000 + 1000 + 10 + 10 + 5_000_000); s.TotalBytes != want || s.Copied != want || s.PendingBytes != want {
		t.Errorf("total %d, copied %d, pending %d, want %d", s.TotalBytes, s.Copied, s.PendingBytes, want)
	}
	if s.TotalFiles != 5 || s.CopiedFiles != 5 || s.ErrCount != 0 {
		t.Errorf("%d files, %d copied, errors %v", s.TotalFiles, s.CopiedFiles, s.Errors)
	}
	for _, g := range s.Groups {
		if g.Done() != g.Total {
			t.Errorf("folder %q: %+v", g.Name, g)
		}
	}

	f.run(UpToDate, nil)

	// Update one, add one, remove one: without --delete the last one stays.
	f.write(f.src+"/a/one", 200_000)
	f.write(f.src+"/new", 500)
	f.must(os.Remove(f.src + "/ -rf"))
	s = f.run(Completed, nil)
	if s.UpdatedFiles != 1 || s.NewFiles != 1 || s.Before() != s.TotalBytes-200_500 {
		t.Errorf("updated %d, new %d, before %d of %d", s.UpdatedFiles, s.NewFiles, s.Before(), s.TotalBytes)
	}
	if !exists(f.dst + "/ -rf") {
		t.Fatal("deleted without --delete")
	}

	del := func(c *Config) { c.Delete = true }
	// Declining leaves it alone; so does a preview.
	e := f.start(del)
	e.Answer(false)
	<-e.Done()
	if s := e.Snapshot(); s.Outcome != Declined || s.Deletes != 1 || s.DeleteNames[0] != " -rf" || !exists(f.dst+"/ -rf") {
		t.Fatalf("declined: %+v", s)
	}
	f.run(Previewed, func(c *Config) { c.Delete, c.DryRun = true, true })
	if !exists(f.dst + "/ -rf") {
		t.Fatal("deleted in a preview")
	}
	if s := f.run(Completed, func(c *Config) { c.Delete, c.Yes = true, true }); s.Deleted != 1 {
		t.Errorf("deleted %d", s.Deleted)
	}
	f.same()
}

func TestInterruptAndResume(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/a", 2_000_000)
	f.write(f.src+"/dir/big", 40_000_000)
	f.write(f.src+"/z", 1_000_000)
	slow := func(c *Config) { c.Rsync = f.slow("6000") }

	last := 0.0
	for i := 0; i < 2; i++ {
		e := f.start(slow)
		checked := false
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			s := e.Snapshot()
			if s.Phase < Transferring {
				continue
			}
			// The progress goes on from where it was, in the whole.
			if !checked && s.Fraction() < last-0.05 {
				t.Errorf("run %d starts at %.2f, but the last one got to %.2f", i, s.Fraction(), last)
			}
			checked = true
			if s.Fraction() > last+0.1 {
				break
			}
		}
		e.Stop()
		<-e.Done()
		s := e.Snapshot()
		if s.Outcome != Interrupted || len(s.Errors) > 0 {
			t.Fatalf("outcome %d: %s %v", s.Outcome, s.Detail, s.Errors)
		}
		last = s.Fraction()
		if last < 0.1 || last > 0.95 {
			t.Fatalf("interrupted at %.2f", last)
		}
		if !exists(f.dst + "/dir/" + rsync.PartialDir + "/big") {
			t.Fatal("the unfinished file was not kept")
		}
	}

	s := f.run(Completed, nil)
	if s.Resumed < 10_000_000 || s.Copied != s.PendingBytes || s.Copied+s.Resumed != 40_000_000 {
		t.Errorf("resumed %d, copied %d of %d", s.Resumed, s.Copied, s.PendingBytes)
	}
	if exists(f.dst + "/dir/" + rsync.PartialDir) {
		t.Error("the partial directory was left behind")
	}
	f.same()
}

func TestRootKeepsOwners(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/theirs", 100)
	f.must(os.Lchown(f.src+"/theirs", 1234, 4321))
	f.run(Completed, nil)
	f.same()
	st, err := os.Lstat(f.dst + "/theirs")
	f.must(err)
	if sys := st.Sys().(*syscall.Stat_t); sys.Uid != 1234 || sys.Gid != 4321 {
		t.Errorf("owner %d:%d", sys.Uid, sys.Gid)
	}
}

func TestPause(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/big", 30_000_000)
	e := f.start(func(c *Config) { c.Rsync = f.slow("8000") })
	for e.Snapshot().Copied == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	e.TogglePause()
	time.Sleep(200 * time.Millisecond)
	a := e.Snapshot()
	time.Sleep(1500 * time.Millisecond)
	b := e.Snapshot()
	if !a.Paused || a.Copied != b.Copied {
		t.Errorf("paused %v, went from %d to %d", a.Paused, a.Copied, b.Copied)
	}
	e.Stop() // while paused
	select {
	case <-e.Done():
	case <-time.After(10 * time.Second):
		e.Kill()
		t.Fatal("a paused copy cannot be stopped")
	}
	if s := e.Snapshot(); s.Outcome != Interrupted {
		t.Errorf("outcome %d", s.Outcome)
	}
}

func TestPauseAndContinue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/big", 24_000_000)
	f.write(f.src+"/small", 1000)
	e := f.start(func(c *Config) { c.Rsync = f.slow("8000") })
	for deadline := time.Now().Add(20 * time.Second); e.Snapshot().Copied == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.Kill()
			t.Fatal("nothing was copied")
		}
	}
	e.TogglePause()
	if !e.Snapshot().Paused {
		t.Fatal("not paused")
	}
	const pause = 2 * time.Second
	time.Sleep(pause)
	e.TogglePause()
	if e.Snapshot().Paused {
		t.Fatal("still paused")
	}
	select {
	case <-e.Done():
	case <-time.After(30 * time.Second):
		e.Kill()
		t.Fatal("the copy did not go on after the pause")
	}
	s := e.Snapshot()
	if s.Outcome != Completed || s.Copied != 24_001_000 || s.CopiedFiles != 2 {
		t.Errorf("outcome %d: %s; copied %d in %d files", s.Outcome, s.Detail, s.Copied, s.CopiedFiles)
	}
	// The pause is in the elapsed time, but not in the time spent copying.
	if e.copyTime <= 0 || e.copyTime > s.Elapsed-pause {
		t.Errorf("copying took %v of %v, with a pause of %v", e.copyTime, s.Elapsed, pause)
	}
	f.same()
}

func TestDeletionIsCappedAtWhatWasApproved(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/keep", 10)
	f.write(f.dst+"/x1", 10)
	e := f.start(func(c *Config) { c.Delete = true })
	for e.Snapshot().Phase != Review {
		time.Sleep(10 * time.Millisecond)
	}
	f.write(f.dst+"/x2", 10)
	f.write(f.dst+"/x3", 10)
	e.Answer(true)
	<-e.Done()
	left, _ := filepath.Glob(f.dst + "/x*")
	if s := e.Snapshot(); s.Outcome != Incomplete || s.ExitCode != 25 || len(left) != 2 {
		t.Errorf("outcome %d, code %d, left %v", s.Outcome, s.ExitCode, left)
	}
}

func TestDeleteRefusesEmptySource(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.dst+"/precious", 10)
	f.run(Failed, func(c *Config) { c.Delete, c.Yes = true, true })
	if !exists(f.dst + "/precious") {
		t.Fatal("gone")
	}
}

func TestUnreadableFilesAreNotSuccess(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	f := setup(t)
	f.write(f.src+"/good", 10)
	f.write(f.src+"/secret", 10)
	f.write(f.src+"/shut/x", 10)
	f.write(f.dst+"/extra", 10)
	f.must(os.Chmod(f.src+"/secret", 0))
	f.must(os.Chmod(f.src+"/shut", 0))
	defer os.Chmod(f.src+"/shut", 0o755)
	s := f.run(Incomplete, func(c *Config) { c.Delete, c.Yes, c.LogDir = true, true, f.t.TempDir() })
	if s.ExitCode != 23 || !strings.Contains(s.Detail, "Permission") || !exists(s.ErrLog) {
		t.Errorf("%d %q %q", s.ExitCode, s.Detail, s.ErrLog)
	}
	if !exists(f.dst+"/good") || !exists(f.dst+"/extra") {
		t.Error("the readable file must be copied, and nothing deleted when the source has errors")
	}
}

func TestChecksumFindsHiddenChange(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/x", 1000)
	f.run(Completed, nil)
	st, _ := os.Stat(f.src + "/x")
	f.write(f.src+"/x", 1000)
	f.must(os.Chtimes(f.src+"/x", st.ModTime(), st.ModTime()))
	f.run(UpToDate, nil)
	if s := f.run(Completed, func(c *Config) { c.Checksum = true }); s.CopiedFiles != 1 || s.Done() != 1000 {
		t.Errorf("%+v", s)
	}
	f.same()
}

func TestBrokenRsync(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.src+"/x", 10)
	script := func(body string) func(*Config) {
		p := filepath.Join(t.TempDir(), "rsync")
		f.must(os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
		return func(c *Config) { c.Rsync = p }
	}
	f.run(Failed, script("kill -9 $$"))
	f.run(Failed, script("exit 12"))
	f.run(Failed, func(c *Config) { c.Rsync = "/nonexistent" })
	// Nonsense on the output and exit 0: rsync's status decides, and the
	// nonsense is reported.
	s := f.run(Completed, script(`echo '@>f+++++++++ 10 x'; echo '%%% 12 garbage'; printf '\001\002\r\r'`))
	if s.ErrCount == 0 {
		t.Error("the garbage went unnoticed")
	}
}

func TestOneAtATime(t *testing.T) {
	t.Parallel()
	f := setup(t)
	l, err := lockDir(f.dst)
	f.must(err)
	defer l.Close()
	f.write(f.src+"/x", 10)
	f.run(Failed, nil)
}

// A full disk needs a small filesystem: a tmpfs in a user namespace.
func TestFullDisk(t *testing.T) {
	if os.Getenv("SYNCOPATE_FULL_DISK") == "" {
		cmd := exec.Command("unshare", "-rm", "sh", "-c",
			`mount -t tmpfs -o size=5M none "$1" && SYNCOPATE_FULL_DISK="$1" exec "$2" -test.run '^TestFullDisk$' -test.v`,
			"sh", t.TempDir(), os.Args[0])
		out, err := cmd.CombinedOutput()
		if !strings.Contains(string(out), "=== RUN") {
			t.Skipf("no user namespaces: %s", out)
		}
		if err != nil {
			t.Fatalf("%s", out)
		}
		return
	}
	f := setup(t)
	f.dst = os.Getenv("SYNCOPATE_FULL_DISK")
	f.write(f.src+"/big", 9_000_000)
	if s := f.run(Failed, nil); !strings.Contains(s.Detail, "full") {
		t.Errorf("%q", s.Detail)
	}
}

func TestUnreadableForeignEntriesComeFirst(t *testing.T) {
	var l []Foreign
	for i := 0; i < 30; i++ {
		l = addForeign(l, Foreign{Path: strconv.Itoa(i), Unreadable: i == 20 || i == 25}, 0)
	}
	if len(l) != foreignLen || l[0].Path != "20" || l[1].Path != "25" || l[2].Path != "0" {
		t.Errorf("%+v", l)
	}
}

func TestMeter(t *testing.T) {
	var m meter
	for i := int64(1); i <= 7; i++ {
		m.sample(i*100, time.Second)
	}
	if _, ok := m.eta(1000); ok {
		t.Error("an ETA from too little data")
	}
	m.sample(800, time.Second)
	if d, ok := m.eta(1000); !ok || d != 10*time.Second {
		t.Error(d, ok)
	}
	for i := 0; i < 700; i++ {
		m.sample(800, time.Second)
	}
	if _, ok := m.eta(1000); ok || len(m.Smooth) != historyLen {
		t.Error("an ETA while nothing moves")
	}
}
