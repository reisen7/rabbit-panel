//go:build linux

package update

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func lockUpdateFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errUpdateTaskActive
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
