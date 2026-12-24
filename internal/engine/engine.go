// Package engine plans and runs one copy: it measures the source, asks rsync
// what would change, lets rsync do it, and keeps an account of the progress.
//
// Progress always refers to the whole source. What the destination already
// holds counts as done, so a resumed copy carries on where it was, and no
// record of earlier runs is needed.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/arturormk/syncopate/internal/preflight"
	"github.com/arturormk/syncopate/internal/rsync"
)

// Phase is what the engine is doing.
type Phase int

const (
	Scanning     Phase = iota // measuring the source and comparing
	Review                    // waiting for the user's approval
	Preparing                 // rsync is building its file list
	Deleting                  // removing what the source no longer has
	Transferring              // copying data
	Finishing                 // rsync's last metadata updates
	Flushing                  // the kernel is writing its cache to the disk
	Finished
)

func (p Phase) String() string {
	return [...]string{"Scanning", "Review", "Preparing", "Deleting", "Transferring",
		"Finishing", "Flushing to disk", "Finished"}[p]
}

// Outcome is how a run ended.
type Outcome int

const (
	Pending     Outcome = iota
	Completed           // rsync succeeded and the data is on the disk
	UpToDate            // there was nothing to do
	Previewed           // --dry-run
	Incomplete          // finished, but some files were not copied
	Interrupted         // stopped by the user; can be resumed
	Declined            // the user did not approve the plan
	Failed
)

// Group is the progress of one top-level folder.
type Group struct {
	Name    string
	Total   int64 // bytes in the source
	Pending int64 // bytes that were missing when this run started
	Copied  int64 // bytes copied by this run
}

// Before is what the destination already held.
func (g Group) Before() int64 { return max(0, g.Total-max(g.Pending, g.Copied)) }

// Done is the folder's progress, never above its total.
func (g Group) Done() int64 { return min(g.Total, g.Before()+g.Copied) }

const sampleLen = 2000

// Snapshot is a consistent copy of the engine's state.
type Snapshot struct {
	Phase            Phase
	Outcome          Outcome
	Stopping, Paused bool
	Started          time.Time
	PhaseStarted     time.Time
	Elapsed          time.Duration
	Detail           string // why it failed, in plain words
	ExitCode         int    // rsync's
	Resumed          int64  // bytes reused from interrupted files
	ReadBytes        int64  // read for --checksum comparison
	Dirty            int64  // machine-wide unwritten cache, while flushing
	DeletionsSkipped bool

	// The source.
	SrcEntries, TotalFiles, TotalBytes int64
	Unreadable, Devices                int64
	// Entries of other users, whose ownership only root can copy.
	ForeignCount, ForeignUnreadable int64
	Foreign                         []Foreign // the first ones

	// The plan.
	PendingFiles, PendingBytes int64 // bytes don't include Resumed
	NewFiles, UpdatedFiles     int64
	OtherChanges               int64 // folders, links and metadata
	Deletes, DeleteBytes       int64
	SpaceNeeded, SpaceFree     int64
	Changes, DeleteNames       []string // the first ones
	Confirm, Notices           []string
	HeavyDelete                bool

	// The run.
	Copied, CopiedFiles, Deleted int64
	ToCheck, Entries             int64
	File                         string
	FileSize, FileDone           int64
	Verifying                    bool // rereading the kept part of a file
	Speed, Peak, Average         float64
	History                      []float64
	ETA                          time.Duration
	HasETA                       bool

	Groups   []Group // in source order
	Active   string  // the group being copied
	Errors   []string
	ErrCount int
	ErrLog   string
}

// Before is what the destination already held when the run started. If more
// was copied than planned, less had been there than it seemed.
func (s *Snapshot) Before() int64 { return max(0, s.TotalBytes-max(s.PendingBytes, s.Copied)) }

// Done is the progress of the whole operation, in bytes.
func (s *Snapshot) Done() int64 { return min(s.TotalBytes, s.Before()+s.Copied) }

