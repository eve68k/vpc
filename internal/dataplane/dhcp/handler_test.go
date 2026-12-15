package dhcp

import (
	"net"
	"testing"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/dataplane/pipelinetest"
	"github.com/eve68k/vpc/internal/frame"
	"github.com/eve68k/vpc/internal/vpc"
)

var (
	testServerMAC = net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0xfe}
	testGateway   = net.IPv4(10, 10, 0, 1)
	testClientMAC = net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	testClientIP  = net.IPv4(10, 10, 0, 2)
)

func testVNI() vpc.VNI {
	_, subnet, _ := net.ParseCIDR("10.10.0.0/24")
	return vpc.VNI{
		MAC:    testClientMAC,
		VPC:    1,
		Subnet: vpc.Subnet{IPNet: *subnet},
		IP:     testClientIP,
	}
}

func run(t *testing.T, f []byte) pipelinetest.Result {
	t.Helper()
	s := &Server{ServerMAC: testServerMAC, LeaseTime: 3600}
	return pipelinetest.Run(t, s.Middleware, dataplane.Frame{Data: f, VPC: 1, In: dataplane.Attachment{VNI: testVNI()}})
}

func onlyReply(t *testing.T, r pipelinetest.Result) (frame.Ethernet, frame.IPv4, frame.UDP, *Message) {
	t.Helper()
	if r.Err != nil {
		t.Fatalf("HandleFrame: %v", r.Err)
	}
	if len(r.Written) != 1 {
		t.Fatalf("got %d reply frames, want 1", len(r.Written))
	}
	eth, ip, udp, ok := identifyReply(r.Written[0])
	if !ok {
		t.Fatalf("reply frame did not parse as Ethernet/IPv4/UDP")
	}
	msg, err := Parse(udp.Payload)
	if err != nil {
		t.Fatalf("Parse reply: %v", err)
	}
	return eth, ip, udp, msg
}

func buildClientFrame(t *testing.T, msg *Message) []byte {
	t.Helper()
	payload := msg.Build()
	udpLen := frame.UDPHeaderLen + len(payload)
	out := make([]byte, frame.EtherHeaderLen+frame.IPv4HeaderLen+udpLen)

	srcIP, dstIP := net.IPv4zero, net.IPv4bcast
	ipPayload := frame.BuildEthernet(out, testClientMAC, testServerMAC, frame.EtherTypeIPv4)
	udpSegment := frame.BuildIPv4(ipPayload, frame.IPProtocolUDP, srcIP, dstIP, udpLen)
	dhcpPayload := frame.BuildUDP(udpSegment, ClientPort, ServerPort, len(payload))
	copy(dhcpPayload, payload)
	frame.SetUDPChecksum(udpSegment, srcIP, dstIP)

	return out
}

func TestIdentifyRequest_DHCPではないフレームは判定されない(t *testing.T) {
	discover := buildClientFrame(t, &Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeDiscover})

	cases := []struct {
		name  string
		frame []byte
	}{
		{
			name: "EtherTypeがIPv4以外",
			frame: func() []byte {
				f := append([]byte{}, discover...)
				f[12], f[13] = 0x08, 0x06
				return f
			}(),
		},
		{
			name: "IPのProtocolがUDP以外",
			frame: func() []byte {
				f := append([]byte{}, discover...)
				f[14+9] = 6
				return f
			}(),
		},
		{
			name: "UDPの送信元ポートが68以外",
			frame: func() []byte {
				f := append([]byte{}, discover...)
				udpStart := 14 + 20
				f[udpStart], f[udpStart+1] = 0x00, 0x35
				return f
			}(),
		},
		{
			name:  "短すぎるフレーム",
			frame: discover[:10],
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, _, _, ok := identifyRequest(c.frame); ok {
				t.Fatalf("got ok=true, want false")
			}
		})
	}
}

func TestIdentifyRequest_正しいDHCPフレームは判定される(t *testing.T) {
	discover := buildClientFrame(t, &Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeDiscover})

	if _, _, _, ok := identifyRequest(discover); !ok {
		t.Fatalf("got ok=false, want true")
	}
}

