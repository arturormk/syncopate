package ui

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/arturormk/syncopate/internal/engine"
)

// Plain reports progress as occasional lines, for logs and pipes. It cannot
// ask, so a plan that needs approval is declined; it returns true then.
func Plain(w io.Writer, eng *engine.Engine, every time.Duration) (needsApproval bool) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	var last time.Time
	phase := engine.Phase(-1)
	for {
		select {
		case <-eng.Done():
			return needsApproval
		case <-t.C:
		}
		s := eng.Snapshot()
		if s.Phase == engine.Finished || s.Phase == phase && time.Since(last) < every {
			continue
		}
		phase, last = s.Phase, time.Now()
		switch s.Phase {
		case engine.Scanning:
			fmt.Fprintf(w, "scanning: %s in %d files, %s to copy so far\n", Bytes(s.TotalBytes), s.TotalFiles, Bytes(s.PendingBytes))
		case engine.Review:
			needsApproval = true
			eng.Answer(false)
		case engine.Transferring:
			line := fmt.Sprintf("%s: %s of %s in place, %s/s", percent(s.Fraction()), Bytes(s.Done()), Bytes(s.TotalBytes), Bytes(int64(s.Speed)))
			if s.HasETA {
				line += ", about " + Duration(s.ETA) + " left"
			}
			fmt.Fprintln(w, line)
		default:
			fmt.Fprintf(w, "%s: %s\n", percent(s.Fraction()), strings.ToLower(s.Phase.String()))
		}
	}
}

