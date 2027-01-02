package upstreamaudit

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	upstream "github.com/go-git/go-git/v5/plumbing"
	upreader "github.com/go-git/go-git/v5/plumbing/format/packfile"
	local "github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	localreader "github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/packfile"
)

func upstreamBase() *upstream.MemoryObject {
	o := &upstream.MemoryObject{}
	_, _ = o.Write([]byte("abcdefghijklmnopqrst"))
	return o
}
func localBase() *local.MemoryObject {
	o := &local.MemoryObject{}
	_, _ = o.Write([]byte("abcdefghijklmnopqrst"))
	return o
}
func readDelta(t *testing.T, open func() (io.ReadCloser, error)) ([]byte, error) {
	t.Helper()
	r, err := open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
func TestReleasedReaderBackwardsCopies(t *testing.T) {
	for _, tc := range []struct {
		delta []byte
		want  string
	}{{[]byte{20, 3, 0x91, 10, 1, 0x90, 1, 0x91, 13, 1}, "kan"}, {[]byte{20, 4, 0x91, 10, 1, 0x90, 1, 0x91, 13, 1, 0x91, 2, 1}, "kanc"}} {
		got, err := readDelta(t, func() (io.ReadCloser, error) {
			return upreader.ReaderFromDelta(upstreamBase(), bytes.NewReader(tc.delta))
		})
		if err != nil || string(got) != tc.want {
			t.Fatalf("upstream: %q %v", got, err)
		}
	}
}
func TestTruncatedInsertionRetirementGate(t *testing.T) {
	delta := []byte{20, 3, 3, 'x'}
	got, err := readDelta(t, func() (io.ReadCloser, error) { return localreader.ReaderFromDelta(localBase(), bytes.NewReader(delta)) })
	if !errors.Is(err, localreader.ErrInvalidDelta) {
		t.Fatalf("maintained reader accepted %q, %v", got, err)
	}
	got, err = readDelta(t, func() (io.ReadCloser, error) { return upreader.ReaderFromDelta(upstreamBase(), bytes.NewReader(delta)) })
	if !errors.Is(err, upreader.ErrInvalidDelta) {
		if os.Getenv("DIRCUE_UPSTREAM_RETIREMENT_GATE") == "1" {
			t.Fatalf("upstream returned %q, %v for truncated delta", got, err)
		}
		t.Logf("retained divergence: upstream returned %q, %v for truncated delta", got, err)
	}
}
func BenchmarkReleasedRepeatedRewinds(b *testing.B) {
	delta := []byte{20, 4, 0x91, 10, 1, 0x90, 1, 0x91, 13, 1, 0x91, 2, 1}
	for b.Loop() {
		r, err := upreader.ReaderFromDelta(upstreamBase(), bytes.NewReader(delta))
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.Copy(io.Discard, r)
		_ = r.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkMaintainedRepeatedRewinds(b *testing.B) {
	delta := []byte{20, 4, 0x91, 10, 1, 0x90, 1, 0x91, 13, 1, 0x91, 2, 1}
	for b.Loop() {
		r, err := localreader.ReaderFromDelta(localBase(), bytes.NewReader(delta))
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.Copy(io.Discard, r)
		_ = r.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestShortBaseRetirementGate(t *testing.T) {
	delta := []byte{20, 10, 0x90, 10}
	a := &local.MemoryObject{}
	_, _ = a.Write([]byte("short"))
	a.SetSize(20)
	got, err := readDelta(t, func() (io.ReadCloser, error) { return localreader.ReaderFromDelta(a, bytes.NewReader(delta)) })
	if !errors.Is(err, localreader.ErrInvalidDelta) {
		t.Fatalf("maintained reader accepted %q: %v", got, err)
	}
	b := &upstream.MemoryObject{}
	_, _ = b.Write([]byte("short"))
	b.SetSize(20)
	got, err = readDelta(t, func() (io.ReadCloser, error) { return upreader.ReaderFromDelta(b, bytes.NewReader(delta)) })
	if !errors.Is(err, upreader.ErrInvalidDelta) {
		if os.Getenv("DIRCUE_UPSTREAM_RETIREMENT_GATE") == "1" {
			t.Fatalf("upstream accepted short base %q, %v", got, err)
		}
		t.Logf("retained divergence: short base returned %q, %v", got, err)
	}
}

func appendVarint(dst []byte, n int) []byte {
	for n >= 128 {
		dst = append(dst, byte(n&127)|128)
		n >>= 7
	}
	return append(dst, byte(n))
}
func rewindDelta() []byte {
	d := appendVarint(nil, 1<<20)
	d = appendVarint(d, 32)
	for i := 0; i < 16; i++ {
		d = append(d, 0x94, 0x0e, 1, 0x90, 1)
	}
	return d
}
func BenchmarkReleasedLongRewinds(b *testing.B) {
	obj := &upstream.MemoryObject{}
	_, _ = obj.Write(bytes.Repeat([]byte("x"), 1<<20))
	delta := rewindDelta()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r, err := upreader.ReaderFromDelta(obj, bytes.NewReader(delta))
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.Copy(io.Discard, r)
		_ = r.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkMaintainedLongRewinds(b *testing.B) {
	obj := &local.MemoryObject{}
	_, _ = obj.Write(bytes.Repeat([]byte("x"), 1<<20))
	delta := rewindDelta()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r, err := localreader.ReaderFromDelta(obj, bytes.NewReader(delta))
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.Copy(io.Discard, r)
		_ = r.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}

type failReopenBase struct {
	*upstream.MemoryObject
	opens  int
	closed chan struct{}
}
type closeNotify struct {
	io.Reader
	closed chan struct{}
}

func (r *closeNotify) Close() error { close(r.closed); return nil }
func (o *failReopenBase) Reader() (io.ReadCloser, error) {
	o.opens++
	if o.opens > 1 {
		return nil, errors.New("injected reopen failure")
	}
	return &closeNotify{Reader: bytes.NewReader([]byte("abcdefghijklmnopqrst")), closed: o.closed}, nil
}
func TestReleasedFailedReopenIsReportedAndClosed(t *testing.T) {
	b := &failReopenBase{MemoryObject: upstreamBase(), closed: make(chan struct{})}
	delta := []byte{20, 2, 0x91, 10, 1, 0x90, 1}
	_, err := readDelta(t, func() (io.ReadCloser, error) { return upreader.ReaderFromDelta(b, bytes.NewReader(delta)) })
	if !errors.Is(err, upreader.ErrInvalidDelta) {
		t.Fatalf("got %v", err)
	}
	<-b.closed
}