func TestServer_DiscoverにはVNIレコードのIPとサブネットでOfferを返す(t *testing.T) {
	r := run(t, buildClientFrame(t, &Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeDiscover}))

	eth, ip, udp, msg := onlyReply(t, r)
	if eth.Src.String() != testServerMAC.String() || eth.Dst.String() != testClientMAC.String() {
		t.Errorf("MAC: got %v->%v, want %v->%v", eth.Src, eth.Dst, testServerMAC, testClientMAC)
	}
	if udp.SrcPort != ServerPort || udp.DstPort != ClientPort {
		t.Errorf("ports: got %d->%d, want %d->%d", udp.SrcPort, udp.DstPort, ServerPort, ClientPort)
	}
	if !ip.Src.Equal(testGateway) {
		t.Errorf("src IP: got %v, want %v", ip.Src, testGateway)
	}
	if msg.Type != MessageTypeOffer {
		t.Errorf("Type: got %v, want Offer", msg.Type)
	}
	if !msg.YIAddr.Equal(testClientIP) {
		t.Errorf("YIAddr: got %v, want %v", msg.YIAddr, testClientIP)
	}
	if !msg.ServerID.Equal(testGateway) {
		t.Errorf("ServerID: got %v, want %v", msg.ServerID, testGateway)
	}
	if want := net.IPv4(255, 255, 255, 0); !msg.SubnetMask.Equal(want) {
		t.Errorf("SubnetMask: got %v, want %v", msg.SubnetMask, want)
	}
	if !msg.Router.Equal(testGateway) {
		t.Errorf("Router: got %v, want %v", msg.Router, testGateway)
	}
	if msg.LeaseTime != 3600 {
		t.Errorf("LeaseTime: got %d, want 3600", msg.LeaseTime)
	}
}

func TestServer_RequestしたIPがVNIレコードと一致すればAckを返す(t *testing.T) {
	r := run(t, buildClientFrame(t, &Message{
		Op:          OpBootRequest,
		CHAddr:      testClientMAC,
		Type:        MessageTypeRequest,
		RequestedIP: testClientIP,
	}))

	_, _, _, msg := onlyReply(t, r)
	if msg.Type != MessageTypeACK {
		t.Errorf("Type: got %v, want Ack", msg.Type)
	}
	if !msg.YIAddr.Equal(testClientIP) {
		t.Errorf("YIAddr: got %v, want %v", msg.YIAddr, testClientIP)
	}
}

func TestServer_応答せずにDropするDHCPメッセージ(t *testing.T) {
	cases := []struct {
		name string
		msg  Message
	}{
		{
			name: "VNIレコードと異なるRequestedIP",
			msg:  Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeRequest, RequestedIP: net.IPv4(192, 168, 0, 1)},
		},
		{
			name: "RequestedIPのないRequest",
			msg:  Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeRequest},
		},
		{
			name: "CHAddrがVNIのMACと異なる",
			msg:  Message{Op: OpBootRequest, CHAddr: net.HardwareAddr{0x02, 0, 0, 0, 0, 0x99}, Type: MessageTypeDiscover},
		},
		{
			name: "未対応のメッセージ種別",
			msg:  Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageType(7)},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := run(t, buildClientFrame(t, &c.msg))

			if _, ok := r.Dropped(); !ok {
				t.Errorf("got err %v, want a drop", r.Err)
			}
			if len(r.Written) != 0 {
				t.Errorf("got %d reply frames, want none", len(r.Written))
			}
			if len(r.Passed) != 0 {
				t.Errorf("got %d frames passed to next, want none", len(r.Passed))
			}
		})
	}
}

func TestServer_DHCP以外のフレームは次のハンドラーに渡す(t *testing.T) {
	arp := make([]byte, frame.EtherHeaderLen+28)
	frame.BuildEthernet(arp, testClientMAC, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, frame.EtherTypeARP)

	r := run(t, arp)

	if len(r.Passed) != 1 {
		t.Fatalf("got %d frames passed to next, want 1", len(r.Passed))
	}
	if len(r.Written) != 0 {
		t.Errorf("got %d reply frames, want none", len(r.Written))
	}
}

func identifyReply(b []byte) (eth frame.Ethernet, ip frame.IPv4, udp frame.UDP, ok bool) {
	eth, ok = frame.ParseEthernet(b)
	if !ok || eth.EtherType != frame.EtherTypeIPv4 {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}
	ip, ok = frame.ParseIPv4(eth.Payload)
	if !ok || ip.Protocol != frame.IPProtocolUDP {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}
	udp, ok = frame.ParseUDP(ip.Payload)
	if !ok {
		return frame.Ethernet{}, frame.IPv4{}, frame.UDP{}, false
	}
	return eth, ip, udp, true
}
