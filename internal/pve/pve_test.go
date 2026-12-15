package pve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/eve68k/vpc/internal/vpc"
)

func TestTapName_vmidとnetNの番号からtap名を導出する(t *testing.T) {
	if got, want := TapName(100, 1), "tap100i1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFake_VMIDに対応するPVEのvmidからtap名を導出する(t *testing.T) {
	f := NewFake(map[vpc.VMID]int{"vm1": 101})

	got, err := f.TapName("vm1", 0)

	if err != nil {
		t.Fatal(err)
	}
	if want := "tap101i0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFake_起動するとRunningになり停止すると戻る(t *testing.T) {
	f := NewFake(map[vpc.VMID]int{"vm1": 101})
	ctx := context.Background()

	if err := f.Start(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}
	if !f.Running("vm1") {
		t.Fatal("got not running after Start")
	}
	if err := f.Stop(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}
	if f.Running("vm1") {
		t.Fatal("got running after Stop")
	}
}

func TestFake_知らないVMの操作はErrUnknownVMになる(t *testing.T) {
	f := NewFake(map[vpc.VMID]int{"vm1": 101})
	ctx := context.Background()

	cases := map[string]error{
		"Start": f.Start(ctx, "vm9"),
		"Stop":  f.Stop(ctx, "vm9"),
	}
	_, err := f.TapName("vm9", 0)
	cases["TapName"] = err

	for op, err := range cases {
		if !errors.Is(err, ErrUnknownVM) {
			t.Errorf("%s: got %v, want ErrUnknownVM", op, err)
		}
	}
}

func TestLoadFake_JSONのVMIDとvmidの対応を読み込む(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pve.json")
	if err := os.WriteFile(path, []byte(`{"vm1": 101, "vm2": 102}`), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := LoadFake(path)
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.TapName("vm2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := "tap102i0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
