package vpc

import (
	"net"
	"testing"
)

func TestSubnet_ゲートウェイはネットワークアドレスの次のIPになる(t *testing.T) {
	_, n, _ := net.ParseCIDR("192.168.5.0/24")

	got := Subnet{*n}.Gateway()

	if want := net.IPv4(192, 168, 5, 1); !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