// DoneFiles is the progress of the whole operation, in files.
func (s *Snapshot) DoneFiles() int64 {
	return min(s.TotalFiles, max(0, s.TotalFiles-s.PendingFiles)+s.CopiedFiles)
}

// Fraction is Done over the total. Only a finished copy gives 1.
func (s *Snapshot) Fraction() float64 {
	if s.Outcome == Completed || s.Outcome == UpToDate {
		return 1
	}
	if s.TotalBytes == 0 {
		return 0
	}
	return min(0.9999, float64(s.Done())/float64(s.TotalBytes))
}

// NeedsReview reports whether the plan must be approved.
func (s *Snapshot) NeedsReview() bool { return s.Deletes > 0 || len(s.Confirm) > 0 }

// Config describes the copy.
type Config struct {
	Src, Dst  string
	Rsync     string // path of the executable
	Caps      rsync.Caps
	DryRun    bool
	Checksum  bool
	Delete    bool
	Yes       bool // approve the plan without asking
	Preflight *preflight.Report
	LogDir    string // where the full error list goes, if there are errors
	// OnChange, if set, receives each planned change during the scan.
	OnChange func(rsync.Item)
}

// Engine runs one copy. Its methods are safe for concurrent use.
type Engine struct {
	cfg    Config
	cancel context.CancelFunc
	done   chan struct{}
	answer chan bool

	mu         sync.Mutex
	s          Snapshot
	groups     map[string]*Group
	order      []string
	partials   map[string]int64 // name → bytes kept from an interrupted run
	meter      meter
	pgid       int
	mainPID    int
	logFile    *os.File
	stderrTail string
	planErrors bool
	fileBase   int64         // rsync's byte count when the current file started
	rsyncBytes int64         // rsync's latest byte count
	overlap    int64         // part of it that had been copied by earlier runs
	filePart   int64         // bytes kept of the current file
	credited   int64         // already added to the current group
	copyTime   time.Duration // spent copying, without pauses or rereading
	lastClock  time.Time
}

// Start begins the run in the background.
func Start(cfg Config) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	e := &Engine{
		cfg: cfg, cancel: cancel, done: make(chan struct{}), answer: make(chan bool, 1),
		groups: map[string]*Group{}, partials: map[string]int64{},
		s: Snapshot{Started: now, PhaseStarted: now},
	}
	if cfg.Preflight != nil {
		e.s.Confirm = append(e.s.Confirm, cfg.Preflight.Confirm...)
		e.s.Notices = append(e.s.Notices, cfg.Preflight.Notices...)
	}
	go func() {
		defer close(e.done)
		stopTicks := make(chan struct{})
		go e.tick(stopTicks)
		outcome, detail := e.run(ctx)
		close(stopTicks)
		e.update(func(s *Snapshot) {
			s.Outcome, s.Detail = outcome, detail
			s.Phase, s.Paused = Finished, false
			s.Elapsed = time.Since(s.Started)
			if e.logFile != nil {
				e.logFile.Close()
			}
		})
	}()
	return e
}

// Done is closed when everything, including rsync, has ended.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Answer approves or declines the plan during Review.
func (e *Engine) Answer(yes bool) {
	select {
	case e.answer <- yes:
	default:
	}
}

// Stop interrupts the run and lets rsync keep the unfinished file.
func (e *Engine) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.s.Phase == Finished || e.s.Stopping {
		return
	}
	e.clock()
	e.s.Stopping = true
	e.cancel()
	if e.pgid > 0 {
		_ = syscall.Kill(-e.pgid, syscall.SIGINT)
		_ = syscall.Kill(-e.pgid, syscall.SIGCONT) // it may be paused
		e.s.Paused = false
	}
}

// Kill ends rsync at once. The unfinished file may be lost.
func (e *Engine) Kill() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pgid > 0 {
		_ = syscall.Kill(-e.pgid, syscall.SIGKILL)
	}
}

