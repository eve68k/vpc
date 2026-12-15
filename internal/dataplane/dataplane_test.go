package dataplane

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eve68k/vpc/internal/port"
	"github.com/eve68k/vpc/internal/vpc"
)

type received struct {
	frame []byte
	vpc   vpc.VPCID
	from  Attachment
}

func recorder() (Handler, <-chan received) {
	ch := make(chan received, 16)
	return HandlerFunc(func(f *Frame) error {
		ch <- received{frame: append([]byte(nil), f.Data...), vpc: f.VPC, from: f.In}
		return nil
	}), ch
}

func newDataplane(h Handler) *Dataplane {
	return New(h, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func testVNI(last byte) vpc.VNI {
	return vpc.VNI{MAC: net.HardwareAddr{0x02, 0, 0, 0, 0, last}, VPC: 1}
}

func waitReceived(t *testing.T, ch <-chan received) received {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(time.Second):
		t.Fatal("no frame reached the handler")
		return received{}
	}
}

func TestDataplane_AttachしたVNIのPortから読んだフレームがAttach時のVNIとVPCとともにハンドラーに届く(t *testing.T) {
	h, got := recorder()
	d := newDataplane(h)
	vm, agentSide := port.NewMemPair("vm", "tap100i0")
	vni := testVNI(1)
	vni.VPC = 42

	if err := d.Attach(vni, agentSide); err != nil {
		t.Fatal(err)
	}
	if err := vm.WriteFrame([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}

	r := waitReceived(t, got)
	if !bytes.Equal(r.frame, []byte{1, 2, 3}) {
		t.Errorf("frame: got %v, want [1 2 3]", r.frame)
	}
	if r.from.VNI.MAC.String() != vni.MAC.String() {
		t.Errorf("VNI: got %v, want %v", r.from.VNI.MAC, vni.MAC)
	}
	if r.vpc != 42 {
		t.Errorf("VPC: got %d, want 42", r.vpc)
	}
	if r.from.Port != agentSide {
		t.Errorf("Port: got %v, want the attached port", r.from.Port)
	}
}

func TestDataplane_ハンドラーはAttachmentのPortに書き込んで返信できる(t *testing.T) {
	d := newDataplane(HandlerFunc(func(f *Frame) error {
		return f.In.Port.WriteFrame(append([]byte{0xff}, f.Data...))
	}))
	vm, agentSide := port.NewMemPair("vm", "tap100i0")
	if err := d.Attach(testVNI(1), agentSide); err != nil {
		t.Fatal(err)
	}

	if err := vm.WriteFrame([]byte{1}); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 16)
	n, err := vm.ReadFrame(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf[:n], []byte{0xff, 1}) {
		t.Errorf("got %v, want [255 1]", buf[:n])
	}
}

func TestDataplane_同じMACのVNIは二重にAttachできない(t *testing.T) {
	h, _ := recorder()
	d := newDataplane(h)
	_, p1 := port.NewMemPair("vm", "tap100i0")
	_, p2 := port.NewMemPair("vm", "tap100i0")

	if err := d.Attach(testVNI(1), p1); err != nil {
		t.Fatal(err)
	}
	err := d.Attach(testVNI(1), p2)

	if !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("got %v, want ErrAlreadyAttached", err)
	}
}

func TestDataplane_DetachするとPortが閉じられ以後のフレームはハンドラーに届かない(t *testing.T) {
	h, got := recorder()
	d := newDataplane(h)
	vm, agentSide := port.NewMemPair("vm", "tap100i0")
	vni := testVNI(1)
	if err := d.Attach(vni, agentSide); err != nil {
		t.Fatal(err)
	}

	if err := d.Detach(vni.MAC); err != nil {
		t.Fatal(err)
	}

	if _, err := vm.ReadFrame(make([]byte, 8)); !errors.Is(err, port.ErrClosed) {
		t.Errorf("read on peer after detach: got %v, want ErrClosed", err)
	}
	_ = vm.WriteFrame([]byte{1})
	select {
	case r := <-got:
		t.Fatalf("handler received %v after detach", r.frame)
	default:
	}
}

func TestDataplane_AttachしていないVNIのDetachはエラーになる(t *testing.T) {
	h, _ := recorder()
	d := newDataplane(h)

	err := d.Detach(testVNI(1).MAC)

	if !errors.Is(err, ErrNotAttached) {
		t.Fatalf("got %v, want ErrNotAttached", err)
	}
}

func TestDataplane_Detach後は同じMACのVNIを再びAttachできる(t *testing.T) {
	h, got := recorder()
	d := newDataplane(h)
	_, old := port.NewMemPair("vm", "tap100i0")
	vni := testVNI(1)
	if err := d.Attach(vni, old); err != nil {
		t.Fatal(err)
	}
	if err := d.Detach(vni.MAC); err != nil {
		t.Fatal(err)
	}

	vm, renewed := port.NewMemPair("vm", "tap100i0")
	if err := d.Attach(vni, renewed); err != nil {
		t.Fatal(err)
	}
	if err := vm.WriteFrame([]byte{1}); err != nil {
		t.Fatal(err)
	}

	waitReceived(t, got)
}

func TestDataplane_CloseするとAttach中のすべてのVNIがDetachされる(t *testing.T) {
	h, _ := recorder()
	d := newDataplane(h)
	vm1, p1 := port.NewMemPair("vm1", "tap100i0")
	vm2, p2 := port.NewMemPair("vm2", "tap101i0")
	if err := d.Attach(testVNI(1), p1); err != nil {
		t.Fatal(err)
	}
	if err := d.Attach(testVNI(2), p2); err != nil {
		t.Fatal(err)
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	for _, vm := range []port.Port{vm1, vm2} {
		if _, err := vm.ReadFrame(make([]byte, 8)); !errors.Is(err, port.ErrClosed) {
			t.Errorf("%s: got %v, want ErrClosed", vm.Name(), err)
		}
	}
	if err := d.Detach(testVNI(1).MAC); !errors.Is(err, ErrNotAttached) {
		t.Errorf("detach after close: got %v, want ErrNotAttached", err)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestDataplane_ハンドラーの結果はDropならDEBUGでそれ以外のエラーはWARNで記録される(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "Drop", err: Drop("acl deny"), want: "level=DEBUG msg=\"drop frame\" mac=02:00:00:00:00:01 reason=\"acl deny\""},
		{name: "その他のエラー", err: errors.New("boom"), want: "level=WARN msg=\"handle frame\" mac=02:00:00:00:00:01 err=boom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs syncBuffer
			handled := make(chan struct{})
			log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{
				Level: slog.LevelDebug,
				ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
					if a.Key == slog.TimeKey {
						return slog.Attr{}
					}
					return a
				},
			}))
			d := New(HandlerFunc(func(*Frame) error {
				defer close(handled)
				return c.err
			}), log)
			vm, agentSide := port.NewMemPair("vm", "tap100i0")
			if err := d.Attach(testVNI(1), agentSide); err != nil {
				t.Fatal(err)
			}
			if err := vm.WriteFrame([]byte{1}); err != nil {
				t.Fatal(err)
			}
			<-handled
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(logs.String(), c.want) {
				t.Errorf("logs: got %q, want to contain %q", logs.String(), c.want)
			}
		})
	}
}
