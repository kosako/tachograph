package zst

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/kosako/tachograph/internal/zst/zsttest"
)

func decompress(t *testing.T, b []byte) ([]byte, error) {
	t.Helper()
	r, err := NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return io.ReadAll(r)
}

// rolloutText is what testdata/rollout.jsonl.zst holds: over 128 KiB, a
// block's most, so that there are several, which refer to each other's text.
// The file is the zstd command's (-3 --no-check), whose settings are those
// Codex compresses with; to make it again, write this text to a file and
// compress that.
func rolloutText() []byte {
	var b bytes.Buffer
	x := int64(1)
	for i := range 1200 {
		x = (x*1103515245 + 12345) & 0x7fffffff
		fmt.Fprintf(&b, `{"timestamp":"2026-12-%02dT%02d:%02d:%02d.%03dZ","type":"event_msg","payload":{"type":"token_count","total_tokens":%d,"text":"%s"}}`+"\n",
			i%28+1, i%24, i%60, x%60, x%1000, x, strings.Repeat("あa", int(x%40)))
	}
	return b.Bytes()
}

// streamed is a frame that doesn't say its content's size, and asks for a
// window of 16 MiB: twice what Go keeps, which only data this far back needs.
var streamed = []byte{0x28, 0xb5, 0x2f, 0xfd, 0, 14 << 3, 4<<3 | 1, 0, 0, 'a', '\n', 'b', '\n'}

// This is the test that fails should a Go release change what debug/elf reads
// or how.
func TestNewReader(t *testing.T) {
	compressed, err := os.ReadFile("testdata/rollout.jsonl.zst")
	if err != nil {
		t.Fatal(err)
	}
	long := bytes.Repeat([]byte("0123456789abcdef"), 20<<10) // 320 KiB
	for name, c := range map[string]struct{ file, want []byte }{
		"no size, wide window": {streamed, []byte("a\nb\n")},
		"compressed by zstd":   {compressed, rolloutText()},
		"no text":              {zsttest.Frame(nil), nil},
		"one block":            {zsttest.Frame([]byte("a\nb\n")), []byte("a\nb\n")},
		"several blocks":       {zsttest.Frame(long), long},
		"two frames":           {append(zsttest.Frame([]byte("a\n")), zsttest.Frame([]byte("b\n"))...), []byte("a\nb\n")},
	} {
		if got, err := decompress(t, c.file); err != nil || !bytes.Equal(got, c.want) {
			t.Errorf("%s: %d bytes, %v, want %d", name, len(got), err, len(c.want))
		}
	}
}

// Whatever is missing from a file's end, or isn't Zstandard at all, is an
// error rather than a shorter text: a total over it would be too small.
func TestNewReaderDamaged(t *testing.T) {
	compressed, err := os.ReadFile("testdata/rollout.jsonl.zst")
	if err != nil {
		t.Fatal(err)
	}
	raw := zsttest.Frame([]byte("one line\nanother\n"))
	var cut [][]byte
	for n := range raw {
		cut = append(cut, raw[:n])
	}
	for n := range streamed {
		cut = append(cut, streamed[:n])
	}
	for n := 0; n < len(compressed); n += 97 {
		cut = append(cut, compressed[:n])
	}
	for _, b := range append(cut, compressed[:len(compressed)-1]) {
		if got, err := decompress(t, b); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("cut to %d bytes: read %d bytes, %v, want an unexpected EOF", len(b), len(got), err)
		}
	}
	for name, b := range map[string][]byte{
		"plain text":            []byte("{\"type\":\"event_msg\"}\n"),
		"text after the frame":  append(zsttest.Frame([]byte("a\n")), "b\n"...),
		"a header that is off":  append([]byte{0x29}, raw[1:]...),
		"a block type that isn": append(append([]byte{}, raw[:9]...), raw[9]|3<<1, raw[10], raw[11]),
	} {
		if got, err := decompress(t, b); err == nil {
			t.Errorf("%s: read %q, want an error", name, got)
		}
	}
	failing := errors.New("broken")
	r, err := NewReader(failingReaderAt{failing}, 100)
	if err == nil {
		_, err = io.ReadAll(r)
	}
	if !errors.Is(err, failing) {
		t.Errorf("a file that can't be read: %v, want its reader's error", err)
	}
}

type failingReaderAt struct{ err error }

func (r failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, r.err }
