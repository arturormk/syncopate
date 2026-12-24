// Package ui shows a copy's progress and collects the user's answers.
package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Bytes formats a size in decimal units, as disks are sold.
func Bytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	v, units := float64(n), []string{"kB", "MB", "GB", "TB", "PB"}
	i := -1
	for v >= 999.95 && i < len(units)-1 || i < 0 {
		v /= 1000
		i++
	}
	if units[i] == "TB" || units[i] == "PB" {
		return fmt.Sprintf("%.2f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// Count formats an integer with thousands separators.
func Count(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return Count(n) + " " + many
}

// Duration formats a time with the precision it deserves.
func Duration(d time.Duration) string {
	s := int64(d.Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	case s < 86400:
		return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
	}
	return fmt.Sprintf("%dd %02dh", s/86400, s/3600%24)
}

// Clean makes a file name safe to print: names can hold control characters,
// which a terminal would obey.
func Clean(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		i += n
	}
	return b.String()
}

// fit shortens s in the middle to a width, since both ends of a path matter.
func fit(s string, width int) string {
	w := ansi.StringWidth(s)
	if w <= width {
		return s
	}
	if width < 5 {
		return ansi.Truncate(s, max(width, 0), "")
	}
	left := (width - 1) / 3
	return ansi.Truncate(s, left, "") + "…" + ansi.TruncateLeft(s, w-(width-1-left), "")
}

// Tempo names a speed, in keeping with the program's name.
func Tempo(bytesPerSecond float64) string {
	for _, t := range []struct {
		below float64
		name  string
	}{{1e6, "Grave"}, {20e6, "Largo"}, {60e6, "Adagio"}, {120e6, "Andante"},
		{200e6, "Moderato"}, {500e6, "Allegro"}, {1500e6, "Vivace"}} {
		if bytesPerSecond < t.below {
			return t.name
		}
	}
	return "Presto"
}
