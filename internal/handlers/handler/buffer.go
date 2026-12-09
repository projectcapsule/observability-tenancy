package handler

import "sync"

// Large batches must not permanently enlarge the pools. The runtime may also
// discard pooled buffers at GC; correctness never relies on their reuse.
const maxPooledBufferSize = 1024 * 1024

type buffer struct {
	bytes []byte
}

var buffers sync.Pool

func acquireBuffer(size int) *buffer {
	b, ok := buffers.Get().(*buffer)
	if !ok {
		b = &buffer{}
	}

	if cap(b.bytes) < size {
		b.bytes = make([]byte, size)
	} else {
		b.bytes = b.bytes[:size]
	}

	return b
}

func releaseBuffer(b *buffer) {
	if cap(b.bytes) <= maxPooledBufferSize {
		b.bytes = b.bytes[:0]
		buffers.Put(b)
	}
}
