package rsync

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Event is one thing rsync reported: an Item, a Progress or a Message.
type Event any

// Item is a change to one entry. rsync prints it before acting on it.
type Item struct {
	Code string // rsync's %i, e.g. ">f+++++++++"
	Size int64
	Name string // relative to the source; directories end in "/"
}

// Deletion reports whether the entry is being deleted from the destination.
func (i Item) Deletion() bool { return strings.HasPrefix(i.Code, "*deleting") }

// File reports whether the contents of a regular file are to be transferred.
func (i Item) File() bool { return len(i.Code) > 1 && i.Code[0] == '>' && i.Code[1] == 'f' }

// New reports whether the entry did not exist in the destination.
func (i Item) New() bool { return len(i.Code) > 2 && i.Code[2] == '+' }

// Progress is a line of --info=progress2. Bytes counts whole files plus the
// position within the current one; rsync leaves out files already up to date.
type Progress struct {
	Bytes    int64
	FileDone bool  // a file has just finished; the fields below are valid
	Files    int64 // files transferred so far
	ToCheck  int64 // list entries still to examine
	Entries  int64 // list entries in all
}

// Message is any other output line.
type Message string

// From rsync 3.5 on, the byte count carries a unit: "3B" even with --no-h. A
// scaled one, like "26.0MB", must not match: it is not a number of bytes.
var progressRE = regexp.MustCompile(
	`^\s*([\d,]+)B?\s+\d+%\s+\S+/s\s+[\d:?]+\s*(?:\(xfr#(\d+), (?:to|ir)-chk=(\d+)/(\d+)\))?\s*$`)

// ParseLine interprets one line (without its terminator). It returns nil for
// blank lines, and a Message for anything it does not recognise.
func ParseLine(line string) Event {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if line[0] == '@' {
		if it, ok := parseItem(line[1:]); ok {
			return it
		}
		return Message(line)
	}
	m := progressRE.FindStringSubmatch(line)
	if m == nil {
		return Message(strings.TrimSpace(line))
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	if err != nil {
		return Message(strings.TrimSpace(line))
	}
	p := Progress{Bytes: n}
	if m[2] != "" {
		p.FileDone = true
		p.Files, _ = strconv.ParseInt(m[2], 10, 64)
		p.ToCheck, _ = strconv.ParseInt(m[3], 10, 64)
		p.Entries, _ = strconv.ParseInt(m[4], 10, 64)
	}
	return p
}

// parseItem reads "%i %l %n". %i is 11 characters, padded with spaces.
func parseItem(s string) (Item, bool) {
	if len(s) < 14 || s[11] != ' ' {
		return Item{}, false
	}
	size, name, ok := strings.Cut(s[12:], " ")
	n, err := strconv.ParseInt(size, 10, 64)
	if !ok || err != nil || n < 0 || name == "" {
		return Item{}, false
	}
	return Item{Code: strings.TrimRight(s[:11], " "), Size: n, Name: Unescape(name)}, true
}

// Unescape undoes rsync's \#ooo notation for control characters in names.
func Unescape(s string) string {
	if !strings.Contains(s, `\#`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 < len(s) && s[i+1] == '#' {
			if n, err := strconv.ParseUint(s[i+2:i+5], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 4
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Read parses r until EOF, passing on each event. Lines end in \n or \r.
func Read(r io.Reader, emit func(Event)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	sc.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
			return i + 1, data[:i], nil
		}
		if eof && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for sc.Scan() {
		if ev := ParseLine(sc.Text()); ev != nil {
			emit(ev)
		}
	}
	if err := sc.Err(); err != nil {
		// Keep draining, or rsync would block on a full pipe.
		_, _ = io.Copy(io.Discard, r)
		return err
	}
	return nil
}

// Explain describes an rsync exit code, using its error output to be specific
// when it can.
func Explain(code int, stderr string) string {
	has := func(s string) bool { return strings.Contains(stderr, s) }
	switch {
	case has("No space left on device"):
		return "The destination filesystem is full"
	case has("Disk quota exceeded"):
		return "Your disk quota on the destination is used up"
	case has("Read-only file system"):
		return "The destination is read-only (Linux does this to a disk with errors)"
	case has("Input/output error"):
		return "A disk reported input/output errors"
	case has("Transport endpoint is not connected"), has("No such device"):
		return "The source or destination went away"
	case has("Permission denied"), has("Operation not permitted"):
		return "Permission was denied for some files"
	case has("Operation not supported"):
		return "The destination filesystem doesn't support some file attributes"
	}
	switch code {
	case 10, 11:
		return "Reading or writing a file failed"
	case 12, 19, 20:
		return "rsync terminated unexpectedly"
	case 22:
		return "rsync ran out of memory"
	case 23:
		return "Some files could not be copied"
	case 24:
		return "Some source files disappeared during the copy"
	case 25:
		return "The destination changed after you approved the deletions, so rsync stopped deleting"
	case 1, 2, 4:
		return "This rsync rejected the options Syncopate uses"
	}
	return "rsync failed"
}
