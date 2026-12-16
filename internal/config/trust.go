package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func configDirectory() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "minicode"), nil
}

func CanonicalProject(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("project path must not be empty")
	}
	orig := path
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		physCWD, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			return "", formatProjectPathErr(cwd, err)
		}
		// Prepend physical CWD without filepath.Join/Clean so "sym/.." is not lexically collapsed.
		path = physCWD + string(filepath.Separator) + path
	}
	// Resolve symlinks left-to-right before Abs() so "sym/.." resolves to sym's physical parent.
	physical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", formatProjectPathErr(orig, err)
	}
	abs, err := filepath.Abs(physical)
	if err != nil {
		return "", formatProjectPathErr(orig, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", formatProjectPathErr(orig, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("project path is not a directory: %q", abs)
	}
	return abs, nil
}

func formatProjectPathErr(path string, err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("project path %q: %w", path, pe.Err)
	}
	return fmt.Errorf("project path %q: %w", path, err)
}

// TrustStore stores exact physical directories. Trust does not include descendants.
type TrustStore struct{ Path string }

func UserTrustStore() (TrustStore, error) {
	if path := os.Getenv("MINICODE_TRUST_STORE"); path != "" {
		return TrustStore{Path: path}, nil
	}
	dir, err := configDirectory()
	return TrustStore{Path: filepath.Join(dir, "trusted_projects.json")}, err
}

func (s TrustStore) Projects() ([]string, error) {
	f, err := os.Open(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("trust store must be a private regular file: %s", s.Path)
	}
	var paths []string
	if err := json.NewDecoder(f).Decode(&paths); err != nil {
		return nil, fmt.Errorf("read trust store %s: %w", s.Path, err)
	}
	return paths, nil
}

func (s TrustStore) Set(project string, trusted bool) error {
	path, err := CanonicalProject(project)
	if err != nil {
		return err
	}
	paths, err := s.Projects()
	if err != nil {
		return err
	}
	paths = slices.DeleteFunc(paths, func(p string) bool { return p == path })
	if trusted {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".trust-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(paths); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.Path)
}
