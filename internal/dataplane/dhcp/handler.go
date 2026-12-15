package dhcp

import (
	"bytes"
	"fmt"
	"net"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/frame"
	"github.com/eve68k/vpc/internal/vpc"
)

const (
	ClientPort = 68
	ServerPort = 67
)

type Server struct {
	ServerMAC net.HardwareAddr
	LeaseTime uint32
}

func (s *Server) Middleware(next dataplane.Handler) dataplane.Handler {
	return dataplane.HandlerFunc(func(f *dataplane.Frame) error {
		eth, _, udp, ok := identifyRequest(f.Data)
		if !ok {
			return next.HandleFrame(f)
		}

		msg, err := Parse(udp.Payload)
		if err != nil {
			return dataplane.Drop("dhcp: malformed message: " + err.Error())
		}
		reply, err := s.reply(msg, f.In.VNI)
		if err != nil {
			return err
		}
		return f.In.Port.WriteFrame(s.buildReplyFrame(eth.Src, f.In.VNI.Subnet.Gateway(), reply))
	})
}

func (s *Server) reply(req *Message, vni vpc.VNI) (*Message, error) {
	if !bytes.Equal(req.CHAddr, vni.MAC) {
		return nil, dataplane.Drop("dhcp: chaddr does not match the vni")
	}
	switch req.Type {
	case MessageTypeDiscover:
		return s.replyWith(req, MessageTypeOffer, vni), nil
	case MessageTypeRequest:
		if req.RequestedIP == nil || !vni.IP.Equal(req.RequestedIP) {
			return nil, dataplane.Drop("dhcp: requested ip does not match the vni")
		}
		return s.replyWith(req, MessageTypeACK, vni), nil
	default:
		return nil, dataplane.Drop(fmt.Sprintf("dhcp: unsupported message type %d", req.Type))
	}
}

func (s *Server) replyWith(req *Message, t MessageType, vni vpc.VNI) *Message {
	gateway := vni.Subnet.Gateway()
	return &Message{
		Op:         OpBootReply,
		Xid:        req.Xid,
		YIAddr:     vni.IP,
		CHAddr:     req.CHAddr,
		Type:       t,
		ServerID:   gateway,
		LeaseTime:  s.LeaseTime,
		SubnetMask: net.IP(vni.Subnet.Mask),
		Router:     gateway,
	}
}

func identifyRequest(b []byte) (eth frame.Ethernet, ip frame.IPv4, udp frame.UDP, ok bool) {
	eth, ok = frame.ParseEthernet(b)
	if !ok || eth.EtherType != frame.EtherTypeIPv4 {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}

	ip, ok = frame.ParseIPv4(eth.Payload)
	if !ok || ip.Protocol != frame.IPProtocolUDP {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}

	udp, ok = frame.ParseUDP(ip.Payload)
	if !ok || udp.SrcPort != ClientPort || udp.DstPort != ServerPort {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}

	return eth, ip, udp, true
}

func (s *Server) buildReplyFrame(clientMAC net.HardwareAddr, serverIP net.IP, reply *Message) []byte {
	payload := reply.Build()
	udpLen := frame.UDPHeaderLen + len(payload)
	out := make([]byte, frame.EtherHeaderLen+frame.IPv4HeaderLen+udpLen)

	dstIP := net.IPv4bcast
	ipPayload := frame.BuildEthernet(out, s.ServerMAC, clientMAC, frame.EtherTypeIPv4)
	udpSegment := frame.BuildIPv4(ipPayload, frame.IPProtocolUDP, serverIP, dstIP, udpLen)
	dhcpPayload := frame.BuildUDP(udpSegment, ServerPort, ClientPort, len(payload))
	copy(dhcpPayload, payload)
	frame.SetUDPChecksum(udpSegment, serverIP, dstIP)

	return out
}
