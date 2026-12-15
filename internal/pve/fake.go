package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/eve68k/vpc/internal/vpc"
)

var ErrUnknownVM = errors.New("pve: unknown vm")

type Fake struct {
	vmids map[vpc.VMID]int

	mu      sync.Mutex
	running map[vpc.VMID]bool
}

func NewFake(vmids map[vpc.VMID]int) *Fake {
	return &Fake{vmids: vmids, running: make(map[vpc.VMID]bool)}
}

func LoadFake(path string) (*Fake, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var vmids map[vpc.VMID]int
	if err := json.Unmarshal(b, &vmids); err != nil {
		return nil, fmt.Errorf("pve: parse %s: %w", path, err)
	}
	return NewFake(vmids), nil
}

func (f *Fake) Start(_ context.Context, vm vpc.VMID) error {
	return f.setRunning(vm, true)
}

func (f *Fake) Stop(_ context.Context, vm vpc.VMID) error {
	return f.setRunning(vm, false)
}

func (f *Fake) Running(vm vpc.VMID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[vm]
}

func (f *Fake) TapName(vm vpc.VMID, netIndex int) (string, error) {
	vmid, ok := f.vmids[vm]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownVM, vm)
	}
	return TapName(vmid, netIndex), nil
}

func (f *Fake) setRunning(vm vpc.VMID, running bool) error {
	if _, ok := f.vmids[vm]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownVM, vm)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[vm] = running
	return nil
}
