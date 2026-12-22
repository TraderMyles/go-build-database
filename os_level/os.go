//go:build ignore

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func main() {
	path := filepath.Join(os.TempDir(), "os_probe.bin")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()

	t0 := time.Now()
	n, err := f.Write([]byte("tx-001:120.50\n"))
	if err != nil {
		panic(err)
	}
	writeDur := time.Since(t0)

	t1 := time.Now()
	if err := f.Sync(); err != nil { // fsync / FlushFileBuffers durability boundary
		panic(err)
	}
	syncDur := time.Since(t1)

	info, err := f.Stat()
	if err != nil {
		panic(err)
	}
	fmt.Printf("path=%s wrote=%d bytes, file_size=%d, write=%v, sync=%v\n", path, n, info.Size(), writeDur, syncDur)
}
