package dataplane

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"

	"github.com/eve68k/vpc/internal/vpc"
)

const maxFrameLen = 65536

var (
	ErrAlreadyAttached = errors.New("dataplane: vni already attached")
	ErrNotAttached     = errors.New("dataplane: vni not attached")
)

type Port interface {
	ReadFrame(buf []byte) (int, error)
	WriteFrame(frame []byte) error
	Close() error
}

type Attachment struct {
	VNI  vpc.VNI
	Port Port
}

type Handler interface {
	HandleFrame(frame []byte, from Attachment) error
}

type HandlerFunc func(frame []byte, from Attachment) error

func (f HandlerFunc) HandleFrame(frame []byte, from Attachment) error {
	return f(frame, from)
}

type Middleware func(next Handler) Handler

type Dataplane struct {
	handler Handler
	log     *slog.Logger

	mu   sync.Mutex
	vnis map[string]*attached
}

type attached struct {
	Attachment
	detached atomic.Bool
	done     chan struct{}
}

func New(h Handler, log *slog.Logger) *Dataplane {
	return &Dataplane{handler: h, log: log, vnis: make(map[string]*attached)}
}

func (d *Dataplane) Attach(vni vpc.VNI, p Port) error {
	key := vni.MAC.String()

	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.vnis[key]; ok {
		return fmt.Errorf("%w: %s", ErrAlreadyAttached, key)
	}
	a := &attached{Attachment: Attachment{VNI: vni, Port: p}, done: make(chan struct{})}
	d.vnis[key] = a
	go d.serve(a)
	return nil
}

func (d *Dataplane) Detach(mac net.HardwareAddr) error {
	key := mac.String()

	d.mu.Lock()
	a, ok := d.vnis[key]
	delete(d.vnis, key)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotAttached, key)
	}

	a.detached.Store(true)
	err := a.Port.Close()
	<-a.done
	return err
}

func (d *Dataplane) Close() error {
	d.mu.Lock()
	macs := make([]net.HardwareAddr, 0, len(d.vnis))
	for _, a := range d.vnis {
		macs = append(macs, a.VNI.MAC)
	}
	d.mu.Unlock()

	var errs []error
	for _, mac := range macs {
		errs = append(errs, d.Detach(mac))
	}
	return errors.Join(errs...)
}

func (d *Dataplane) serve(a *attached) {
	defer close(a.done)
	buf := make([]byte, maxFrameLen)
	for {
		n, err := a.Port.ReadFrame(buf)
		if err != nil {
			if !a.detached.Load() {
				d.log.Error("read frame", "mac", a.VNI.MAC.String(), "err", err)
			}
			return
		}
		if err := d.handler.HandleFrame(buf[:n], a.Attachment); err != nil {
			d.log.Warn("handle frame", "mac", a.VNI.MAC.String(), "err", err)
		}
	}
}