// TogglePause freezes or thaws rsync.
func (e *Engine) TogglePause() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pgid == 0 || e.s.Stopping || e.s.Phase < Preparing || e.s.Phase > Finishing {
		return
	}
	e.clock()
	sig := syscall.SIGSTOP
	if e.s.Paused {
		sig = syscall.SIGCONT
	}
	if syscall.Kill(-e.pgid, sig) == nil {
		e.s.Paused = !e.s.Paused
	}
}

// Snapshot returns the current state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.s
	if s.Phase != Finished {
		s.Elapsed = time.Since(s.Started)
	}
	s.Speed, s.Peak = e.meter.speed(), e.meter.Peak
	s.History = append([]float64(nil), e.meter.Smooth...)
	if e.copyTime >= time.Second { // less says nothing about the disk
		s.Average = float64(s.Copied) / e.copyTime.Seconds()
	}
	s.ETA, s.HasETA = e.meter.eta(s.TotalBytes - s.Done())
	s.Groups = make([]Group, len(e.order))
	for i, n := range e.order {
		s.Groups[i] = *e.groups[n]
	}
	// These are only appended to, so sharing their storage is safe.
	return s
}

// clock accounts for the time since its last call. It must be called, with the
// lock held, before anything it looks at changes.
func (e *Engine) clock() {
	now := time.Now()
	if e.copying() {
		e.copyTime += now.Sub(e.lastClock)
	}
	e.lastClock = now
}

func (e *Engine) copying() bool {
	return e.s.Phase == Transferring && !e.s.Paused && !e.s.Stopping && !e.s.Verifying
}

func (e *Engine) update(f func(*Snapshot)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(&e.s)
}

func (e *Engine) phase(p Phase) {
	e.update(func(s *Snapshot) { setPhase(s, p) })
}

func setPhase(s *Snapshot, p Phase) {
	if s.Phase != p {
		s.Phase, s.PhaseStarted = p, time.Now()
	}
}

// group must be called with the lock held.
func (e *Engine) group(name string) *Group {
	g := e.groups[name]
	if g == nil {
		g = &Group{Name: name}
		e.groups[name] = g
		e.order = append(e.order, name)
	}
	return g
}

func (e *Engine) run(ctx context.Context) (Outcome, string) {
	if !e.cfg.DryRun {
		lock, err := lockDir(e.cfg.Dst)
		if err != nil {
			return Failed, err.Error()
		}
		defer lock.Close()
	}

	if out, detail := e.plan(ctx); out != Pending {
		return out, detail
	}
	s := e.Snapshot()
	if e.cfg.DryRun {
		return Previewed, ""
	}
	nothing := s.PendingFiles+s.OtherChanges+s.Deletes == 0
	if nothing && !e.cfg.Checksum && !e.planErrors {
		return UpToDate, ""
	}
	if s.NeedsReview() && !e.cfg.Yes {
		e.phase(Review)
		select {
		case yes := <-e.answer:
			if !yes {
				return Declined, ""
			}
		case <-ctx.Done():
			return Declined, ""
		}
	}
	if e.cfg.Preflight != nil {
		if err := e.cfg.Preflight.Recheck(); err != nil {
			return Failed, err.Error()
		}
	}
	return e.transfer(ctx)
}

