// Package zsttest makes Zstandard files for tests: the standard library has
// no encoder.
package zsttest

import "encoding/binary"

// Frame returns a Zstandard file holding b, uncompressed: the format allows
// blocks that are the data as it is.
func Frame(b []byte) []byte {
	const (
		single   = 1 << 5 // the frame is read with one buffer, of the content's size
		size4    = 2 << 6 // the content's size takes 4 bytes
		maxBlock = 128 << 10
	)
	out := []byte{0x28, 0xb5, 0x2f, 0xfd, single | size4}
	out = binary.LittleEndian.AppendUint32(out, uint32(len(b)))
	for {
		n := min(len(b), maxBlock)
		header := uint32(n) << 3 // of a raw block
		if n == len(b) {
			header |= 1 // the last one
		}
		out = append(out, byte(header), byte(header>>8), byte(header>>16))
		out = append(out, b[:n]...)
		if b = b[n:]; len(b) == 0 {
			return out
		}
	}
}
