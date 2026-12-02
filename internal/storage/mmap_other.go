// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package storage

import "io"

// mapFile reads the whole data file when mmap is unavailable. Blocks are
// small enough that this stays practical; it just loses the page cache
// sharing across restarts.
func (b *Block) mapFile() error {
	data, err := io.ReadAll(b.f)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return io.ErrUnexpectedEOF
	}
	b.data = data
	b.mmapped = false
	return nil
}

func munmap([]byte) {}
