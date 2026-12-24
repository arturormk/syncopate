package ui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/arturormk/syncopate/internal/engine"
	"github.com/arturormk/syncopate/internal/sound"
)

const frame = 100 * time.Millisecond

func color(light, dark string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: light, Dark: dark})
}

var (
	cText   = color("#2b2b33", "#e6e4de")
	cDim    = color("#73737f", "#8b8b98")
	cFaint  = color("#c4c4cc", "#3d3d49")
	cBefore = color("#3f78a8", "#4a86b8")
	cNow    = color("#b8620a", "#f0a33c")
	cFlash  = color("#7a3b00", "#ffe2a8")
	cGood   = color("#2c7d46", "#7fcf8f")
	cBad    = color("#b3261e", "#ff7a6b")
	cTitle  = cNow.Bold(true)
)

type tickMsg time.Time

type model struct {
	eng       *engine.Engine
	src, dst  string
	delete    bool
	checksum  bool
	s         engine.Snapshot
	w, h      int
	n         int // frames shown
	scroll    int
	typed     string
	stoppedAt time.Time
	title     string
	music     *sound.Player // nil when off
	rhythm    int

	cells   []Cell
	arrived []int // frame in which each cell was completed, for the flash
}

// Run shows the full-screen interface until the engine has finished.
func Run(eng *engine.Engine, src, dst string, del, checksum bool) error {
	m := &model{eng: eng, src: Clean(src), dst: Clean(dst), delete: del, checksum: checksum, s: eng.Snapshot()}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithoutSignalHandler()).Run()
	if m.music != nil {
		m.music.Stop()
	}
	return err
}

func tick() tea.Cmd { return tea.Tick(frame, func(t time.Time) tea.Msg { return tickMsg(t) }) }

func (m *model) Init() tea.Cmd { return tick() }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.cells = nil
	case tickMsg:
		m.n++
		m.s = m.eng.Snapshot()
		m.conduct()
		if m.s.Stopping && m.stoppedAt.IsZero() {
			m.stoppedAt = time.Now()
		}
		if m.s.Phase == engine.Finished {
			return m, tea.Sequence(tea.SetWindowTitle(""), tea.Quit)
		}
		title := "syncopate: " + strings.ToLower(m.s.Phase.String())
		if m.s.Phase >= engine.Preparing {
			title = percent(m.s.Fraction()) + " " + title
		}
		if title != m.title {
			m.title = title
			return m, tea.Batch(tick(), tea.SetWindowTitle(title))
		}
		return m, tick()
	case tea.KeyMsg:
		m.key(msg)
	}
	return m, nil
}

func (m *model) key(k tea.KeyMsg) {
	name := k.String()
	if name == "ctrl+c" {
		if m.canKill() {
			m.eng.Kill()
		}
		m.eng.Stop()
		return
	}
	if m.s.Phase == engine.Review {
		switch name {
		case "up":
			m.scroll--
		case "down":
			m.scroll++
		case "pgup":
			m.scroll -= 10
		case "pgdown":
			m.scroll += 10
		case "esc":
			m.eng.Answer(false)
		case "backspace":
			if m.typed != "" {
				m.typed = m.typed[:len(m.typed)-1]
			}
		case "enter":
			if m.typed == "delete" {
				m.eng.Answer(true)
			}
		default:
			if m.s.HeavyDelete {
				if k.Type == tea.KeyRunes && len(m.typed) < 12 {
					m.typed += string(k.Runes)
				}
			} else if name == "y" || name == "Y" {
				m.eng.Answer(true)
			} else if name == "n" || name == "N" || name == "q" {
				m.eng.Answer(false)
			}
		}
		return
	}
	switch name {
	case "q":
		m.eng.Stop()
	case " ", "p":
		m.eng.TogglePause()
	case "m":
		if m.music != nil {
			m.music.Stop()
			m.music = nil
		} else {
			m.music = sound.Start()
			m.conduct()
		}
	case "r":
		if m.music != nil {
			m.rhythm = (m.rhythm + 1) % len(sound.Rhythms())
			m.conduct()
		}
	}
}