// plan measures the source and has rsync compare it with the destination.
func (e *Engine) plan(ctx context.Context) (Outcome, string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	walked := make(chan error, 1)
	go func() { walked <- e.walk(ctx) }()

	p := planner{e: e}
	code, err := e.rsync(ctx, rsync.Options{
		DryRun: true, Delete: e.cfg.Delete, Caps: e.cfg.Caps,
		// When a real run follows, it does the comparing by contents: doing it
		// here as well would read everything twice.
		Checksum: e.cfg.Checksum && e.cfg.DryRun,
	}, p.event)
	if err != nil || code != 0 && code != 23 && code != 24 {
		cancel()
	}
	werr := <-walked
	s := e.Snapshot()
	switch {
	case s.Stopping:
		return Interrupted, ""
	case err != nil:
		return Failed, err.Error()
	case code != 0 && code != 23 && code != 24:
		e.update(func(s *Snapshot) { s.ExitCode = code })
		return Failed, rsync.Explain(code, e.stderr())
	case werr != nil:
		return Failed, werr.Error()
	}
	if e.cfg.Delete && s.SrcEntries == 0 {
		return Failed, "The source is empty, so --delete would erase the whole destination. Is the source disk mounted?"
	}
	e.update(func(s *Snapshot) {
		if s.Devices > 0 && os.Getuid() != 0 {
			s.Notices = append(s.Notices, fmt.Sprintf("%d device files can only be copied by root.", s.Devices))
		}
		if s.Unreadable > 0 {
			s.Notices = append(s.Notices, fmt.Sprintf("%d folders cannot be read and won't be copied.", s.Unreadable))
		}
		if s.ErrCount > 0 && e.cfg.Delete && s.Deletes == 0 {
			s.DeletionsSkipped = true
		}
		// More to delete than files that match: probably the wrong place.
		s.HeavyDelete = s.Deletes > 0 && s.Deletes > s.TotalFiles-s.NewFiles
		s.SpaceNeeded += p.largestUpdate
		if e.cfg.Preflight != nil {
			if free, err := e.cfg.Preflight.Free(); err == nil {
				s.SpaceFree = free
				if s.SpaceNeeded > free+s.DeleteBytes {
					s.Confirm = append(s.Confirm, "There may not be enough space in the destination for this copy.")
				}
			}
		}
		// Errors met while scanning will be met, and reported, again.
		e.planErrors = s.ErrCount > 0
		if !e.cfg.DryRun {
			s.Errors, s.ErrCount = nil, 0
			e.stderrTail = ""
		}
	})
	return Pending, ""
}

// planner digests the output of the dry run.
type planner struct {
	e             *Engine
	lastDir       string
	hasPartials   bool
	largestUpdate int64
}

func (p *planner) event(ev rsync.Event) {
	it, ok := ev.(rsync.Item)
	if !ok {
		p.e.message(ev)
		return
	}
	if p.e.cfg.OnChange != nil {
		p.e.cfg.OnChange(it)
	}
	path := filepath.Join(p.e.cfg.Dst, it.Name)
	if it.Deletion() {
		var size int64
		if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
			if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Nlink == 1 {
				size = st.Size()
			}
		}
		p.e.update(func(s *Snapshot) {
			s.Deletes++
			s.DeleteBytes += size
			if len(s.DeleteNames) < sampleLen {
				s.DeleteNames = append(s.DeleteNames, it.Name)
			}
		})
		return
	}
	if !it.File() {
		p.e.update(func(s *Snapshot) { s.OtherChanges++ })
		return
	}

	dir, base := filepath.Split(path)
	if dir != p.lastDir {
		_, err := os.Lstat(dir + rsync.PartialDir)
		p.lastDir, p.hasPartials = dir, err == nil
	}
	var kept, old int64
	if p.hasPartials {
		if st, err := os.Lstat(filepath.Join(dir, rsync.PartialDir, base)); err == nil && st.Mode().IsRegular() {
			kept = min(st.Size(), it.Size)
		}
	}
	if !it.New() {
		if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
			old = st.Size()
			p.largestUpdate = max(p.largestUpdate, min(old, it.Size))
		}
	}
	p.e.update(func(s *Snapshot) {
		s.PendingFiles++
		if it.New() {
			s.NewFiles++
		} else {
			s.UpdatedFiles++
		}
		s.PendingBytes += it.Size - kept
		s.SpaceNeeded += max(0, it.Size-old-kept)
		p.e.group(groupOf(it.Name)).Pending += it.Size - kept
		if kept > 0 {
			p.e.partials[it.Name] = kept
			s.Resumed += kept
		}
		if len(s.Changes) < sampleLen {
			s.Changes = append(s.Changes, it.Name)
		}
	})
}

