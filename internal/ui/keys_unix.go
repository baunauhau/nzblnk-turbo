//go:build linux || darwin

package ui

import (
	"os"

	"golang.org/x/sys/unix"
)

// keyMode hands keys over one by one without echo (the terminal's line editing off,
// Ctrl+C still a signal); restore undoes it.
func keyMode(f *os.File) (restore func(), ok bool) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, false
	}
	t := *old
	t.Lflag &^= unix.ICANON | unix.ECHO
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, setTermios, &t); err != nil {
		return nil, false
	}
	return func() { unix.IoctlSetTermios(fd, setTermios, old) }, true
}
