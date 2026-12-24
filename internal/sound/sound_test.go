package sound

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRhythms(t *testing.T) {
	for i, r := range rhythms {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			for _, line := range []string{r.kick, r.snare, r.rim, r.hat, r.bass, r.chord} {
				if line != "" && len(line) != len(r.tune) {
					t.Fatalf("%q is not as long as the tune", line)
				}
			}
			if len(r.tune)%r.beat != 0 || len(r.chords) == 0 {
				t.Fatal("an incomplete bar, or no chords")
			}
			for _, bpm := range []float64{30, 60, 120, 200} {
				b := newBand(1)
				b.change(i)
				out := make([]int16, 30*rate)
				for block := range slices.Chunk(out, 512) {
					b.fill(block, bpm)
				}
				if want := int(bpm / 2 * float64(r.beat)); b.step < want-1 || b.step > want+1 {
					t.Errorf("%v bpm: %d steps in half a minute, want %d", bpm, b.step, want)
				}
				var peak int16
				for _, s := range out {
					peak = max(peak, s, -s)
				}
				if peak < 5000 || peak > 28000 {
					t.Errorf("%v bpm: peak %d", bpm, peak)
				}
			}
		})
	}
}

func TestBandFallsSilent(t *testing.T) {
	b := newBand(1)
	out := make([]int16, 512)
	for range 200 {
		b.fill(out, 120)
	}
	played := b.step
	for range 200 {
		b.fill(out, 0)
	}
	if b.step != played || len(b.voices) > 0 {
		t.Errorf("%d more steps, %d voices still sounding", b.step-played, len(b.voices))
	}
	for _, s := range out {
		if s != 0 {
			t.Fatal("not silent")
		}
	}
}

// fakePlayers puts scripts in place of the system's audio players.
func fakePlayers(t *testing.T, scripts map[string]string) {
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 500 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func TestNoPlayer(t *testing.T) {
	fakePlayers(t, nil)
	eventually(t, "didn't notice there is no player", Start().Failed)
	fakePlayers(t, map[string]string{"pacat": "exit 1", "aplay": "exit 1"})
	eventually(t, "didn't notice that no player works", Start().Failed)
}

func TestFallsBackAndStops(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	fakePlayers(t, map[string]string{"pacat": "exit 1", "aplay": "echo $$ >" + out + "; while read -r x; do :; done; exec /bin/sleep 60"})
	p := Start()
	eventually(t, "the second player didn't start", func() bool { b, _ := os.ReadFile(out); return len(b) > 1 })
	pid, _ := os.ReadFile(out)
	p.Stop()
	eventually(t, "the player outlived Stop", func() bool {
		_, err := os.Stat("/proc/" + string(pid[:len(pid)-1]))
		return err != nil
	})
	if p.Failed() {
		t.Error("stopping is not a failure")
	}
}
