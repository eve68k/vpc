package dataplane

import (
	"errors"
	"slices"
	"testing"
)

func tracing(name string, trace *[]string) Middleware {
	return func(next Handler) Handler {
		return HandlerFunc(func(f *Frame) error {
			*trace = append(*trace, name)
			return next.HandleFrame(f)
		})
	}
}

func TestChain_先に渡したミドルウェアほど外側で呼ばれ最後に終端に届く(t *testing.T) {
	var trace []string
	terminal := HandlerFunc(func(*Frame) error {
		trace = append(trace, "terminal")
		return nil
	})

	h := Chain(terminal, tracing("first", &trace), tracing("second", &trace))
	if err := h.HandleFrame(&Frame{}); err != nil {
		t.Fatal(err)
	}

	if want := []string{"first", "second", "terminal"}; !slices.Equal(trace, want) {
		t.Errorf("got %v, want %v", trace, want)
	}
}

func TestChain_ミドルウェアがなければ終端そのものになる(t *testing.T) {
	called := false
	h := Chain(HandlerFunc(func(*Frame) error { called = true; return nil }))

	if err := h.HandleFrame(&Frame{}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("terminal was not called")
	}
}

func TestDrop_理由を持つDropErrorとして判別できる(t *testing.T) {
	err := Drop("acl deny")

	var drop *DropError
	if !errors.As(err, &drop) || drop.Reason != "acl deny" {
		t.Errorf("got %v, want DropError with reason %q", err, "acl deny")
	}
}
