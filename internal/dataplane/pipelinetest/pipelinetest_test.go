package pipelinetest_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/dataplane/pipelinetest"
)

type spyT struct {
	testing.TB
	errors []string
}

func (s *spyT) Helper() {}

func (s *spyT) Errorf(format string, args ...any) {
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}

func middleware(body func(f *dataplane.Frame, next dataplane.Handler) error) dataplane.Middleware {
	return func(next dataplane.Handler) dataplane.Handler {
		return dataplane.HandlerFunc(func(f *dataplane.Frame) error { return body(f, next) })
	}
}

func TestRun_nextに渡したフレームを記録する(t *testing.T) {
	spy := &spyT{TB: t}
	mw := middleware(func(f *dataplane.Frame, next dataplane.Handler) error {
		f.VPC = 7
		return next.HandleFrame(f)
	})

	r := pipelinetest.Run(spy, mw, dataplane.Frame{Data: []byte{1, 2}})

	if len(spy.errors) != 0 {
		t.Fatalf("unexpected failures: %v", spy.errors)
	}
	if len(r.Passed) != 1 || !bytes.Equal(r.Passed[0].Data, []byte{1, 2}) || r.Passed[0].VPC != 7 {
		t.Errorf("Passed: got %+v, want one frame [1 2] with VPC 7", r.Passed)
	}
}

func TestRun_受信Portへの返信を記録する(t *testing.T) {
	spy := &spyT{TB: t}
	mw := middleware(func(f *dataplane.Frame, _ dataplane.Handler) error {
		return f.In.Port.WriteFrame([]byte{9})
	})

	r := pipelinetest.Run(spy, mw, dataplane.Frame{Data: []byte{1}})

	if len(spy.errors) != 0 {
		t.Fatalf("unexpected failures: %v", spy.errors)
	}
	if len(r.Written) != 1 || !bytes.Equal(r.Written[0], []byte{9}) {
		t.Errorf("Written: got %v, want [[9]]", r.Written)
	}
}

func TestRun_Dropで捨てたときは理由を取り出せる(t *testing.T) {
	spy := &spyT{TB: t}
	mw := middleware(func(*dataplane.Frame, dataplane.Handler) error {
		return dataplane.Drop("denied")
	})

	r := pipelinetest.Run(spy, mw, dataplane.Frame{Data: []byte{1}})

	if len(spy.errors) != 0 {
		t.Fatalf("unexpected failures: %v", spy.errors)
	}
	if reason, ok := r.Dropped(); !ok || reason != "denied" {
		t.Errorf("Dropped: got (%q, %v), want (\"denied\", true)", reason, ok)
	}
}

func TestRun_nextを2回呼ぶとテストを失敗させる(t *testing.T) {
	spy := &spyT{TB: t}
	mw := middleware(func(f *dataplane.Frame, next dataplane.Handler) error {
		_ = next.HandleFrame(f)
		return next.HandleFrame(f)
	})

	pipelinetest.Run(spy, mw, dataplane.Frame{Data: []byte{1}})

	if len(spy.errors) != 1 {
		t.Errorf("got failures %v, want exactly one", spy.errors)
	}
}

func TestRun_nextも返信もDropもせずにnilを返すとテストを失敗させる(t *testing.T) {
	spy := &spyT{TB: t}
	mw := middleware(func(*dataplane.Frame, dataplane.Handler) error { return nil })

	pipelinetest.Run(spy, mw, dataplane.Frame{Data: []byte{1}})

	if len(spy.errors) != 1 {
		t.Errorf("got failures %v, want exactly one", spy.errors)
	}
}

func TestRun_呼び出しから戻った後はフレームのバッファを上書きする(t *testing.T) {
	spy := &spyT{TB: t}
	var retained []byte
	mw := middleware(func(f *dataplane.Frame, next dataplane.Handler) error {
		retained = f.Data
		return next.HandleFrame(f)
	})
	input := []byte{1, 2}

	pipelinetest.Run(spy, mw, dataplane.Frame{Data: input})

	if bytes.Equal(retained, []byte{1, 2}) {
		t.Errorf("retained buffer still holds the frame: %v", retained)
	}
	if !bytes.Equal(input, []byte{1, 2}) {
		t.Errorf("caller's slice was modified: %v", input)
	}
}
