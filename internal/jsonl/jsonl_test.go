package jsonl

import (
	"bufio"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

// split is the lines EachLine is to visit: the whole text cut at its newlines,
// with nothing after the last one when the text ends in it.
func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// EachLine visits the lines of the whole text wherever the buffer and the
// reader's own parts cut them, a line longer than the buffer included.
func TestEachLine(t *testing.T) {
	const small = 16 // bufio's smallest buffer
	x := func(n int) string { return strings.Repeat("x", n) }
	texts := map[string]string{
		"empty":                       "",
		"one newline":                 "\n",
		"no newline":                  "a",
		"ends in a newline":           "a\nb\n",
		"ends without a newline":      "a\nb",
		"blank lines":                 "\n\na\n\n\nb\n\n",
		"CRLF":                        "a\r\nb\r\n",
		"a line longer than the rest": "a\n" + x(5*small) + "\nb\n",
		"long lines in a row":         x(3*small) + "\n" + x(2*small+1) + "\n" + x(4*small-1) + "\n",
		"a short line after a long":   x(5*small) + "\n\nb",
		"a long last line":            "a\n" + x(5*small),
	}
	for _, n := range []int{small - 2, small - 1, small, small + 1, 2*small - 1, 2 * small, 2*small + 1} {
		texts["a line of "+x(n)] = x(n) + "\nb\n" + x(n)
	}
	readers := map[string]func(io.Reader) io.Reader{
		"as it is":          func(r io.Reader) io.Reader { return r },
		"a byte at a time":  iotest.OneByteReader,
		"half of each read": iotest.HalfReader,
		"EOF with the data": iotest.DataErrReader,
	}
	for name, text := range texts {
		for how, wrap := range readers {
			var got []string
			if err := eachLine(wrap(strings.NewReader(text)), small, func(line []byte) {
				got = append(got, string(line))
			}); err != nil {
				t.Errorf("%s, %s: %v", name, how, err)
			}
			if want := split(text); !slices.Equal(got, want) {
				t.Errorf("%s, %s: lines %q, want %q", name, how, got, want)
			}
		}
	}

	// The same through EachLine and its own buffer.
	text := "a\n" + x(bufferSize-3) + "\n" + x(bufferSize) + "\n" + x(3*bufferSize+7) + "\nb"
	var got []string
	if err := EachLine(strings.NewReader(text), func(line []byte) { got = append(got, string(line)) }); err != nil || !slices.Equal(got, split(text)) {
		t.Errorf("EachLine: %d lines, %v, want the %d of the text", len(got), err, len(split(text)))
	}
}

// A reader that fails ends the lines with its error, whether it fails between
// two lines or within one, short or long: the line it cut is not visited, since
// what there is of it isn't the log's.
func TestEachLineReadError(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"at once", "", nil},
		{"between lines", "a\nb\n", []string{"a", "b"}},
		{"within a line", "a\nb", []string{"a"}},
		{"within a long line", "a\n" + strings.Repeat("x", 100), []string{"a"}},
		{"after a full buffer", strings.Repeat("x", 16), nil},
		{"after two full buffers", strings.Repeat("x", 32), nil},
	} {
		// The second is the error by which bufio itself says that a line goes on.
		for _, broken := range []error{errors.New("broken"), bufio.ErrBufferFull} {
			for how, wrap := range map[string]func(io.Reader) io.Reader{
				"after the data": func(r io.Reader) io.Reader { return r },
				"with the data":  iotest.DataErrReader,
			} {
				var got []string
				r := io.MultiReader(strings.NewReader(c.text), &failOnce{err: broken})
				err := eachLine(wrap(r), 16, func(line []byte) { got = append(got, string(line)) })
				if !errors.Is(err, broken) || !slices.Equal(got, c.want) {
					t.Errorf("%s, %s: lines %q, error %v, want %q and the reader's error %v", c.name, how, got, err, c.want, broken)
				}
			}
		}
	}
}

// failOnce returns err once and then EOF, so an error that is passed over is
// not seen again.
type failOnce struct{ err error }

func (r *failOnce) Read([]byte) (n int, err error) {
	err, r.err = r.err, io.EOF
	return 0, err
}
