// Package sound plays a rhythm whose tempo follows the transfer. The notes are
// computed here and piped to an audio player of the system, if it has one, so
// Syncopate needs no audio library.
package sound

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Programs that play raw samples from their standard input. The first is for
// PulseAudio and PipeWire, the second for ALSA. Short buffers, so that the
// rhythm follows what is on the screen.
var players = [][]string{
	{"pacat", "--playback", "--raw", "--format=s16le", "--channels=1", "--rate=" + strconv.Itoa(rate),
		"--latency-msec=100", "--client-name=syncopate"},
	{"aplay", "-q", "-t", "raw", "-f", "S16_LE", "-c", "1", "-r", strconv.Itoa(rate), "--buffer-time=150000"},
}

// Player is a rhythm being played. It is silent until given a tempo.
type Player struct {
	tempo  atomic.Uint64 // the bits of a float64
	rhythm atomic.Int32
	failed atomic.Bool
	cancel context.CancelFunc
}

// Start looks for a way to play and begins.
func Start() *Player {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Player{cancel: cancel}
	go p.run(ctx)
	return p
}

// SetTempo sets the beats per minute; 0 is silence.
func (p *Player) SetTempo(bpm float64) { p.tempo.Store(math.Float64bits(bpm)) }

// SetRhythm chooses one of Rhythms, by index.
func (p *Player) SetRhythm(i int) { p.rhythm.Store(int32(i)) }

// Failed tells whether there turned out to be no way to play.
func (p *Player) Failed() bool { return p.failed.Load() }

// Stop silences the player at once, for good.
func (p *Player) Stop() { p.cancel() }

func (p *Player) run(ctx context.Context) {
	b := newBand(uint64(time.Now().UnixNano()))
	for _, args := range players {
		if bin, err := exec.LookPath(args[0]); err == nil {
			p.stream(ctx, b, bin, args[1:])
		}
		if ctx.Err() != nil {
			return
		}
	}
	p.failed.Store(true)
}

// stream plays until told to stop or until the program gives up.
func (p *Player) stream(ctx context.Context, b *band, bin string, args []string) {
	r, w, err := os.Pipe()
	if err != nil {
		return
	}
	defer w.Close()
	// By default a pipe holds more than a second of sound.
	unix.FcntlInt(w.Fd(), unix.F_SETPIPE_SZ, 4096)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	asDesktopUser(cmd)
	err = cmd.Start()
	r.Close()
	if err != nil {
		return
	}
	// The player takes the samples as it plays them, which sets the pace.
	samples := make([]int16, 512)
	buf := make([]byte, 0, 2*len(samples))
	for err == nil {
		b.change(int(p.rhythm.Load()))
		b.fill(samples, math.Float64frombits(p.tempo.Load()))
		buf = buf[:0]
		for _, s := range samples {
			buf = binary.LittleEndian.AppendUint16(buf, uint16(s))
		}
		_, err = w.Write(buf)
	}
	cmd.Wait()
}

// asDesktopUser makes the player run as whoever called sudo, since the sound
// server belongs to their session and doesn't take connections from root.
func asDesktopUser(cmd *exec.Cmd) {
	uid, err1 := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	gid, err2 := strconv.ParseUint(os.Getenv("SUDO_GID"), 10, 32)
	if os.Geteuid() != 0 || err1 != nil || err2 != nil || uid == 0 {
		return
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR=/run/user/"+strconv.FormatUint(uid, 10))
}
