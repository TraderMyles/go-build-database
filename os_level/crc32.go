//go:build ignore

package main

import (
	"fmt"
	"hash/crc32"
)

func main() {
	data := []byte("golang checksum example")
	crc32q := crc32.MakeTable(crc32.IEEE)
	checksum := crc32.Checksum(data, crc32q)
	fmt.Printf("CRC32 Checksum: %x\n", checksum)
}
