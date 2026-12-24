package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/arturormk/syncopate/internal/engine"
	"github.com/arturormk/syncopate/internal/sound"
)

func TestFormat(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 999_960: "1.0 MB",
		571_200_000_000: "571.2 GB", 8_000_000_000_000: "8.00 TB"} {
		if got := Bytes(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
	if Count(1234567) != "1,234,567" || Count(123) != "123" {
		t.Error("Count")
	}
	if got := Clean("a\x1b[2Jb\n\xffñ\u202e"); got != `a\u001b[2Jb\n\xffñ\u202e` {
		t.Error(got)
	}
	if got := fit("/a/very/long/path/to/some/file.dat", 16); ansi.StringWidth(got) != 16 || !strings.HasSuffix(got, "file.dat") {
		t.Error(got)
	}
	if percent(0.9999) != "99.9%" || percent(1) != "100.0%" {
		t.Error("percent")
	}
}

func TestBPM(t *testing.T) {
	last := 0.0
	for v := 1e4; v < 1e11; v *= 1.1 {
		bpm := BPM(v)
		if bpm < last || bpm < 30 || bpm > 200 || last > 0 && bpm-last > 10 {
			t.Errorf("%.0f B/s: %.1f bpm after %.1f", v, bpm, last)
		}
		last = bpm
	}
	if a, b := BPM(0), BPM(200e6); a != 30 || b != 120 {
		t.Error(a, b)
	}
}

func TestRhythmKey(t *testing.T) {
	m := &model{s: engine.Snapshot{Phase: engine.Transferring}}
	r := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}
	if m.key(r); m.rhythm != 0 {
		t.Error("the rhythm changed with the music off")
	}
	m.music = &sound.Player{}
	for _, name := range sound.Rhythms() {
		if h := ansi.Strip(m.help()); !strings.Contains(h, name) || ansi.StringWidth(strings.TrimSpace(h)) > 78 {
			t.Errorf("%s: %q", name, h)
		}
		m.key(r)
	}
	if m.rhythm != 0 {
		t.Error("the rhythms don't come round")
	}
}

func TestForeignNotice(t *testing.T) {
	text := func(s engine.Snapshot) string { return ansi.Strip(strings.Join(foreignNotice(s, "/s"), "\n")) }
	if text(engine.Snapshot{}) != "" {
		t.Error("a notice about nothing")
	}
	one := text(engine.Snapshot{ForeignCount: 1, Foreign: []engine.Foreign{{Path: "/s/it's", Owner: "root"}}})
	for _, want := range []string{"1 item in", "/s/it's  (owner: root)", `'/s/it'\''s'`, "nothing to do"} {
		if !strings.Contains(one, want) {
			t.Errorf("no %q in:\n%s", want, one)
		}
	}
	many := text(engine.Snapshot{ForeignCount: 3, ForeignUnreadable: 1,
		Foreign: []engine.Foreign{{Path: "/s/a\x1b[2J", Owner: "root", Unreadable: true}}})
	for _, want := range []string{"3 items", "you can't read it", "2 more", "find '/s' ! -user", "incomplete"} {
		if !strings.Contains(many, want) {
			t.Errorf("no %q in:\n%s", want, many)
		}
	}
	if strings.Contains(many, "\x1b") || strings.Contains(many, "nothing to do") {
		t.Error(many)
	}
}

func TestBlocks(t *testing.T) {
	gs := []engine.Group{{Name: "a", Total: 50}, {Name: "b", Total: 50, Pending: 30, Copied: 10}}
	var got strings.Builder
	for _, c := range Blocks(gs, 100, "b", 10) {
		got.WriteByte(".bnH"[c])
	}
	if got.String() != "bbbbbbbnH." {
		t.Error(got.String())
	}
	Blocks(nil, 0, "", 10)
	Blocks(gs, 100, "b", 0)
}

// Every phase must fit every terminal, however small.
func TestViewFits(t *testing.T) {
	hist := make([]float64, 300)
	for i := range hist {
		hist[i] = float64(i)
	}
	s := engine.Snapshot{TotalBytes: 1e12, PendingBytes: 5e11, Copied: 1e11, TotalFiles: 1000, PendingFiles: 500,
		Deletes: 5000, DeleteNames: strings.Split(strings.Repeat("dir/ficheiro ñ 漢字漢字漢字漢字漢字漢字,", 300), ","),
		Confirm: []string{strings.Repeat("doubt ", 40)}, HeavyDelete: true, File: strings.Repeat("d/", 200) + "\x1b[2J",
		FileSize: 100, FileDone: 50, Active: "x", ErrCount: 9, Errors: []string{strings.Repeat("e", 300)},
		History: hist, Peak: 300, Speed: 200, ETA: time.Hour, HasETA: true,
		Groups: []engine.Group{{Name: "x", Total: 5e11, Pending: 5e11, Copied: 1e11}, {Name: "y", Total: 5e11}, {Name: "z"}}}
	for p := engine.Scanning; p <= engine.Finished; p++ {
		s.Phase = p
		for _, w := range []int{1, 5, 20, 40, 80, 200} {
			for _, h := range []int{1, 3, 10, 24, 60} {
				m := &model{s: s, w: w, h: h, src: "/src", dst: "/dst", delete: true}
				lines := strings.Split(m.View(), "\n")
				if len(lines) > max(h, 2) {
					t.Errorf("%v %dx%d: %d lines", p, w, h, len(lines))
				}
				for _, l := range lines {
					if ansi.StringWidth(l) > w {
						t.Errorf("%v %dx%d: %d columns", p, w, h, ansi.StringWidth(l))
					}
					if strings.Contains(l, "\x1b[2J") {
						t.Error("a file name reached the terminal raw")
					}
				}
			}
		}
	}
}
