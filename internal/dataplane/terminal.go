package dataplane

import (
	"fmt"
	"log/slog"

	"github.com/eve68k/vpc/internal/frame"
)

func LogFrames(log *slog.Logger) Handler {
	return HandlerFunc(func(f *Frame) error {
		eth, ok := frame.ParseEthernet(f.Data)
		if !ok {
			return Drop("not an ethernet frame")
		}
		log.Info("frame",
			"vni", f.In.VNI.MAC.String(),
			"vpc", f.VPC,
			"len", len(f.Data),
			"dst", eth.Dst.String(),
			"src", eth.Src.String(),
			"ethertype", fmt.Sprintf("0x%04x", uint16(eth.EtherType)),
		)
		return nil
	})
}