// conduct makes the music follow the transfer, and stop when it does.
func (m *model) conduct() {
	if m.music == nil {
		return
	}
	bpm := 0.0
	if m.moving() {
		bpm = BPM(m.s.Speed)
	}
	m.music.SetRhythm(m.rhythm)
	m.music.SetTempo(bpm)
}

// canKill: rsync may need a while to save a large partial file, so offer the
// lossy way out only when that takes long.
func (m *model) canKill() bool {
	return m.s.Stopping && !m.stoppedAt.IsZero() && time.Since(m.stoppedAt) > 5*time.Second
}

func percent(f float64) string { return fmt.Sprintf("%.1f%%", math.Floor(f*1000)/10) }

func (m *model) View() string {
	if m.w == 0 {
		return ""
	}
	inner := max(10, min(m.w-4, 116))
	var lines []string
	add := func(l ...string) { lines = append(lines, l...) }
	add(m.header(inner))
	add(cDim.Render("from ")+cText.Render(fit(m.src, inner-5)),
		cDim.Render("  to ")+cText.Render(fit(m.dst, inner-5)), "")
	room := m.h - len(lines) - 2 // what the body may use, above the key help
	switch m.s.Phase {
	case engine.Scanning:
		add(m.scanning(inner)...)
	case engine.Review:
		add(m.review(inner, room)...)
	default:
		add(m.copying(inner, room)...)
	}
	limit := max(1, m.h-1)
	if len(lines) > limit {
		lines = lines[:limit]
	}
	for len(lines) < limit {
		lines = append(lines, "")
	}
	lines = append(lines, m.help())
	for i := range lines {
		lines[i] = ansi.Truncate("  "+lines[i], m.w, "")
	}
	return strings.Join(lines, "\n")
}

var levels = []rune(" ▁▂▃▄▅▆▇█")

func level(f float64) string {
	return string(levels[int(math.Round(max(0, min(1, f))*8))])
}

func (m *model) header(w int) string {
	// The equalizer only dances while bytes are arriving.
	var eq strings.Builder
	drive := 0.0
	if m.moving() {
		drive = 0.35 + 0.65*m.s.Speed/max(1, m.s.Peak)
	} else if m.s.Phase == engine.Scanning && !m.s.Stopping {
		drive = 0.35
	}
	for i := 0; i < 7; i++ {
		t, f := float64(m.n)*0.1, float64(i)
		v := math.Abs(math.Sin(t*(2.1+0.37*f)+f*1.7)) * (0.6 + 0.4*math.Sin(t*5+f))
		eq.WriteString(level(0.125 + drive*max(0, v)*0.875))
	}
	left := cNow.Render(eq.String()) + " " + cTitle.Render("syncopate")
	status, style := m.s.Phase.String(), cText.Bold(true)
	switch {
	case m.s.Stopping:
		status, style = "Stopping", cBad.Bold(true)
	case m.s.Paused:
		status, style = "Paused", cBefore.Bold(true)
	case m.s.Verifying:
		status = "Resuming file"
	}
	right := style.Render(status) + cDim.Render("  "+Duration(m.s.Elapsed))
	return spread(left, right, w)
}

func (m *model) moving() bool {
	return m.s.Phase == engine.Transferring && !m.s.Paused && !m.s.Stopping && m.s.Speed > 0
}

func spread(left, right string, w int) string {
	gap := w - ansi.StringWidth(left) - ansi.StringWidth(right)
	return left + strings.Repeat(" ", max(1, gap)) + right
}

func (m *model) scanning(w int) []string {
	s := &m.s
	// A light going back and forth: there is no total to measure against yet.
	bar := make([]string, w)
	pos := m.n % (2 * w)
	if pos >= w {
		pos = 2*w - 1 - pos
	}
	for i := range bar {
		switch d := max(i-pos, pos-i); {
		case d < 2:
			bar[i] = cFlash.Render("━")
		case d < 6:
			bar[i] = cNow.Render("━")
		default:
			bar[i] = cFaint.Render("━")
		}
	}
	out := []string{
		strings.Join(bar, ""), "",
		cText.Render("Measuring the source and comparing it with the destination"), "",
		stat("In the source", fmt.Sprintf("%s in %s so far", Bytes(s.TotalBytes), plural(s.TotalFiles, "file", "files"))),
		stat("To copy", fmt.Sprintf("%s in %s so far", Bytes(s.PendingBytes), plural(s.PendingFiles, "file", "files"))),
	}
	if m.delete {
		out = append(out, stat("To delete", plural(s.Deletes, "item", "items")+" so far"))
	}
	if s.ReadBytes > 0 {
		out = append(out, stat("Checksums", Bytes(s.ReadBytes)+" read"))
	}
	return append(out, m.errors(w, 3)...)
}