// foreignNotice says which entries belong to others, what that means for the
// copy, and what to do about it.
func foreignNotice(s engine.Snapshot, src string) []string {
	n := s.ForeignCount
	if n == 0 {
		return nil
	}
	pick := func(one, many string) string {
		if n == 1 {
			return one
		}
		return many
	}
	var out []string
	text := func(t string) { out = append(out, strings.Split(ansi.Wrap(t, 74, ""), "\n")...) }

	out = append(out, cNow.Bold(true).Render(pick("1 item in the source is not yours:",
		Count(n)+" items in the source are not yours:")))
	for _, f := range s.Foreign {
		note := "  (owner: " + Clean(f.Owner)
		if f.Unreadable {
			note += "; you can't read it"
		}
		out = append(out, "  "+Clean(f.Path)+cDim.Render(note+")"))
	}
	me := strconv.Itoa(os.Getuid())
	if more := n - int64(len(s.Foreign)); more > 0 {
		out = append(out, cDim.Render("  and "+Count(more)+" more; to list them all:"),
			"  find "+shellQuote(src)+" ! -user "+me+" -ls")
	}
	if u := s.ForeignUnreadable; u > 0 {
		text(plural(u, "item", "items") + " can't be read by you, so the copy would be incomplete. Choose one:")
	} else {
		text(pick("It will be copied, but the copy will belong to you. If that is fine, there is nothing to do. Otherwise:",
			"They will be copied, but the copies will belong to you. If that is fine, there is nothing to do. Otherwise:"))
	}
	// A command is only offered if it can be shown, and pasted, exactly.
	target := "PATH"
	if n == 1 && len(s.Foreign) == 1 && Clean(s.Foreign[0].Path) == s.Foreign[0].Path {
		target = shellQuote(s.Foreign[0].Path)
	}
	out = append(out,
		pick("• If it should be yours, take it over and run syncopate again:",
			"• If they should be yours, take each one over and run syncopate again:"),
		"  sudo chown -h "+me+" "+target,
		pick("• If its owner is right and the copy must keep it, run syncopate with sudo.",
			"• If their owners are right and the copy must keep them, run syncopate with sudo."))
	return out
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Summary prints how it ended, on the normal screen, where it stays.
func Summary(w io.Writer, s engine.Snapshot, src, dst string) {
	p := func(label, format string, a ...any) {
		fmt.Fprintf(w, "  %s\n", stat(label, fmt.Sprintf(format, a...)))
	}
	head, style := "", cGood
	switch s.Outcome {
	case engine.Completed:
		head = "✓ Completed: the destination is up to date"
	case engine.UpToDate:
		head = "✓ Already up to date: nothing to copy"
	case engine.Previewed:
		head, style = "Preview: nothing was changed", cBefore
	case engine.Declined:
		head, style = "Cancelled: nothing was changed", cBefore
	case engine.Interrupted:
		head, style = "Interrupted: run the same command again to continue", cNow
	case engine.Incomplete:
		head, style = "! Finished, but the copy is not complete", cBad
	default:
		head, style = "✗ Failed", cBad
	}
	fmt.Fprintf(w, "\n%s\n", style.Bold(true).Render(head))
	if s.Detail != "" {
		fmt.Fprintf(w, "  %s\n", cText.Render(s.Detail))
	}
	fmt.Fprintln(w)
	p("From", "%s", Clean(src))
	p("To", "%s", Clean(dst))

	switch s.Outcome {
	case engine.Previewed, engine.Declined:
		p("Source", "%s in %s", Bytes(s.TotalBytes), plural(s.TotalFiles, "file", "files"))
		p("To copy", "%s: %s new, %s changed", Bytes(s.PendingBytes), Count(s.NewFiles), Count(s.UpdatedFiles))
		if s.Resumed > 0 {
			p("Resumable", "%s kept from an interrupted run", Bytes(s.Resumed))
		}
		if s.OtherChanges > 0 {
			p("Also", "%s to create or adjust", plural(s.OtherChanges, "folder, link or attribute", "folders, links or attributes"))
		}
		if s.Deletes > 0 {
			p("To delete", "%s, %s", plural(s.Deletes, "item", "items"), Bytes(s.DeleteBytes))
		}
	case engine.Interrupted:
		if s.Entries > 0 || s.Copied > 0 {
			p("In place", "%s of %s (%s)", Bytes(s.Done()), Bytes(s.TotalBytes), percent(s.Fraction()))
		}
	}
	if s.Copied > 0 || s.CopiedFiles > 0 {
		line := fmt.Sprintf("%s in %s", Bytes(s.Copied), plural(s.CopiedFiles, "file", "files"))
		if s.Average > 0 {
			line += fmt.Sprintf(", %s/s on average", Bytes(int64(s.Average)))
		}
		p("Copied", "%s", line)
	}
	if s.Deleted > 0 {
		p("Deleted", "%s", plural(s.Deleted, "item", "items"))
	}
	p("Time", "%s", Duration(s.Elapsed))

	notes := s.Notices
	if s.Outcome == engine.Previewed || s.Outcome == engine.Declined {
		notes = append(append([]string(nil), s.Confirm...), notes...)
	}
	foreign := foreignNotice(s, src)
	if len(foreign) > 0 {
		fmt.Fprintln(w)
		for _, l := range foreign {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	if len(notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range notes {
			for i, l := range strings.Split(ansi.Wrap(n, 72, ""), "\n") {
				fmt.Fprintf(w, "  %s\n", cDim.Render([]string{"• ", "  "}[min(i, 1)]+l))
			}
		}
	}
	if s.ErrCount > 0 {
		fmt.Fprintf(w, "\n  %s\n", cBad.Render(fmt.Sprintf("Messages from rsync (exit code %d):", s.ExitCode)))
		shown := s.Errors[:min(20, len(s.Errors))]
		for _, l := range shown {
			fmt.Fprintf(w, "    %s\n", Clean(l))
		}
		if more := s.ErrCount - len(shown); more > 0 {
			fmt.Fprintf(w, "    and %s more\n", Count(int64(more)))
		}
		if s.ErrLog != "" {
			fmt.Fprintf(w, "  Full list: %s\n", s.ErrLog)
		}
	}
	fmt.Fprintln(w)
}
