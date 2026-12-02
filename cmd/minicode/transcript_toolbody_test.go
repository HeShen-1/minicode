package main

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/HeShen-1/minicode/internal/tui"
)

type testWidthToolBody struct{ name string }

func (b testWidthToolBody) rows(width int) []string {
	return []string{fmt.Sprintf("%s %d first", b.name, width), fmt.Sprintf("%s %d second", b.name, width)}
}

func TestTranscriptWidthToolBody(t *testing.T) {
	var output bytes.Buffer
	tr := newTranscript(&output, 2, 5)
	tr.addLine("anchor", 80)
	owner := tr.addLine("running", 80)
	tr.replaceToolBody(owner, "working", nil, testWidthToolBody{"body"}, 80, true)
	for i := range 10 {
		tr.addLine(fmt.Sprintf("message %d", i), 80)
	}
	tr.scrollLines(-20)
	top := tr.view(80)[0]
	output.Reset()
	tr.replaceToolBody(owner, "failed", nil, testWidthToolBody{"tail"}, 80, true)
	if got := tr.view(80); !slices.Equal(got, []string{top, "failed\x1b[0m", "tail 80 first", "tail 80 second"}) || output.Len() != 0 {
		t.Fatalf("replacement lost anchor or wrote while scrolled: %q, %d bytes", got, output.Len())
	}
	tr.reflow(40, 2, 5)
	if got := tr.view(40); !slices.Equal(got, []string{top, "failed\x1b[0m", "tail 40 first", "tail 40 second"}) {
		t.Fatalf("resize did not re-render width-dependent rows: %q", got)
	}
	rows := buildTranscriptRows(tr, nil, nil, 80)
	if len(rows) != 12 || tui.Strip(rows[1].text) != "failed" {
		t.Fatalf("viewer includes owner child blocks: %+v", rows)
	}
}
