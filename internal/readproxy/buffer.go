// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import "sync"

const copyBufferSize = 32 << 10

// copyBufferPool reuses fixed-size response-copy buffers. It never retains whole
// responses, and sync.Pool may discard entries at any collection.
type copyBufferPool struct{ pool sync.Pool }

func (p *copyBufferPool) Get() []byte {
	buffer, ok := p.pool.Get().(*[copyBufferSize]byte)
	if !ok {
		buffer = new([copyBufferSize]byte)
	}

	return buffer[:]
}

func (p *copyBufferPool) Put(buffer []byte) {
	if cap(buffer) == copyBufferSize {
		p.pool.Put((*[copyBufferSize]byte)(buffer[:copyBufferSize]))
	}
}
