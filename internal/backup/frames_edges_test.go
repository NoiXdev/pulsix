package backup

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

var errSource = errors.New("source failed")

// failingWriter refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errSource }

// TestFrameWriterKeepsItsFirstFailure: a write that fails makes every
// later call answer the same failure.
func TestFrameWriterKeepsItsFirstFailure(t *testing.T) {
	fw := NewFrameWriter(failingWriter{})
	err := fw.Begin("t", []string{"id"})
	if !errors.Is(err, errSource) || !strings.HasPrefix(err.Error(), "write backup frame: ") {
		t.Fatalf("Begin = %v", err)
	}
	if again := fw.Begin("u", nil); !errors.Is(again, errSource) {
		t.Fatalf("second Begin = %v, want the first failure", again)
	}
}

// pausingReader answers (0, nil) a few times before each read, as a
// decrypting reader may while it waits for a full block.
type pausingReader struct {
	r      io.Reader
	pauses int
}

func (p *pausingReader) Read(b []byte) (int, error) {
	if p.pauses > 0 {
		p.pauses--
		return 0, nil
	}
	return p.r.Read(b)
}

// TestFrameReaderEdges: the reader's answers to sources that pause, fail
// or end with their last bytes, and to a caller that reads a table's data
// at the wrong time.
func TestFrameReaderEdges(t *testing.T) {
	var full bytes.Buffer
	writeSampleFrames(t, &full)

	t.Run("a source that pauses after the manifest", func(t *testing.T) {
		pr := &pausingReader{r: bytes.NewReader(nil), pauses: 3}
		fr := NewFrameReader(io.MultiReader(bytes.NewReader(full.Bytes()), pr))
		if err := drain(t, fr); err != nil {
			t.Fatalf("err = %v, want a clean end", err)
		}
	})

	t.Run("a source that fails after the manifest", func(t *testing.T) {
		fr := NewFrameReader(io.MultiReader(bytes.NewReader(full.Bytes()), iotest.ErrReader(errSource)))
		if err := drain(t, fr); !errors.Is(err, errSource) {
			t.Fatalf("err = %v, want the source's failure", err)
		}
		if _, again := fr.Next(); !errors.Is(again, errSource) {
			t.Fatalf("Next after the failure = %v, want it again", again)
		}
	})

	t.Run("a source that ends with its last bytes", func(t *testing.T) {
		fr := NewFrameReader(iotest.DataErrReader(bytes.NewReader(full.Bytes())))
		if err := drain(t, fr); err != nil {
			t.Fatalf("err = %v, want a clean end", err)
		}
	})

	t.Run("a source that fails inside a data frame", func(t *testing.T) {
		cut := bytes.Index(full.Bytes(), []byte("alice"))
		fr := NewFrameReader(io.MultiReader(bytes.NewReader(full.Bytes()[:cut]), iotest.ErrReader(errSource)))
		if err := drain(t, fr); !errors.Is(err, errSource) {
			t.Fatalf("err = %v, want the source's failure", err)
		}
	})

	t.Run("a stream that ends inside a data frame", func(t *testing.T) {
		cut := bytes.Index(full.Bytes(), []byte("alice"))
		fr := NewFrameReader(iotest.DataErrReader(bytes.NewReader(full.Bytes()[:cut+2])))
		if err := drain(t, fr); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("err = %v, want ErrCorrupt", err)
		}
	})

	t.Run("a table end that is not json", func(t *testing.T) {
		in := bytes.Join([][]byte{rawFrame('T', `{"name":"a"}`), rawFrame('E', "nope")}, nil)
		fr := NewFrameReader(bytes.NewReader(in))
		tbl, err := fr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(tbl.Data); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("read = %v, want ErrCorrupt", err)
		}
		if _, err := tbl.Data.Read(make([]byte, 1)); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("read after the failure = %v, want it again", err)
		}
	})

	t.Run("a stream that ends inside a table", func(t *testing.T) {
		fr := NewFrameReader(bytes.NewReader(rawFrame('T', `{"name":"a"}`)))
		tbl, err := fr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(tbl.Data); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("read = %v, want ErrCorrupt", err)
		}
	})

	t.Run("skipping a broken table", func(t *testing.T) {
		in := bytes.Join([][]byte{rawFrame('T', `{"name":"a"}`), rawFrame('X', "")}, nil)
		fr := NewFrameReader(bytes.NewReader(in))
		if _, err := fr.Next(); err != nil {
			t.Fatal(err)
		}
		if _, err := fr.Next(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("Next over a broken table = %v, want ErrCorrupt", err)
		}
	})

	t.Run("data read at the wrong time", func(t *testing.T) {
		fr := NewFrameReader(bytes.NewReader(full.Bytes()))
		first, err := fr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(first.Data); err != nil {
			t.Fatal(err)
		}
		if n, err := first.Data.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Fatalf("read after the table's end = %d, %v; want EOF", n, err)
		}
		if _, err := fr.Next(); err != nil {
			t.Fatal(err)
		}
		if _, err := first.Data.Read(make([]byte, 1)); err == nil || !strings.Contains(err.Error(), "table data read after Next") {
			t.Fatalf("stale read = %v", err)
		}
	})
}

// drain reads every table to its end and returns the first failure, nil
// for a clean end.
func drain(t *testing.T, fr *FrameReader) error {
	t.Helper()
	for {
		tbl, err := fr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, tbl.Data); err != nil {
			return err
		}
	}
}
