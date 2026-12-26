//go:build !windows

package ui

import "os"

// enableVT: terminals elsewhere understand colour and cursor codes.
func enableVT(*os.File) bool { return true }
