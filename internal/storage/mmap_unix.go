// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package storage

import (
	"fmt"
	"syscall"
)

// mapFile memory-maps the block's data file. Reads then go through the page
// cache: the first touch of a chunk is a page fault from disk, later reads
// are memory speed, and the kernel read-ahead handles sequential scans.
func (b *Block) mapFile() error {
	st, err := b.f.Stat()
	if err != nil {
		return err
	}
	size := int(st.Size())
	if size == 0 {
		return fmt.Errorf("storage: block %s has an empty data file", b.dir)
	}
	data, err := syscall.Mmap(int(b.f.Fd()), 0, size, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	b.data = data
	b.mmapped = true
	return nil
}

func munmap(data []byte) {
	_ = syscall.Munmap(data)
}
