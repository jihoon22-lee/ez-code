package forge

import (
	"bufio"
	"errors"
	"io"
	"strings"

	"ez-code/internal/logtext"
)

const (
	errorMark = "##[error]"
	// A line of a log is read up to here.
	maxLogLine = 8 << 10
)

// excerpt reads the log of a job and returns the lines that lead to its
// errors. What a job does after the step that failed, which is mostly tidying
// up, is left out. A log without an error gives its end.
func excerpt(log io.Reader, limit int) (text string, cut bool, err error) {
	var ring []string // the last lines, limit bytes of them
	size := 0
	var kept []string // the parts that end with an error
	keptSize := 0
	gap := false // lines have fallen out since the last part
	in := bufio.NewReaderSize(log, maxLogLine)
	for {
		raw, more, readErr := in.ReadLine()
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return "", false, &Error{Problem: Unreachable, Message: readErr.Error()}
			}
			break
		}
		line := withoutTime(string(raw))
		for more { // the rest of a line that is too long
			if _, more, readErr = in.ReadLine(); readErr != nil {
				break
			}
		}
		ring = append(ring, line)
		size += len(line) + 1
		for size > limit && len(ring) > 1 {
			size -= len(ring[0]) + 1
			ring = ring[1:]
			gap = true
		}
		if strings.HasPrefix(line, errorMark) {
			if gap && len(kept) > 0 {
				kept = append(kept, "…")
			}
			cut = cut || gap
			kept, keptSize = append(kept, ring...), keptSize+size
			ring, size, gap = nil, 0, false
			// The errors that come first tell the most, the last one that the
			// job has failed: both stay, with what leads to the first.
			if keptSize > 16*limit {
				break
			}
		}
	}
	if len(kept) == 0 {
		kept, cut = ring, gap
	}
	text = logtext.Shown(strings.Join(kept, "\n"), cut)
	if len(text) <= limit {
		return strings.Trim(text, "\n"), cut, nil
	}
	const between = "\n…\n"
	first := ""
	if at := strings.Index(text, errorMark); at >= 0 {
		if end := strings.IndexByte(text[at:], '\n'); end >= 0 {
			first, _ = logtext.Last(text[:at+end], limit*3/4)
			text = text[at+end+1:]
			first += between
		}
	}
	text, _ = logtext.Last(text, limit-len(first))
	return strings.Trim(first+text, "\n"), true, nil
}

// withoutTime takes off the time that Actions writes before every line.
func withoutTime(line string) string {
	line = strings.TrimPrefix(line, "\ufeff")
	if at := strings.IndexByte(line, ' '); at >= 20 && at <= 30 && line[at-1] == 'Z' && line[4] == '-' && line[10] == 'T' {
		return line[at+1:]
	}
	if len(line) >= 20 && len(line) <= 30 && line[len(line)-1] == 'Z' && line[4] == '-' && line[10] == 'T' {
		return ""
	}
	return line
}
