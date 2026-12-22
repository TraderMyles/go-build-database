//go:build ignore

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	dir, err := os.MkdirTemp(os.TempDir(), "atomic-probe-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	finalPath := filepath.Join(dir, "wal.log")
	tmpPath := filepath.Join(dir, "wal.log.tmp")

	// Seed an initial file so we can verify replacement.
	if err := os.WriteFile(finalPath, []byte("old-state\n"), 0o600); err != nil {
		panic(err)
	}

	// Stage new bytes in a temp file and flush before swapping.
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		panic(err)
	}
	if _, err := f.Write([]byte("new-state\n")); err != nil {
		f.Close()
		panic(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		panic(err)
	}
	if err := f.Close(); err != nil {
		panic(err)
	}

	// Swap into place via rename syscall (MoveFileEx on Windows, rename(2) on POSIX).
	if err := os.Rename(tmpPath, finalPath); err != nil {
		panic(err)
	}

	data, err := os.ReadFile(finalPath)
	if err != nil {
		panic(err)
	}
	_, tmpErr := os.Stat(tmpPath)
	fmt.Printf("content=%q tmp_exists=%v\n", string(data), !os.IsNotExist(tmpErr))
}