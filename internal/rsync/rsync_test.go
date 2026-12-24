package rsync

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseLine(t *testing.T) {
	for _, c := range []struct {
		line string
		want Event
	}{
		{"@>f+++++++++ 62914560 a/big", Item{">f+++++++++", 62914560, "a/big"}},
		{"@*deleting   0 old/sub/", Item{"*deleting", 0, "old/sub/"}},
		{`@>f+++++++++ 3 a/new\#012line`, Item{">f+++++++++", 3, "a/new\nline"}},
		{"@>f+++++++++ 3  two  spaces ", Item{">f+++++++++", 3, " two  spaces "}},
		{"@.d..t...... 18 ./", Item{".d..t......", 18, "./"}},
		{"        8945666  13%    7.85MB/s    0:00:06  ", Progress{Bytes: 8945666}},
		{"  1,234,567   0%    0.00kB/s  ??:??:??  ", Progress{Bytes: 1234567}},
		{"  2   0%    0.00kB/s    0:00:00 (xfr#2, to-chk=7/11)", Progress{2, true, 2, 7, 11}},
		{"  2   0%    0.00kB/s    0:00:00 (xfr#2, ir-chk=1007/1011)", Progress{2, true, 2, 1007, 1011}},
		// rsync 3.5
		{"       26836992B  42% 25625453B/s    0:00:01  ", Progress{Bytes: 26836992}},
		{"     62916060B 100% 25740193B/s    0:00:02 (xfr#2, to-chk=0/4)", Progress{62916060, true, 2, 0, 4}},
		{"          26.0MB  41%   25.6MB/s    0:00:01  ", Message("26.0MB  41%   25.6MB/s    0:00:01")},
		{"", nil}, {"   ", nil},
		// Whatever is not understood must come out as text, not as numbers.
		{"@>f+++", Message("@>f+++")},
		{"@>f+++++++++ x name", Message("@>f+++++++++ x name")},
		{"99999999999999999999999  1%  1.00kB/s  0:00:01", Message("99999999999999999999999  1%  1.00kB/s  0:00:01")},
		{"50% done", Message("50% done")},
		{`skipping non-regular file "x"`, Message(`skipping non-regular file "x"`)},
	} {
		if got := ParseLine(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %#v, want %#v", c.line, got, c.want)
		}
	}
}

func TestReadSplitsOnReturnsAndNewlines(t *testing.T) {
	var got []Event
	err := Read(strings.NewReader("@>f+++++++++ 5 a\n\r  3  60%  1.00kB/s  0:00:01  \r  5 100%  1.00kB/s  0:00:00 (xfr#1, to-chk=0/2)\nlast"),
		func(e Event) { got = append(got, e) })
	want := []Event{Item{">f+++++++++", 5, "a"}, Progress{Bytes: 3}, Progress{5, true, 1, 0, 2}, Message("last")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, %v", got, err)
	}
	if err := Read(strings.NewReader(strings.Repeat("x", 3<<20)), func(Event) {}); err == nil {
		t.Error("an endless line should be an error")
	}
}

func FuzzParseLine(f *testing.F) {
	f.Add("@>f+++++++++ 5 a")
	f.Add(`@*deleting   0 \#0`)
	f.Fuzz(func(t *testing.T, s string) { ParseLine(s) })
}

func TestVersion(t *testing.T) {
	c, err := parseVersion("rsync  version 3.2.8  protocol version 31\n  hardlinks, ACLs, xattrs, no crtimes")
	if err != nil || !c.ACLs || !c.Xattrs || c.Version != "3.2.8" {
		t.Errorf("%+v %v", c, err)
	}
	if c, _ := parseVersion("rsync  version v3.4.1  protocol version 32\n no ACLs, no xattrs"); c.ACLs || c.Xattrs {
		t.Errorf("%+v", c)
	}
	for _, bad := range []string{"rsync  version 3.0.9  protocol version 30", "openrsync: protocol version 29", ""} {
		if _, err := parseVersion(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestArgsNeverDeleteUnlessAsked(t *testing.T) {
	all := strings.Join(Args(Options{}, "/a", "/b"), " ")
	if strings.Contains(all, "delete") || strings.Contains(all, "inplace") || !strings.HasSuffix(all, "-- /a/ /b/") {
		t.Error(all)
	}
}
