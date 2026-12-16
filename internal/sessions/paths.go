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
	canonical, err := canonicalWorkspace(cwd)
	if err != nil {
		return nil, err
	}
	dirs := []string{projectDir(canonical), auditProjectDir(canonical), ProjectSlug(cwd)}
	if legacy := ProjectSlug(canonical); legacy != dirs[2] {
		dirs = append(dirs, legacy)
	}
	var paths []string
	for _, project := range dirs {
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
			if !valid || !sessionMatches(meta, canonical) {
				continue
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func canonicalWorkspace(cwd string) (string, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	physical, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) {
		return abs, nil
	}
	return physical, err
}

func sessionMatches(meta event, cwd string) bool {
	if !filepath.IsAbs(meta.Cwd) {
		return false
	}
	canonical, err := canonicalWorkspace(meta.Cwd)
	return err == nil && canonical == cwd
}
