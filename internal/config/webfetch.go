package config

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/HeShen-1/minicode/internal/permission"
)

type WebFetchConfig struct {
	Enabled       bool     `toml:"enabled"`
	AllowHosts    []string `toml:"allow_hosts"`
	DenyHosts     []string `toml:"deny_hosts"`
	TimeoutMS     int      `toml:"timeout_ms"`
	MaxBytes      int      `toml:"max_bytes"`
	MaxRedirects  int      `toml:"max_redirects"`
	MaxConcurrent int      `toml:"max_concurrent"`
}

func defaultWebFetch() WebFetchConfig {
	return WebFetchConfig{TimeoutMS: 15000, MaxBytes: 512 << 10, MaxRedirects: 3, MaxConcurrent: 2}
}

// Bounded 直接构造工具时也保留硬上限；零次跳转是显式禁跳。
func (w WebFetchConfig) Bounded() WebFetchConfig {
	defaults := defaultWebFetch()
	if w.TimeoutMS <= 0 {
		w.TimeoutMS = defaults.TimeoutMS
	}
	if w.MaxBytes <= 0 {
		w.MaxBytes = defaults.MaxBytes
	}
	if w.MaxConcurrent <= 0 {
		w.MaxConcurrent = defaults.MaxConcurrent
	}
	w.TimeoutMS = min(w.TimeoutMS, 60000)
	w.MaxBytes = min(w.MaxBytes, 2<<20)
	w.MaxRedirects = max(0, min(w.MaxRedirects, 5))
	w.MaxConcurrent = min(w.MaxConcurrent, 8)
	return w
}

func (w WebFetchConfig) validate(md *toml.MetaData) error {
	// TOML 解码会将 ſ 等同于 s，而 IsDefined 精确匹配。只接受小写 ASCII 键。
	for _, k := range md.Keys() {
		if strings.ToLower(k[0]) != "web_fetch" {
			continue
		}
		for _, part := range k {
			for _, r := range part {
				if r != '_' && (r < 'a' || r > 'z') {
					return fmt.Errorf("unknown configuration field %s", k)
				}
			}
		}
	}
	for name, hosts := range map[string][]string{"allow_hosts": w.AllowHosts, "deny_hosts": w.DenyHosts} {
		for _, h := range hosts {
			if !permission.ValidHostRule(h) {
				return fmt.Errorf("web_fetch.%s: invalid host pattern %q", name, h)
			}
		}
	}
	for name, value := range map[string]int{"timeout_ms": w.TimeoutMS, "max_bytes": w.MaxBytes, "max_concurrent": w.MaxConcurrent, "max_redirects": w.MaxRedirects} {
		if value < 0 || (name != "max_redirects" && value == 0) {
			return fmt.Errorf("web_fetch.%s: invalid limit %d", name, value)
		}
	}
	return nil
}

func (c *RuntimeConfig) restrictWebFetch(dst *WebFetchConfig, p WebFetchConfig, md *toml.MetaData) {
	if md.IsDefined("web_fetch", "enabled") && !p.Enabled {
		dst.Enabled = false
	}
	dst.DenyHosts = append(dst.DenyHosts, p.DenyHosts...)
	for _, key := range []string{"enabled", "allow_hosts", "timeout_ms", "max_bytes", "max_redirects", "max_concurrent"} {
		if md.IsDefined("web_fetch", key) && (key != "enabled" || p.Enabled) {
			c.Warnings = append(c.Warnings, "untrusted project: ignored web_fetch."+key)
		}
	}
}
