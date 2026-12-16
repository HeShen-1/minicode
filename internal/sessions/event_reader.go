package sessions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

const maxSessionLine = 64 << 20 // 兼容旧版内嵌多图日志。

type eventReader struct {
	scanner       *bufio.Scanner
	line          int
	warnings      []string
	err           error
	recoveredTail bool
}

func newEventReader(r io.Reader) *eventReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxSessionLine)
	return &eventReader{scanner: sc}
}

func (r *eventReader) next(ev *event) bool {
	var badLine error
	for r.scanner.Scan() {
		r.line++
		*ev = event{}
		if err := json.Unmarshal(r.scanner.Bytes(), ev); err != nil {
			r.err = fmt.Errorf("session line %d: %w", r.line, err)
			if r.line == 1 || badLine != nil {
				return false
			}
			badLine, r.err = r.err, nil
			continue
		}
		if badLine != nil {
			if ev.Type != "session_recovery" {
				r.err = badLine
				return false
			}
			r.warnings = append(r.warnings, badLine.Error())
		}
		return true
	}
	r.err = r.scanner.Err()
	if r.err == nil && badLine != nil {
		r.warnings = append(r.warnings, "ignored corrupt trailing session event: "+badLine.Error())
		r.recoveredTail = true
	}
	return false
}
