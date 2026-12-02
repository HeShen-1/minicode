package tailbox

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestFramerChunkEquivalence(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        []Line
	}{
		{"line boundaries", "first\r\nobsolete\rnew\tstatus\r\nold\r\x1b[2Ktail\r", []Line{{Text: "first"}, {Text: "new    status"}, {Text: "tail"}}},
		{"escape families", "a\x1b[38;2;1;2;3m\x1b[0m\x1b(0b\x1b[?25lc\x1b]0;secret\a" +
			"\x1b]8;;hidden\x1b\\link\x1b]8;;\x1b\\\x1b]52;c;secret\x1b\\" +
			"\x1bPpayload\a\x1b\\\x1b_payload\x1b\\\x1b^payload\x1b\\\x1bXpayload\x1b\\end",
			[]Line{{Text: "abclinkend"}}},
		{"C0 and C1", "a\x00\x01\b\v\f\x7f\x80\x85\u0085\u009b31mb\x9b2K\x90hide\x9c" +
			"\x98hide\u009c\x9ehide\x1b\\\x9fhide\x9c\x9d2;hide\a\u009d0;hide\u009cc\x1b[123\x18d",
			[]Line{{Text: "abcd"}}},
		{"unicode", "\u0600\u202e中e\u0301\u200b👩\u200d💻1\ufe0f\u20e3\u2069\uFEFF\xff\xe2(\xf0\x9f", []Line{{Text: "中é👩‍💻1️⃣��(��"}}},
		{"invalid UTF-8 resync", "\xf0\x9fA\xe2\x9b\nnext", []Line{{Text: "��A��"}, {Text: "next"}}},
		{"invalid E0 OSC-shaped continuation", "A\xe0\x9d\x80B\nC", []Line{{Text: "A���B"}, {Text: "C"}}},
		{"invalid E0 trailing OSC-shaped continuation", "A\xe0\x80\x9dB\nC", []Line{{Text: "A���B"}, {Text: "C"}}},
		{"invalid F4 OSC-shaped continuation", "A\xf4\x9d\xa0\x80B\nC", []Line{{Text: "A����B"}, {Text: "C"}}},
		{"invalid C0 starter", "A\xc0\x9dB\nC", []Line{{Text: "A��B"}, {Text: "C"}}},
		{"invalid F5 starter", "A\xf5\x9d\xa0\x80B\nC", []Line{{Text: "A����B"}, {Text: "C"}}},
		{"consecutive invalid starters", "A\xc0\xc1\x9dB\nC", []Line{{Text: "A���B"}, {Text: "C"}}},
		{"raw OSC after malformed E0", "A\xe0\x80\x80\x9dtitle\x07B\nC", []Line{{Text: "A���B"}, {Text: "C"}}},
		{"raw OSC after malformed F4", "A\xf4\x9d\xa0\x80\x9dtitle\x07B\nC", []Line{{Text: "A����B"}, {Text: "C"}}},
		{"raw OSC after recovery", "A\xe0\x9dB\x9dtitle\x07C", []Line{{Text: "A��BC"}}},
		{"raw OSC", "A\x9dtitle\x07B", []Line{{Text: "AB"}}},
		{"UTF-8 encoded OSC", "A\xc2\x9dtitle\x07B", []Line{{Text: "AB"}}},
		{"valid C1-shaped continuation", "中文…─1️⃣", []Line{{Text: "中文…─1️⃣"}}},
		{"separator normalization", "A\u2028B\u2029C", []Line{{Text: "A B C"}}},
		{"line control in CSI", "line\x1b[1\r\n;2mnext", []Line{{Text: "line"}, {Text: "next"}}},
		{"unterminated", "ok\x1b]52;c;hidden\n\r\x1b[2Jignored", []Line{{Text: "ok"}}},
		{"cap and reset", strings.Repeat("x", MaxLineBytes-1) + "中skip\x1b[0m\n" +
			strings.Repeat("z", MaxLineBytes+4) + "\x1b]0;\rnot a reset\a\rnext",
			[]Line{{Text: strings.Repeat("x", MaxLineBytes-1), Truncated: true}, {Text: "next"}}},
		{"exact cap", strings.Repeat("a", MaxLineBytes) + "\x1b[0m\r\n", []Line{{Text: strings.Repeat("a", MaxLineBytes)}}},
		{"tab at cap", strings.Repeat("x", MaxLineBytes-2) + "\tignored", []Line{{Text: strings.Repeat("x", MaxLineBytes-2), Truncated: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(nextSize func() int) {
				var buf Buffer
				for rest := []byte(tc.input); len(rest) > 0; {
					n := min(len(rest), nextSize())
					buf.Write(Stdout, rest[:n])
					rest = rest[n:]
				}
				buf.End(Stdout)
				if got := buf.Snapshot(6); !slices.Equal(got, tc.want) {
					t.Fatalf("got %+v, want %+v", got, tc.want)
				}
			}
			check(func() int { return len(tc.input) })
			check(func() int { return 1 })
			for seed := uint64(0); seed < 12; seed++ {
				rng := rand.New(rand.NewPCG(seed, 0))
				check(func() int { return 1 + rng.IntN(37) })
			}
		})
	}
}

