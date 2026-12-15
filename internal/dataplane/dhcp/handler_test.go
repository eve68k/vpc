package dhcp

import (
	"net"
	"testing"

	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/frame"
	"github.com/eve68k/vpc/internal/vpc"
)

var (
	testServerMAC = net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0xfe}
	testGateway   = net.IPv4(10, 10, 0, 1)
	testClientMAC = net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	testClientIP  = net.IPv4(10, 10, 0, 2)
)

type capturePort struct {
	written [][]byte
}

func (p *capturePort) ReadFrame([]byte) (int, error) { select {} }
func (p *capturePort) Close() error                  { return nil }
func (p *capturePort) WriteFrame(b []byte) error {
	p.written = append(p.written, append([]byte(nil), b...))
	return nil
}

func testVNI() vpc.VNI {
	_, subnet, _ := net.ParseCIDR("10.10.0.0/24")
	return vpc.VNI{
		MAC:    testClientMAC,
		VPC:    1,
		Subnet: vpc.Subnet{IPNet: *subnet},
		IP:     testClientIP,
	}
}

type harness struct {
	handler dataplane.Handler
	port    *capturePort
	passed  [][]byte
}

func newHarness() *harness {
	h := &harness{port: &capturePort{}}
	s := &Server{ServerMAC: testServerMAC, LeaseTime: 3600}
	h.handler = s.Middleware(dataplane.HandlerFunc(func(b []byte, _ dataplane.Attachment) error {
		h.passed = append(h.passed, b)
		return nil
	}))
	return h
}

func (h *harness) send(t *testing.T, f []byte) {
	t.Helper()
	if err := h.handler.HandleFrame(f, dataplane.Attachment{VNI: testVNI(), Port: h.port}); err != nil {
		t.Fatalf("HandleFrame: %v", err)
	}
}

func (h *harness) onlyReply(t *testing.T) (frame.Ethernet, frame.IPv4, frame.UDP, *Message) {
	t.Helper()
	if len(h.port.written) != 1 {
		t.Fatalf("got %d reply frames, want 1", len(h.port.written))
	}
	eth, ip, udp, ok := identifyReply(h.port.written[0])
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
	h := newHarness()

	h.send(t, buildClientFrame(t, &Message{Op: OpBootRequest, CHAddr: testClientMAC, Type: MessageTypeDiscover}))

	eth, ip, udp, msg := h.onlyReply(t)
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
	h := newHarness()

	h.send(t, buildClientFrame(t, &Message{
		Op:          OpBootRequest,
		CHAddr:      testClientMAC,
		Type:        MessageTypeRequest,
		RequestedIP: testClientIP,
	}))

	_, _, _, msg := h.onlyReply(t)
	if msg.Type != MessageTypeACK {
		t.Errorf("Type: got %v, want Ack", msg.Type)
	}
	if !msg.YIAddr.Equal(testClientIP) {
		t.Errorf("YIAddr: got %v, want %v", msg.YIAddr, testClientIP)
	}
}

func TestServer_応答せずに捨てるDHCPメッセージ(t *testing.T) {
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
			h := newHarness()

			h.send(t, buildClientFrame(t, &c.msg))

			if len(h.port.written) != 0 {
				t.Errorf("got %d reply frames, want none", len(h.port.written))
			}
			if len(h.passed) != 0 {
				t.Errorf("got %d frames passed to next, want none", len(h.passed))
			}
		})
	}
}

func TestServer_DHCP以外のフレームは次のハンドラーに渡す(t *testing.T) {
	h := newHarness()
	arp := make([]byte, frame.EtherHeaderLen+28)
	frame.BuildEthernet(arp, testClientMAC, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, frame.EtherTypeARP)

	h.send(t, arp)

	if len(h.passed) != 1 {
		t.Fatalf("got %d frames passed to next, want 1", len(h.passed))
	}
	if len(h.port.written) != 0 {
		t.Errorf("got %d reply frames, want none", len(h.port.written))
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
