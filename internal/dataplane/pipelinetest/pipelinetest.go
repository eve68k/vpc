package pipelinetest

import (
	"errors"
	"testing"

	"github.com/eve68k/vpc/internal/dataplane"
)

const poison = 0xa5

type Port struct {
	Written [][]byte
}

func (p *Port) ReadFrame([]byte) (int, error) { select {} }
func (p *Port) Close() error                  { return nil }

func (p *Port) WriteFrame(b []byte) error {
	p.Written = append(p.Written, clone(b))
	return nil
}

type Result struct {
	Err     error
	Passed  []dataplane.Frame
	Written [][]byte
}

func (r Result) Dropped() (reason string, ok bool) {
	var drop *dataplane.DropError
	if !errors.As(r.Err, &drop) {
		return "", false
	}
	return drop.Reason, true
}

func Run(t testing.TB, mw dataplane.Middleware, f dataplane.Frame) Result {
	t.Helper()

	var r Result
	port := &Port{}
	next := dataplane.HandlerFunc(func(passed *dataplane.Frame) error {
		cp := *passed
		cp.Data = clone(passed.Data)
		r.Passed = append(r.Passed, cp)
		return nil
	})

	buf := clone(f.Data)
	f.Data = buf
	f.In.Port = port
	r.Err = mw(next).HandleFrame(&f)
	for i := range buf {
		buf[i] = poison
	}
	r.Written = port.Written

	if len(r.Passed) > 1 {
		t.Errorf("pipelinetest: next was called %d times, want at most once", len(r.Passed))
	}
	if r.Err == nil && len(r.Passed) == 0 && len(r.Written) == 0 {
		t.Errorf("pipelinetest: returned nil without calling next or replying; return dataplane.Drop to discard a frame")
	}
	return r
}

func clone(b []byte) []byte {
	return append([]byte(nil), b...)
}
