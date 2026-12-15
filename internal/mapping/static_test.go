package mapping

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/eve68k/vpc/internal/vpc"
)

var (
	macA = net.HardwareAddr{0x02, 0, 0, 0, 0, 0x01}
	macB = net.HardwareAddr{0x02, 0, 0, 0, 0, 0x02}
	macC = net.HardwareAddr{0x02, 0, 0, 0, 0, 0x03}
)

func newTestStatic() *Static {
	return NewStatic([]vpc.VNI{
		{MAC: macB, VPC: 1, IP: net.IPv4(10, 10, 0, 3), VM: "vm1", NetIndex: 1, Placement: "pve1"},
		{MAC: macA, VPC: 1, IP: net.IPv4(10, 10, 0, 2), VM: "vm1", NetIndex: 0, Placement: "pve1"},
		{MAC: macC, VPC: 2, IP: net.IPv4(10, 10, 0, 2), VM: "vm2", NetIndex: 0, Placement: "pve2"},
	})
}

func TestStatic_VMのVNIをnetNの番号順に返す(t *testing.T) {
	s := newTestStatic()

	got, err := s.VNIsOf(context.Background(), "vm1")

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].MAC.String() != macA.String() || got[1].MAC.String() != macB.String() {
		t.Fatalf("got %v, want [%v %v]", got, macA, macB)
	}
}

func TestStatic_登録した位置をVPCとIPで引ける(t *testing.T) {
	s := newTestStatic()
	ctx := context.Background()
	loc := vpc.Location{Host: "pve2", Tap: "tap102i0"}
	if err := s.Register(ctx, macC, loc); err != nil {
		t.Fatal(err)
	}

	vni, got, ok, err := s.Lookup(ctx, 2, net.IPv4(10, 10, 0, 2))

	if err != nil || !ok {
		t.Fatalf("got ok=%v err=%v, want found", ok, err)
	}
	if vni.MAC.String() != macC.String() {
		t.Errorf("MAC: got %v, want %v", vni.MAC, macC)
	}
	if got != loc {
		t.Errorf("location: got %v, want %v", got, loc)
	}
}

func TestStatic_解除した位置は引けなくなる(t *testing.T) {
	s := newTestStatic()
	ctx := context.Background()
	if err := s.Register(ctx, macA, vpc.Location{Host: "pve1", Tap: "tap101i0"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Unregister(ctx, macA); err != nil {
		t.Fatal(err)
	}

	if _, _, ok, _ := s.Lookup(ctx, 1, net.IPv4(10, 10, 0, 2)); ok {
		t.Fatal("got found after Unregister")
	}
}

func TestStatic_新しいホストでの登録は古い位置を上書きする(t *testing.T) {
	s := newTestStatic()
	ctx := context.Background()
	if err := s.Register(ctx, macA, vpc.Location{Host: "pve1", Tap: "tap101i0"}); err != nil {
		t.Fatal(err)
	}

	moved := vpc.Location{Host: "pve2", Tap: "tap101i0"}
	if err := s.Register(ctx, macA, moved); err != nil {
		t.Fatal(err)
	}

	if _, got, _, _ := s.Lookup(ctx, 1, net.IPv4(10, 10, 0, 2)); got != moved {
		t.Errorf("got %v, want %v", got, moved)
	}
}

func TestStatic_レコードのないMACは登録できない(t *testing.T) {
	s := newTestStatic()

	err := s.Register(context.Background(), net.HardwareAddr{0x02, 0, 0, 0, 0, 0x99}, vpc.Location{Host: "pve1"})

	if !errors.Is(err, ErrUnknownMAC) {
		t.Fatalf("got %v, want ErrUnknownMAC", err)
	}
}

func TestLoadStatic_JSONのVNIレコードを読み込む(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mapping.json")
	body := `[{"mac":"02:00:00:00:00:01","vpc":1,"subnet":"10.10.0.0/24","ip":"10.10.0.2","vm":"vm1","netIndex":0,"placement":"pve1"}]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := LoadStatic(path)
	if err != nil {
		t.Fatal(err)
	}

	got, _ := s.VNIsOf(context.Background(), "vm1")
	if len(got) != 1 {
		t.Fatalf("got %d VNIs, want 1", len(got))
	}
	v := got[0]
	if v.MAC.String() != "02:00:00:00:00:01" || v.VPC != 1 || !v.IP.Equal(net.IPv4(10, 10, 0, 2)) ||
		v.Subnet.String() != "10.10.0.0/24" || v.Placement != "pve1" {
		t.Errorf("got %+v", v)
	}
}

func TestLoadStatic_サブネット外のIPを持つレコードはエラーになる(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mapping.json")
	body := `[{"mac":"02:00:00:00:00:01","vpc":1,"subnet":"10.10.0.0/24","ip":"10.20.0.2","vm":"vm1","netIndex":0,"placement":"pve1"}]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadStatic(path); err == nil {
		t.Fatal("got nil error, want error")
	}
}
