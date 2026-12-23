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
	return eachLine(r, bufferSize, fn)
}

func eachLine(r io.Reader, size int, fn func(line []byte)) error {
	src := &source{r: r}
	buf := bufio.NewReaderSize(src, size)
	var long []byte // the parts read so far of a line longer than buf
	for {
		part, err := buf.ReadSlice('\n')
		if err == bufio.ErrBufferFull && src.err == nil { // buf's own, not r's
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

// source is r, keeping the error its last read returned: a bufio.Reader hands
// on what r returns, which can be the error it has for a full buffer.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (n int, err error) {
	n, s.err = s.r.Read(p)
	return n, s.err
}
