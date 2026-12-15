package mapping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"

	"github.com/eve68k/vpc/internal/vpc"
)

var ErrUnknownMAC = errors.New("mapping: unknown mac")

type Static struct {
	vnis []vpc.VNI

	mu        sync.Mutex
	locations map[string]vpc.Location
}

func NewStatic(vnis []vpc.VNI) *Static {
	return &Static{vnis: vnis, locations: make(map[string]vpc.Location)}
}

type staticRecord struct {
	MAC       string `json:"mac"`
	VPC       uint32 `json:"vpc"`
	Subnet    string `json:"subnet"`
	IP        string `json:"ip"`
	VM        string `json:"vm"`
	NetIndex  int    `json:"netIndex"`
	Placement string `json:"placement"`
}

func LoadStatic(path string) (*Static, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var records []staticRecord
	if err := json.Unmarshal(b, &records); err != nil {
		return nil, fmt.Errorf("mapping: parse %s: %w", path, err)
	}
	vnis := make([]vpc.VNI, 0, len(records))
	for _, r := range records {
		vni, err := r.toVNI()
		if err != nil {
			return nil, fmt.Errorf("mapping: %s: %w", path, err)
		}
		vnis = append(vnis, vni)
	}
	return NewStatic(vnis), nil
}

func (r staticRecord) toVNI() (vpc.VNI, error) {
	mac, err := net.ParseMAC(r.MAC)
	if err != nil {
		return vpc.VNI{}, err
	}
	_, subnet, err := net.ParseCIDR(r.Subnet)
	if err != nil {
		return vpc.VNI{}, err
	}
	ip := net.ParseIP(r.IP)
	if ip == nil || !subnet.Contains(ip) {
		return vpc.VNI{}, fmt.Errorf("ip %q is not in subnet %s", r.IP, subnet)
	}
	return vpc.VNI{
		MAC:       mac,
		VPC:       vpc.VPCID(r.VPC),
		Subnet:    vpc.Subnet{IPNet: *subnet},
		IP:        ip.To4(),
		VM:        vpc.VMID(r.VM),
		NetIndex:  r.NetIndex,
		Placement: vpc.Host(r.Placement),
	}, nil
}

func (s *Static) VNIsOf(_ context.Context, vm vpc.VMID) ([]vpc.VNI, error) {
	var out []vpc.VNI
	for _, v := range s.vnis {
		if v.VM == vm {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b vpc.VNI) int { return a.NetIndex - b.NetIndex })
	return out, nil
}

func (s *Static) Register(_ context.Context, mac net.HardwareAddr, loc vpc.Location) error {
	if _, ok := s.vniByMAC(mac); !ok {
		return fmt.Errorf("%w: %s", ErrUnknownMAC, mac)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locations[mac.String()] = loc
	return nil
}

func (s *Static) Unregister(_ context.Context, mac net.HardwareAddr) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.locations, mac.String())
	return nil
}

func (s *Static) Lookup(_ context.Context, vpcID vpc.VPCID, ip net.IP) (vpc.VNI, vpc.Location, bool, error) {
	for _, v := range s.vnis {
		if v.VPC != vpcID || !v.IP.Equal(ip) {
			continue
		}
		s.mu.Lock()
		loc, ok := s.locations[v.MAC.String()]
		s.mu.Unlock()
		return v, loc, ok, nil
	}
	return vpc.VNI{}, vpc.Location{}, false, nil
}

func (s *Static) vniByMAC(mac net.HardwareAddr) (vpc.VNI, bool) {
	for _, v := range s.vnis {
		if v.MAC.String() == mac.String() {
			return v, true
		}
	}
	return vpc.VNI{}, false
}
