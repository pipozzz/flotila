package mask

import (
	"bytes"
	"io"
	"sync"
)

// MaxHold is how much of an unfinished line a Writer keeps back waiting
// for its end; a longer one is masked and written as it is.
const MaxHold = 16 << 10

// Writer masks a stream line by line: a secret split over two writes is
// still found as long as both halves are in one line. What is held back
// goes out with Flush. Hit, when set, is called with the keys found.
// Safe for concurrent use.
type Writer struct {
	W   io.Writer
	M   *Matcher
	Hit func(keys []string)

	mu   sync.Mutex
	hold []byte
}

// NewWriter returns w unchanged in effect when m is nil.
func NewWriter(w io.Writer, m *Matcher, hit func([]string)) *Writer {
	return &Writer{W: w, M: m, Hit: hit}
}

func (w *Writer) Write(p []byte) (int, error) {
	if w.M == nil {
		return w.W.Write(p)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	buf := append(w.hold, p...)
	cut := bytes.LastIndexByte(buf, '\n') + 1
	if len(buf)-cut > MaxHold {
		cut = len(buf)
	}
	if cut > 0 {
		if err := w.emit(buf[:cut]); err != nil {
			w.hold = nil
			return 0, err
		}
	}
	w.hold = append([]byte(nil), buf[cut:]...)
	return len(p), nil
}

// Pending says whether part of a line is held back.
func (w *Writer) Pending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.hold) > 0
}

// Flush writes what is held back.
func (w *Writer) Flush() error {
	if w.M == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.hold) == 0 {
		return nil
	}
	h := w.hold
	w.hold = nil
	return w.emit(h)
}

func (w *Writer) emit(b []byte) error {
	out, keys := w.M.Bytes(b)
	if len(keys) > 0 && w.Hit != nil {
		w.Hit(keys)
	}
	_, err := w.W.Write(out)
	return err
}
