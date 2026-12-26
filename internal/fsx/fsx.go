// Package fsx holds the file system steps that make btproxy's saves survive a power cut, which on router flash
// can otherwise lose a file that was renamed into place moments before.
package fsx

import (
	"errors"
	"os"
	"runtime"
	"syscall"
)

// SyncDir makes a rename into dir survive a power cut. Windows cannot sync a directory, and some file systems
// refuse to, which is no reason to fail a save.
func SyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	d.Close()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}