func stat(label, value string) string {
	return cDim.Render(fmt.Sprintf("%-14s", label)) + cText.Render(value)
}

func (m *model) review(w, room int) []string {
	s := &m.s
	out := []string{
		stat("Source", fmt.Sprintf("%s in %s", Bytes(s.TotalBytes), plural(s.TotalFiles, "file", "files"))),
		stat("To copy", fmt.Sprintf("%s: %s new, %s changed", Bytes(s.PendingBytes), Count(s.NewFiles), Count(s.UpdatedFiles))),
		stat("Free space", Bytes(s.SpaceFree)),
	}
	for _, c := range s.Confirm {
		out = append(out, "")
		for _, l := range strings.Split(ansi.Wrap(c, w-2, ""), "\n") {
			out = append(out, cBad.Render("! ")+cText.Render(l))
		}
	}
	var question []string
	if s.Deletes > 0 {
		out = append(out, "", cBad.Bold(true).Render(fmt.Sprintf("%s (%s) will be deleted from the destination:",
			plural(s.Deletes, "item", "items"), Bytes(s.DeleteBytes))))
		if s.HeavyDelete {
			for _, l := range strings.Split(ansi.Wrap("That is more than the files both sides share. Check that this is the right destination.", w, ""), "\n") {
				question = append(question, cBad.Render(l))
			}
		}
	}
	if s.HeavyDelete {
		question = append(question, cText.Render("Type delete and press Enter to go ahead: ")+cNow.Render(m.typed+"▏"))
	} else {
		question = append(question, cText.Bold(true).Render("Go ahead?")+cDim.Render("  y / n"))
	}
	if s.Deletes > 0 {
		view := max(1, room-len(out)-len(question)-2)
		m.scroll = max(0, min(m.scroll, len(s.DeleteNames)-view))
		for i := m.scroll; i < min(len(s.DeleteNames), m.scroll+view); i++ {
			out = append(out, cDim.Render("  − ")+cText.Render(fit(Clean(s.DeleteNames[i]), w-4)))
		}
		if hidden := s.Deletes - int64(min(len(s.DeleteNames), m.scroll+view)); hidden > 0 {
			out = append(out, cDim.Render("  and "+Count(hidden)+" more"))
		}
	}
	return append(append(out, ""), question...)
}

// bar draws what was there before and what this run has added, to an eighth
// of a character.
func bar(before, done float64, w int) string {
	a := int(before * float64(w))
	b := max(a, int(done*float64(w)))
	part := int(done*float64(w)*8) - b*8
	out := cBefore.Render(strings.Repeat("█", a)) + cNow.Render(strings.Repeat("█", b-a))
	if b < w {
		if part > 0 {
			out += cNow.Render(string([]rune(" ▏▎▍▌▋▊▉")[min(part, 7)]))
			b++
		}
		out += cFaint.Render(strings.Repeat("░", w-b))
	}
	return out
}

func (m *model) copying(w, room int) []string {
	s := &m.s
	frac := s.Fraction()
	before := 0.0
	if s.TotalBytes > 0 {
		before = float64(s.Before()) / float64(s.TotalBytes)
	}
	out := []string{
		bar(min(before, frac), frac, w-8) + cTitle.Render(fmt.Sprintf("%8s", percent(frac))),
		spread(
			cText.Render(Bytes(s.Done()))+cDim.Render(" of "+Bytes(s.TotalBytes)+" in place"),
			cDim.Render("this run ")+cText.Render(Bytes(s.Copied))+cDim.Render(" of "+Bytes(max(s.PendingBytes, s.Copied))), w),
	}

	// Below, in order of importance; the map takes the height that is left.
	eta := "working it out"
	switch {
	case s.Paused:
		eta = "paused"
	case s.Verifying:
		eta = "after rereading the kept part"
	case s.Phase != engine.Transferring:
		eta = "–"
	case s.HasETA:
		eta = "about " + Duration(s.ETA) + ", at " + time.Now().Add(s.ETA).Format("Mon 15:04")
	}
	info := []string{"",
		stat("Time left", eta),
		stat("Files", fmt.Sprintf("%s of %s in place", Count(s.DoneFiles()), Count(s.TotalFiles))),
	}
	info = append(info, m.current(w)...)
	info = append(info, m.errors(w, 3)...)

	graph := m.graph(w)
	folders := m.folders(w, max(0, min(6, room-len(out)-len(info)-len(graph)-10)))
	left := room - len(out) - len(info) - len(graph)
	if left-len(folders) >= 4 {
		out = append(out, m.blocks(w, min(left-len(folders)-3, 14))...)
	}
	if left >= 0 {
		out = append(out, graph...)
	}
	return append(append(out, folders...), info...)
}

