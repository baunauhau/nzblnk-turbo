//go:build !linux && !darwin && !windows

package ui

import "os"

func keyMode(*os.File) (func(), bool) { return nil, false }
