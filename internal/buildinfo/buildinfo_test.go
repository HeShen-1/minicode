package buildinfo

import (
	"encoding/json"
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	fullBI := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.4.0"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef9999"},
			{Key: "vcs.time", Value: "2026-12-20T12:00:00Z"},
			{Key: "vcs.modified", Value: "false"},
		},
	}

	cases := []struct {
		name              string
		ver, commit, date string
		bi                *debug.BuildInfo
		want              Info
	}{
		{
			name:   "ldflags override buildinfo",
			ver:    "v0.5.0",
			commit: "abc1234",
			date:   "2026-12-21T00:00:00Z",
			bi:     fullBI,
			want: Info{
				Version:   "v0.5.0",
				Commit:    "abc1234",
				Date:      "2026-12-21T00:00:00Z",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name: "fallback to module version and vcs clean",
			ver:  "dev",
			bi:   fullBI,
			want: Info{
				Version:   "v0.4.0",
				Commit:    "0123456789ab",
				Date:      "2026-12-20T12:00:00Z",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name: "devel module with dirty vcs revision",
			ver:  "dev",
			bi: &debug.BuildInfo{
				Main: debug.Module{Version: "(devel)"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "fedcba9876543210"},
					{Key: "vcs.time", Value: "2026-12-21T01:02:03Z"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: Info{
				Version:   "dev",
				Commit:    "fedcba987654-dirty",
				Date:      "2026-12-21T01:02:03Z",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name:   "vcs.modified appends dirty to injected clean commit",
			ver:    "v0.5.0",
			commit: "abc1234",
			date:   "2026-12-21T00:00:00Z",
			bi: &debug.BuildInfo{
				Main: debug.Module{Version: "(devel)"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "abc1234567890000"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: Info{
				Version:   "v0.5.0",
				Commit:    "abc1234-dirty",
				Date:      "2026-12-21T00:00:00Z",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name:   "vcs.modified does not duplicate existing dirty suffix on injected commit",
			ver:    "v0.5.0-dirty",
			commit: "abc1234-dirty",
			date:   "2026-12-21T00:00:00Z",
			bi: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: Info{
				Version:   "v0.5.0-dirty",
				Commit:    "abc1234-dirty",
				Date:      "2026-12-21T00:00:00Z",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name: "short vcs revision not truncated",
			ver:  "",
			bi: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "abc123"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: Info{
				Version:   "dev",
				Commit:    "abc123-dirty",
				Date:      "unknown",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
		{
			name: "bare dev fallback without buildinfo",
			ver:  "dev",
			bi:   nil,
			want: Info{
				Version:   "dev",
				Commit:    "none",
				Date:      "unknown",
				GoVersion: "go1.27.0",
				Platform:  "linux/amd64",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolve(tc.ver, tc.commit, tc.date, tc.bi, "go1.27.0", "linux", "amd64")
			if got != tc.want {
				t.Fatalf("resolve() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestResolveSanitizesControlAndEscapeChars(t *testing.T) {
	t.Run("strips LF CR ANSI CSI OSC and BiDi from injected metadata", func(t *testing.T) {
		got := resolve(
			"\x1b[31mv0.4.0\x1b[0m\n\r\u202e",
			"abc\r123\x1b]52;c;ZGF0YQ==\x07\n",
			"2026-12-21T00:00:00Z\x1b]8;;https://evil.example\x1b\\\u2028",
			nil, "go1.27.0", "linux", "amd64",
		)
		want := Info{
			Version:   "v0.4.0",
			Commit:    "abc123",
			Date:      "2026-12-21T00:00:00Z",
			GoVersion: "go1.27.0",
			Platform:  "linux/amd64",
		}
		if got != want {
			t.Fatalf("resolve() = %+v, want %+v", got, want)
		}
		line := got.String()
		if strings.ContainsAny(line, "\n\r\x1b\x07") {
			t.Fatalf("String() leaked control/escape chars: %q", line)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if strings.Contains(string(raw), `\u001b`) || strings.Contains(string(raw), `\n`) || strings.Contains(string(raw), `\r`) {
			t.Fatalf("JSON leaked control/escape chars: %s", raw)
		}
	})

	t.Run("empty after sanitization falls back to defaults", func(t *testing.T) {
		got := resolve(
			"\x1b[31m\x1b[0m\r\n",
			"\x1b]0;title\x07\t\n",
			"\u202e\u2028\r",
			nil, "go1.27.0", "linux", "amd64",
		)
		want := Info{
			Version:   "dev",
			Commit:    "none",
			Date:      "unknown",
			GoVersion: "go1.27.0",
			Platform:  "linux/amd64",
		}
		if got != want {
			t.Fatalf("resolve() = %+v, want %+v", got, want)
		}
	})
}

func TestInfoStringAndJSON(t *testing.T) {
	info := Info{
		Version:   "v0.3.0",
		Commit:    "abc1234",
		Date:      "2026-12-21T00:00:00Z",
		GoVersion: "go1.27.0",
		Platform:  "linux/amd64",
	}
	wantStr := "minicode v0.3.0 (commit abc1234, built 2026-12-21T00:00:00Z, go1.27.0, linux/amd64)"
	if got := info.String(); got != wantStr {
		t.Fatalf("String() = %q, want %q", got, wantStr)
	}

	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var fields map[string]string
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	wantFields := map[string]string{
		"version":    "v0.3.0",
		"commit":     "abc1234",
		"date":       "2026-12-21T00:00:00Z",
		"go_version": "go1.27.0",
		"platform":   "linux/amd64",
	}
	if len(fields) != len(wantFields) {
		t.Fatalf("JSON key count = %d, want %d (%s)", len(fields), len(wantFields), raw)
	}
	for k, want := range wantFields {
		if fields[k] != want {
			t.Errorf("JSON[%q] = %q, want %q", k, fields[k], want)
		}
	}
}

func TestShortVersionReadsInjectedVar(t *testing.T) {
	origVer, origCommit, origDate := Version, Commit, Date
	t.Cleanup(func() {
		Version, Commit, Date = origVer, origCommit, origDate
	})
	Version = "\x1b[32mv1.2.3-rc1\x1b[0m\n"
	Commit = "deadbeef"
	Date = "2026-12-21T00:00:00Z"

	if got := ShortVersion(); got != "v1.2.3-rc1" {
		t.Fatalf("ShortVersion() = %q, want %q", got, "v1.2.3-rc1")
	}
}
