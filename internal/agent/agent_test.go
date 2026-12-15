package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/mapping"
	"github.com/eve68k/vpc/internal/port"
	"github.com/eve68k/vpc/internal/pve"
	"github.com/eve68k/vpc/internal/vpc"
)

var (
	nic0 = vpc.VNI{MAC: net.HardwareAddr{0x02, 0, 0, 0, 0, 0x01}, VPC: 1, IP: net.IPv4(10, 10, 0, 2), VM: "vm1", NetIndex: 0, Placement: "pve1"}
	nic1 = vpc.VNI{MAC: net.HardwareAddr{0x02, 0, 0, 0, 0, 0x02}, VPC: 1, IP: net.IPv4(10, 10, 0, 3), VM: "vm1", NetIndex: 1, Placement: "pve1"}
	away = vpc.VNI{MAC: net.HardwareAddr{0x02, 0, 0, 0, 0, 0x03}, VPC: 1, IP: net.IPv4(10, 10, 0, 4), VM: "vm2", NetIndex: 0, Placement: "pve2"}
)

type fixture struct {
	agent    *Agent
	vms      *pve.Fake
	mapping  *mapping.Static
	vmSide   map[string]port.Port
	received chan vpc.VNI
	failOpen map[string]bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		vms:      pve.NewFake(map[vpc.VMID]int{"vm1": 101, "vm2": 102}),
		mapping:  mapping.NewStatic([]vpc.VNI{nic0, nic1, away}),
		vmSide:   make(map[string]port.Port),
		received: make(chan vpc.VNI, 16),
		failOpen: make(map[string]bool),
	}
	dp := dataplane.New(
		dataplane.HandlerFunc(func(_ []byte, from dataplane.Attachment) error {
			f.received <- from.VNI
			return nil
		}),
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	t.Cleanup(func() { dp.Close() })

	f.agent = &Agent{
		Host:      "pve1",
		VMs:       f.vms,
		Mapping:   f.mapping,
		Dataplane: dp,
		OpenPort: func(ifname string) (dataplane.Port, error) {
			if f.failOpen[ifname] {
				return nil, errors.New("no such interface")
			}
			vm, agentSide := port.NewMemPair("vm", ifname)
			f.vmSide[ifname] = vm
			return agentSide, nil
		},
	}
	return f
}

func (f *fixture) location(t *testing.T, v vpc.VNI) (vpc.Location, bool) {
	t.Helper()
	_, loc, ok, err := f.mapping.Lookup(context.Background(), v.VPC, v.IP)
	if err != nil {
		t.Fatal(err)
	}
	return loc, ok
}

func TestAgent_Startすると全VNIのtapが位置として登録されデータプレーンにAttachされる(t *testing.T) {
	f := newFixture(t)

	if err := f.agent.Start(context.Background(), "vm1"); err != nil {
		t.Fatal(err)
	}

	if !f.vms.Running("vm1") {
		t.Error("vm1 is not running")
	}
	for _, c := range []struct {
		vni vpc.VNI
		tap string
	}{{nic0, "tap101i0"}, {nic1, "tap101i1"}} {
		loc, ok := f.location(t, c.vni)
		if want := (vpc.Location{Host: "pve1", Tap: c.tap}); !ok || loc != want {
			t.Errorf("%s location: got %v (ok=%v), want %v", c.vni.MAC, loc, ok, want)
		}

		if err := f.vmSide[c.tap].WriteFrame([]byte{1}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-f.received:
			if got.MAC.String() != c.vni.MAC.String() {
				t.Errorf("%s: handler got VNI %s", c.tap, got.MAC)
			}
		case <-time.After(time.Second):
			t.Errorf("%s: frame did not reach the dataplane", c.tap)
		}
	}
}

func TestAgent_placementが自ホストでないVMは起動せずErrNotPlacedになる(t *testing.T) {
	f := newFixture(t)

	err := f.agent.Start(context.Background(), "vm2")

	if !errors.Is(err, ErrNotPlaced) {
		t.Fatalf("got %v, want ErrNotPlaced", err)
	}
	if f.vms.Running("vm2") {
		t.Error("vm2 was started")
	}
	if _, ok := f.location(t, away); ok {
		t.Error("location was registered")
	}
}

func TestAgent_Stopすると位置が解除されPortが閉じられる(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.agent.Start(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}

	if err := f.agent.Stop(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}

	if f.vms.Running("vm1") {
		t.Error("vm1 is still running")
	}
	for _, v := range []vpc.VNI{nic0, nic1} {
		if _, ok := f.location(t, v); ok {
			t.Errorf("%s: location is still registered", v.MAC)
		}
	}
	for tap, vm := range f.vmSide {
		if _, err := vm.ReadFrame(make([]byte, 8)); !errors.Is(err, port.ErrClosed) {
			t.Errorf("%s: got %v, want ErrClosed", tap, err)
		}
	}
}

func TestAgent_途中のVNIでAttachに失敗するとAttach済みのVNIを戻してVMを停止する(t *testing.T) {
	f := newFixture(t)
	f.failOpen["tap101i1"] = true

	err := f.agent.Start(context.Background(), "vm1")

	if err == nil {
		t.Fatal("got nil error, want error")
	}
	if f.vms.Running("vm1") {
		t.Error("vm1 is still running")
	}
	if _, ok := f.location(t, nic0); ok {
		t.Error("location of the attached VNI is still registered")
	}
	if _, err := f.vmSide["tap101i0"].ReadFrame(make([]byte, 8)); !errors.Is(err, port.ErrClosed) {
		t.Errorf("port of the attached VNI: got %v, want ErrClosed", err)
	}
}

func TestAgent_AttachしていないVMもStopできる(t *testing.T) {
	f := newFixture(t)

	if err := f.agent.Stop(context.Background(), "vm1"); err != nil {
		t.Fatalf("got %v, want nil", err)
	}
}