// current describes the present activity and, for a file, its progress.
func (m *model) current(w int) []string {
	s := &m.s
	name := cText.Render(fit(Clean(s.File), w-14))
	switch {
	case s.Stopping:
		msg := "Letting rsync save the unfinished file"
		if m.canKill() {
			msg += " (Ctrl+C again: quit now and lose it)"
		}
		return []string{cBad.Render(msg)}
	case s.Phase == engine.Preparing && s.ReadBytes > 0:
		return []string{stat("Checksums", fmt.Sprintf("%s read of the source's %s", Bytes(min(s.ReadBytes, s.TotalBytes)), Bytes(s.TotalBytes)))}
	case s.Phase == engine.Preparing:
		return []string{stat("Now", "rsync is preparing its list of files")}
	case s.Phase == engine.Deleting:
		return []string{stat("Deleting", fmt.Sprintf("%s of %s", Count(s.Deleted), Count(s.Deletes))), cDim.Render(fmt.Sprintf("%-14s", "Now")) + name}
	case s.Phase == engine.Finishing:
		return []string{stat("Now", "Setting the last folder dates and permissions")}
	case s.Phase == engine.Flushing:
		msg := "Waiting for the disk to store everything"
		if s.Dirty > 0 {
			msg += fmt.Sprintf(" (%s in the system's write cache)", Bytes(s.Dirty))
		}
		return []string{stat("Now", msg)}
	case s.File == "":
		return nil
	}
	lines := []string{cDim.Render(fmt.Sprintf("%-14s", "Now")) + name}
	if s.FileSize > 0 {
		f := float64(s.FileDone) / float64(s.FileSize)
		note := " of " + Bytes(s.FileSize)
		if s.Verifying {
			note += ", checking the part kept from last time"
		}
		lines = append(lines, strings.Repeat(" ", 14)+bar(0, f, min(24, max(4, w-34)))+
			cDim.Render(fmt.Sprintf(" %4d%%", int(f*100))+note))
	}
	return lines
}

func (m *model) errors(w, n int) []string {
	s := &m.s
	if s.ErrCount == 0 {
		return nil
	}
	out := []string{"", cBad.Bold(true).Render(plural(int64(s.ErrCount), "message from rsync", "messages from rsync"))}
	for _, l := range s.Errors[max(0, len(s.Errors)-n):] {
		out = append(out, cBad.Render(fit(Clean(l), w)))
	}
	return out
}

// graph shows the speed of the last seconds over two rows.
func (m *model) graph(w int) []string {
	s := &m.s
	label := []string{
		cTitle.Render(Bytes(int64(s.Speed)) + "/s"),
		cDim.Render(Tempo(s.Speed)),
		cDim.Render("avg " + Bytes(int64(s.Average)) + "/s"),
	}
	if s.Paused || s.Phase != engine.Transferring || s.Verifying {
		label[0], label[1] = cDim.Render("– "), ""
	} else if s.Speed == 0 {
		label[1] = ""
		if len(s.History) >= 5 {
			label[1] = cDim.Render("waiting for disk")
		}
	}
	const side = 18
	gw := max(1, w-side)
	hist := s.History[max(0, len(s.History)-gw):]
	rows := make([]strings.Builder, 3)
	for r := range rows {
		rows[r].WriteString(strings.Repeat(" ", gw-len(hist)))
		for _, v := range hist {
			f := v / max(1, s.Peak) * 3
			rows[r].WriteString(level(f - float64(2-r)))
		}
	}
	out := []string{""}
	for r := range rows {
		out = append(out, cNow.Render(rows[r].String())+strings.Repeat(" ", max(1, side-ansi.StringWidth(label[r])))+label[r])
	}
	return out
}

