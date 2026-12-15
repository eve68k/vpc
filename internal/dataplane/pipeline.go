package dataplane

import (
	"github.com/eve68k/vpc/internal/vpc"
)

type Frame struct {
	Data []byte
	VPC  vpc.VPCID
	In   Attachment
}

type Handler interface {
	HandleFrame(f *Frame) error
}

type HandlerFunc func(f *Frame) error

func (h HandlerFunc) HandleFrame(f *Frame) error {
	return h(f)
}

type Middleware func(next Handler) Handler

func Chain(terminal Handler, outermostFirst ...Middleware) Handler {
	h := terminal
	for i := len(outermostFirst) - 1; i >= 0; i-- {
		h = outermostFirst[i](h)
	}
	return h
}

type DropError struct {
	Reason string
}

func (e *DropError) Error() string {
	return "dropped: " + e.Reason
}

func Drop(reason string) error {
	return &DropError{Reason: reason}
}
