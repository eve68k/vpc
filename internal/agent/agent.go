package agent

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/vpc"
)

var ErrNotPlaced = errors.New("agent: vm is not placed on this host")

type VMController interface {
	Start(ctx context.Context, vm vpc.VMID) error
	Stop(ctx context.Context, vm vpc.VMID) error
	TapName(vm vpc.VMID, netIndex int) (string, error)
}

type Mapping interface {
	VNIsOf(ctx context.Context, vm vpc.VMID) ([]vpc.VNI, error)
	Register(ctx context.Context, mac net.HardwareAddr, loc vpc.Location) error
	Unregister(ctx context.Context, mac net.HardwareAddr) error
}

type Dataplane interface {
	Attach(vni vpc.VNI, p dataplane.Port) error
	Detach(mac net.HardwareAddr) error
}

type PortOpener func(ifname string) (dataplane.Port, error)

type Agent struct {
	Host      vpc.Host
	VMs       VMController
	Mapping   Mapping
	Dataplane Dataplane
	OpenPort  PortOpener
}

func (a *Agent) Start(ctx context.Context, vm vpc.VMID) error {
	vnis, err := a.Mapping.VNIsOf(ctx, vm)
	if err != nil {
		return err
	}
	for _, v := range vnis {
		if v.Placement != a.Host {
			return fmt.Errorf("%w: %s (%s) is placed on %q", ErrNotPlaced, vm, v.MAC, v.Placement)
		}
	}

	if err := a.VMs.Start(ctx, vm); err != nil {
		return err
	}
	for i, v := range vnis {
		if err := a.attach(ctx, v); err != nil {
			return errors.Join(err, a.detachAll(ctx, vnis[:i]), a.VMs.Stop(ctx, vm))
		}
	}
	return nil
}

func (a *Agent) Stop(ctx context.Context, vm vpc.VMID) error {
	vnis, err := a.Mapping.VNIsOf(ctx, vm)
	if err != nil {
		return err
	}
	if err := a.VMs.Stop(ctx, vm); err != nil {
		return err
	}
	return a.detachAll(ctx, vnis)
}

func (a *Agent) attach(ctx context.Context, v vpc.VNI) error {
	tap, err := a.VMs.TapName(v.VM, v.NetIndex)
	if err != nil {
		return err
	}
	p, err := a.OpenPort(tap)
	if err != nil {
		return fmt.Errorf("open %s: %w", tap, err)
	}
	if err := a.Mapping.Register(ctx, v.MAC, vpc.Location{Host: a.Host, Tap: tap}); err != nil {
		return errors.Join(err, p.Close())
	}
	if err := a.Dataplane.Attach(v, p); err != nil {
		return errors.Join(err, p.Close(), a.Mapping.Unregister(ctx, v.MAC))
	}
	return nil
}

func (a *Agent) detachAll(ctx context.Context, vnis []vpc.VNI) error {
	var errs []error
	for _, v := range vnis {
		if err := a.Dataplane.Detach(v.MAC); err != nil && !errors.Is(err, dataplane.ErrNotAttached) {
			errs = append(errs, err)
		}
		errs = append(errs, a.Mapping.Unregister(ctx, v.MAC))
	}
	return errors.Join(errs...)
}
