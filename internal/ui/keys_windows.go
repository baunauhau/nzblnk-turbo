package ui

import (
	"os"

	"golang.org/x/sys/windows"
)

// keyMode hands keys over one by one without echo (line input off, Ctrl+C still ends the
// program); restore undoes it.
func keyMode(f *os.File) (restore func(), ok bool) {
	h := windows.Handle(f.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return nil, false
	}
	if err := windows.SetConsoleMode(h, old&^(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT)); err != nil {
		return nil, false
	}
	return func() { windows.SetConsoleMode(h, old) }, true
}
