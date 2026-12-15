package limiter

import (
	"errors"
	"io"
	"testing"
)

type eofReader struct {
	data []byte
	done bool
}

func (r *eofReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	n := copy(p, r.data)
	return n, io.EOF
}

func (r *eofReader) Close() error { return nil }

type zeroReader struct{}

func (zeroReader) Read([]byte) (int, error) { return 0, nil }
func (zeroReader) Close() error             { return nil }

func TestLimitCheckerCountsFinalRead(t *testing.T) {
	lc := &limitChecker{ReadCloser: &eofReader{data: []byte("hello")}}
	lc.status.TotalBytes = 5

	buf := make([]byte, 5)
	n, err := lc.Read(buf)
	if n != 5 {
		t.Fatalf("Read returned %d bytes, want 5", n)
	}
	if !errors.Is(err, io.EOF) {
		t.Fatalf("Read returned error %v, want io.EOF", err)
	}
	if lc.status.Bytes != 5 {
		t.Errorf("Bytes = %d, want 5", lc.status.Bytes)
	}
	if lc.status.Progress != "100.0%" {
		t.Errorf("Progress = %q, want %q", lc.status.Progress, "100.0%")
	}
	if lc.status.TimeRem != 0 {
		t.Errorf("TimeRem = %s, want 0", lc.status.TimeRem)
	}
}

func TestLimitCheckerZeroAverageRate(t *testing.T) {
	lc := &limitChecker{ReadCloser: zeroReader{}}
	lc.status.TotalBytes = 10

	if _, err := lc.Read(make([]byte, 4)); err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if lc.status.AvgRate != 0 {
		t.Errorf("AvgRate = %d, want 0", lc.status.AvgRate)
	}
	if lc.status.TimeRem != 0 {
		t.Errorf("TimeRem = %s, want 0", lc.status.TimeRem)
	}
	if lc.status.Progress != "0.0%" {
		t.Errorf("Progress = %q, want %q", lc.status.Progress, "0.0%")
	}
}