// transfer does the real run.
func (e *Engine) transfer(ctx context.Context) (Outcome, string) {
	e.phase(Preparing)
	s := e.Snapshot()
	code, err := e.rsync(ctx, rsync.Options{
		Checksum: e.cfg.Checksum, Resume: s.Resumed > 0, Caps: e.cfg.Caps,
		// Only what was approved: rsync gets no licence to delete if the plan
		// had nothing to delete, and a cap otherwise.
		Delete: s.Deletes > 0, MaxDelete: s.Deletes,
	}, func(ev rsync.Event) { e.progress(ev) })
	e.update(func(s *Snapshot) { s.ExitCode = code })
	s = e.Snapshot()
	switch {
	case err != nil:
		return Failed, err.Error()
	case code != 0 && s.Stopping:
		return Interrupted, ""
	case code == 23 || code == 24 || code == 25:
		e.flush(ctx)
		return Incomplete, rsync.Explain(code, e.stderr())
	case code != 0:
		return Failed, rsync.Explain(code, e.stderr())
	}
	if err := e.flush(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			return Incomplete, "rsync finished, but you interrupted the final flush: run sync before you disconnect the disk"
		}
		return Failed, "Writing the last data to the disk failed: " + err.Error()
	}
	if s.DeletionsSkipped {
		return Incomplete, "The source has errors, so nothing was deleted from the destination"
	}
	return Completed, ""
}

// progress digests the output of the real run.
func (e *Engine) progress(ev rsync.Event) {
	switch ev := ev.(type) {
	case rsync.Item:
		e.update(func(s *Snapshot) {
			e.clock()
			switch {
			case ev.Deletion():
				setPhase(s, Deleting)
				s.Deleted++
				s.File, s.FileSize, s.FileDone = ev.Name, 0, 0
			case ev.File():
				setPhase(s, Transferring)
				e.fileBase, e.filePart, e.credited = e.rsyncBytes, e.partials[ev.Name], 0
				s.File, s.FileSize, s.FileDone = ev.Name, ev.Size, 0
				s.Active = groupOf(ev.Name)
				s.Verifying = e.filePart > 0
			}
		})
	case rsync.Progress:
		e.update(func(s *Snapshot) {
			e.clock()
			if ev.FileDone {
				s.CopiedFiles, s.ToCheck, s.Entries = ev.Files, ev.ToCheck, ev.Entries
				if ev.ToCheck == 0 {
					setPhase(s, Finishing)
				}
			}
			if ev.Bytes < e.rsyncBytes || s.File == "" {
				return
			}
			e.rsyncBytes = ev.Bytes
			s.FileDone = min(s.FileSize, ev.Bytes-e.fileBase)
			// The part kept from an earlier run already counts as done.
			reused := min(s.FileDone, e.filePart)
			s.Verifying = !ev.FileDone && s.FileDone < e.filePart
			s.Copied = ev.Bytes - e.overlap - reused
			if s.Active != "" {
				fresh := s.FileDone - reused
				e.group(s.Active).Copied += fresh - e.credited
				e.credited = fresh
			}
			if ev.FileDone {
				e.overlap += reused
				e.fileBase, e.filePart, e.credited = ev.Bytes, 0, 0
			}
		})
	default:
		e.message(ev)
	}
}

// message keeps what rsync says on its standard output beyond the protocol.
func (e *Engine) message(ev rsync.Event) {
	if m, ok := ev.(rsync.Message); ok {
		e.report(string(m))
	}
}

