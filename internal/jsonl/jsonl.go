// Package jsonl reads the agents' logs, one JSON value per line, without
// holding a whole log in memory: a session that runs for days grows a log of
// hundreds of megabytes, of which most callers keep a few numbers per line
// (#580). What a line holds, and whether it is JSON at all, is the caller's to
// judge.
package jsonl

import (
	"bufio"
	"io"
)

// bufferSize is how much of a log is read at once. Most lines fit in it; a
// longer one is put together from the parts.
const bufferSize = 64 << 10

// EachLine calls fn for every line of r, without its newline, up to r's end.
// Text after the last newline is a line too: a log's last line can lack one,
// and the caller finds out whether it is whole by parsing it. There is no limit
// to a line's length. The line is only valid until fn returns.
//
// The error is r's: fn has then been called for the lines before the failure,
// not for the one it cut short.
func EachLine(r io.Reader, fn func(line []byte)) error {
	return eachLine(bufio.NewReaderSize(r, bufferSize), fn)
}

func eachLine(r *bufio.Reader, fn func(line []byte)) error {
	var long []byte // the parts read so far of a line longer than r's buffer
	for {
		part, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull && len(part) == r.Size() { // otherwise the log's reader failed with it
			long = append(long, part...)
			continue
		}
		if err != nil && err != io.EOF {
			return err
		}
		line := part
		if len(long) > 0 {
			long = append(long, part...)
			line, long = long, long[:0]
		}
		if err == io.EOF {
			if len(line) > 0 {
				fn(line)
			}
			return nil
		}
		fn(line[:len(line)-1])
	}
}
