package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// sessionPaths shares the project lookup across list, resume, stats and inspect.
// New files use a canonical path hash; legacy files keep their existing names.
func sessionPaths(root, cwd string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	canonical := cwd
	if physical, err := filepath.EvalSymlinks(cwd); err == nil {
		canonical = physical
	}
	return projectSessionPaths(root, cwd, canonical)
}

func projectSessionPaths(root, cwd, canonical string) ([]string, error) {
	dirs := []string{auditProjectDir(canonical), ProjectSlug(cwd)}
	if legacy := ProjectSlug(canonical); legacy != dirs[1] {
		dirs = append(dirs, legacy)
	}
	var paths []string
	for i, project := range dirs {
		dir := filepath.Join(root, project)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read session directory: %w", err)
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			meta, valid := auditMeta(path)
			if (i == 0 || valid && meta.Cwd != "") && !sessionMatches(meta, canonical) {
				continue
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func sessionMatches(meta event, cwd string) bool {
	if meta.Cwd == "" {
		return false
	}
	if meta.Cwd == cwd {
		return true
	}
	canonical, err := filepath.EvalSymlinks(meta.Cwd)
	return err == nil && canonical == cwd
}