func TestBufferEndClearsMalformedUTF8Recovery(t *testing.T) {
	var b Buffer
	b.Write(Stdout, []byte("A\xe0\x80"))
	b.End(Stdout)
	b.Write(Stdout, []byte("\x9dtitle\x07B"))
	if got := b.Snapshot(1); !slices.Equal(got, []Line{{Text: "A��B"}}) {
		t.Fatalf("OSC after End was not suppressed: %+v", got)
	}
}

func TestBufferLiveSnapshotAndRing(t *testing.T) {
	var b Buffer
	if got := b.Snapshot(6); got != nil {
		t.Fatalf("empty snapshot = %v", got)
	}
	b.Write(Stdout, []byte("live\r"))
	before := b.Snapshot(6)
	b.Write(Stderr, []byte("err\x1b]0;hidden"))
	b.Write(Stdout, []byte("中\xe2"))
	if got := b.Snapshot(2); !slices.Equal(got, []Line{{Text: "err"}, {Text: "中"}}) {
		t.Fatalf("independent streams/incomplete UTF-8: %v", got)
	}
	b.Write(Stderr, []byte("\x1b\\!"))
	b.End(Stdout)
	if got := b.Snapshot(2); !slices.Equal(got, []Line{{Text: "err!"}, {Text: "中�"}}) {
		t.Fatalf("updated active line order: %v", got)
	}
	for i := range 10 {
		b.Write(Stream(i%2), fmt.Appendf(nil, "\r%d\n", i))
	}
	want := []Line{{Text: "4"}, {Text: "5"}, {Text: "6"}, {Text: "7"}, {Text: "8"}, {Text: "9"}}
	if got := b.Snapshot(99); !slices.Equal(got, want) {
		t.Fatalf("ring exceeded six completed lines: %v", got)
	}
	if !slices.Equal(before, []Line{{Text: "live"}}) {
		t.Fatalf("snapshot changed after ring reused storage: %v", before)
	}
}

func TestBufferConcurrentHostAccess(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		var mu sync.Mutex
		var job Buffer
		for stream := range 2 {
			wg.Go(func() {
				for range 250 {
					mu.Lock()
					job.Write(Stream(stream), []byte("进度\r👩‍💻\nnext"))
					rows := job.Snapshot(6)
					mu.Unlock()
					for _, row := range rows {
						if !utf8.ValidString(row.Text) || len(row.Text) > MaxLineBytes {
							t.Errorf("invalid snapshot: %+v", row)
						}
					}
				}
			})
		}
	}
	wg.Wait()
}

func BenchmarkBuffer(b *testing.B) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"2MiBNoLF", bytes.Repeat([]byte("a"), 2<<20)},
		{"Burst", bytes.Repeat([]byte("\x1b[36m中文\t👩‍💻1️⃣\x1b[0m\r 60%\n"), 100)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var buf Buffer
			b.SetBytes(int64(len(tc.data)))
			b.ReportAllocs()
			for b.Loop() {
				for start := 0; start < len(tc.data); start += 4096 {
					buf.Write(Stdout, tc.data[start:min(start+4096, len(tc.data))])
				}
				buf.Write(Stdout, []byte("\n"))
				_ = buf.Snapshot(6)
			}
		})
	}
}