// blocks draws the map of the whole operation.
func (m *model) blocks(w, rows int) []string {
	s := &m.s
	cols := w / 2
	n := cols * rows
	cells := Blocks(s.Groups, s.TotalBytes, s.Active, n)
	if len(m.arrived) != n || len(m.cells) != n {
		m.arrived = make([]int, n)
		m.cells = cells
	}
	for i := range cells {
		if cells[i] == Now && m.cells[i] != Now {
			m.arrived[i] = m.n
		}
	}
	m.cells = cells

	out := []string{""}
	for r := 0; r < rows; r++ {
		var line strings.Builder
		for c := 0; c < cols; c++ {
			i := r*cols + c
			style, glyph := cFaint, "·"
			switch cells[i] {
			case Before:
				style, glyph = cBefore, "■"
			case Now:
				style, glyph = cNow, "■"
				if m.arrived[i] > 0 && m.n-m.arrived[i] < 8 {
					style = cFlash
				}
			case Head:
				style, glyph = cFlash, "□"
				if m.moving() && m.n/4%2 == 0 {
					glyph = "■"
				}
			}
			line.WriteString(style.Render(glyph) + " ")
		}
		out = append(out, line.String())
	}
	legend := cBefore.Render("■") + cDim.Render(" already there  ") + cNow.Render("■") + cDim.Render(" this run  ") +
		cFaint.Render("·") + cDim.Render(" to do")
	return append(out, spread(legend, cDim.Render("1 block = "+Bytes(s.TotalBytes/int64(n))), w))
}

// folders lists the active top-level folder and the largest others.
func (m *model) folders(w, n int) []string {
	if n < 3 || len(m.s.Groups) < 2 || w < 50 {
		return nil
	}
	gs := append([]engine.Group(nil), m.s.Groups...)
	sort.SliceStable(gs, func(i, j int) bool {
		if a, b := gs[i].Name == m.s.Active, gs[j].Name == m.s.Active; a != b {
			return a
		}
		return gs[i].Total > gs[j].Total
	})
	out := []string{""}
	nameW := min(28, w/3)
	for _, g := range gs[:min(len(gs), n-1)] {
		if g.Total == 0 {
			continue
		}
		name, style := Clean(g.Name)+"/", cDim
		if g.Name == engine.RootGroup {
			name = "(top level)"
		}
		if g.Name == m.s.Active {
			style = cText
		}
		name = fit(name, nameW)
		name += strings.Repeat(" ", nameW-ansi.StringWidth(name))
		t := float64(g.Total)
		out = append(out, style.Render(name)+" "+
			bar(float64(g.Before())/t, float64(g.Done())/t, w-nameW-19)+
			style.Render(fmt.Sprintf("%7s%11s", percent(float64(g.Done())/t), Bytes(g.Total))))
	}
	return out
}

func (m *model) help() string {
	k := func(key, what string) string { return cText.Render(key) + cDim.Render(" "+what+"   ") }
	switch {
	case m.s.Stopping:
		return cDim.Render("Run the same command again to continue")
	case m.s.Phase == engine.Review:
		return k("↑↓", "scroll") + k("Esc", "cancel, change nothing")
	case m.s.Phase >= engine.Preparing && m.s.Phase <= engine.Finishing:
		pause := "pause"
		if m.s.Paused {
			pause = "continue"
		}
		switch {
		case m.music == nil:
			return k("Space", pause) + k("Ctrl+C", "stop safely, continue another day") + k("m", "music")
		case m.music.Failed():
			return k("Space", pause) + k("Ctrl+C", "stop safely") + k("m", "music: no way to play sound here")
		}
		return k("Space", pause) + k("Ctrl+C", "stop safely") + k("m", "silence") +
			k("r", "rhythm: "+sound.Rhythms()[m.rhythm])
	}
	return k("Ctrl+C", "stop")
}
