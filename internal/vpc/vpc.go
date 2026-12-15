package vpc

import "net"

type VPCID uint32

type VMID string

type Host string

type Subnet struct {
	net.IPNet
}

func (s Subnet) Gateway() net.IP {
	gw := make(net.IP, net.IPv4len)
	copy(gw, s.IP.To4())
	gw[3]++
	return gw
}

type VNI struct {
	MAC       net.HardwareAddr
	VPC       VPCID
	Subnet    Subnet
	IP        net.IP
	VM        VMID
	NetIndex  int
	Placement Host
}

type Location struct {
	Host Host
	Tap  string
}
