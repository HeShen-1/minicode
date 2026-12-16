//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package sessions

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockSession(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