// rsync runs the executable to its end and returns its exit status.
func (e *Engine) rsync(ctx context.Context, o rsync.Options, emit func(rsync.Event)) (int, error) {
	cmd := exec.Command(e.cfg.Rsync, rsync.Args(o, e.cfg.Src, e.cfg.Dst)...)
	cmd.Env = rsync.Env()
	cmd.Dir = "/"
	// A group of its own: the terminal's Ctrl+C must reach it through Stop.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return -1, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return -1, err
	}

	e.mu.Lock()
	if ctx.Err() != nil {
		e.mu.Unlock()
		return 20, nil
	}
	if err := cmd.Start(); err != nil {
		e.mu.Unlock()
		return -1, fmt.Errorf("cannot start rsync: %w", err)
	}
	pid := cmd.Process.Pid
	e.pgid, e.mainPID = pid, pid
	e.mu.Unlock()

	var wg sync.WaitGroup
	var readErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		readErr = rsync.Read(stdout, emit)
	}()
	go func() {
		defer wg.Done()
		_ = rsync.Read(stderr, func(ev rsync.Event) {
			if m, ok := ev.(rsync.Message); ok {
				e.report(string(m))
			}
		})
	}()
	wg.Wait()
	werr := cmd.Wait()
	// The receiver outlives the main process while it saves an unfinished
	// file. Until the group is gone, the destination is still being written.
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
		if syscall.Kill(-pid, 0) == syscall.ESRCH {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.update(func(*Snapshot) { e.pgid, e.mainPID = 0, 0 })

	var exit *exec.ExitError
	switch {
	case errors.As(werr, &exit):
		if c := exit.ExitCode(); c > 0 {
			return c, nil
		}
		return 20, nil // killed by a signal
	case werr != nil:
		return -1, werr
	case readErr != nil:
		return 0, fmt.Errorf("cannot understand rsync's output: %w", readErr)
	}
	return 0, nil
}

// report records an error or warning from rsync.
func (e *Engine) report(line string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.s.Stopping && (strings.HasPrefix(line, "rsync error: received SIG") || strings.Contains(line, "Broken pipe")) {
		return // the result of stopping it
	}
	e.s.ErrCount++
	if len(e.s.Errors) < 200 {
		e.s.Errors = append(e.s.Errors, line)
	}
	if len(e.stderrTail) < 64<<10 {
		e.stderrTail += line + "\n"
	}
	if e.logFile == nil && e.s.ErrLog == "" && e.cfg.LogDir != "" {
		if os.MkdirAll(e.cfg.LogDir, 0o700) == nil {
			name := filepath.Join(e.cfg.LogDir, "errors-"+e.s.Started.Format("20060102-150405")+"-"+strconv.Itoa(os.Getpid())+".log")
			if f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				e.logFile, e.s.ErrLog = f, name
				fmt.Fprintf(f, "source: %s\ndestination: %s\n\n", e.cfg.Src, e.cfg.Dst)
			}
		}
	}
	if e.logFile != nil {
		fmt.Fprintln(e.logFile, line)
	}
}

func (e *Engine) stderr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stderrTail
}

// flush waits until the destination filesystem has everything on the disk.
// Without it, "completed" could mean gigabytes still in memory.
func (e *Engine) flush(ctx context.Context) error {
	e.phase(Flushing)
	f, err := os.Open(e.cfg.Dst)
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() {
		defer f.Close()
		result <- unix.Syncfs(int(f.Fd()))
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// tick samples speeds and the counters the kernel keeps.
func (e *Engine) tick(stop <-chan struct{}) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		now := time.Now()
		dt := now.Sub(last)
		last = now
		e.mu.Lock()
		e.clock()
		// Rereading a kept part is not copying, nor is it a stall.
		if e.copying() {
			e.meter.sample(e.s.Copied, dt)
		}
		if e.cfg.Checksum && e.mainPID > 0 && (e.s.Phase == Scanning || e.s.Phase == Preparing) {
			e.s.ReadBytes = max(e.s.ReadBytes, readBytes(e.mainPID))
		}
		if e.s.Phase == Flushing {
			e.s.Dirty = dirtyBytes()
		}
		e.mu.Unlock()
	}
}

// readBytes is how much a process has read, from its accounting in /proc.
func readBytes(pid int) int64 {
	return field(fmt.Sprintf("/proc/%d/io", pid), "rchar:")
}

func dirtyBytes() int64 {
	return 1024 * (field("/proc/meminfo", "Dirty:") + field("/proc/meminfo", "Writeback:"))
}

func field(file, key string) int64 {
	b, _ := os.ReadFile(file)
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == key {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n
		}
	}
	return 0
}

// lockDir keeps two copies from writing to the same destination at once.
func lockDir(dir string) (io.Closer, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		f.Close()
		return nil, errors.New("another Syncopate is already writing to this destination")
	}
	return f, nil
}
