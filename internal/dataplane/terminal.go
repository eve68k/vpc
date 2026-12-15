package dataplane

import (
	"fmt"
	"log/slog"

	"github.com/eve68k/vpc/internal/frame"
)

func LogFrames(log *slog.Logger) Handler {
	return HandlerFunc(func(b []byte, from Attachment) error {
		eth, ok := frame.ParseEthernet(b)
		if !ok {
			return nil
		}
		log.Info("frame",
			"vni", from.VNI.MAC.String(),
			"len", len(b),
			"dst", eth.Dst.String(),
			"src", eth.Src.String(),
			"ethertype", fmt.Sprintf("0x%04x", uint16(eth.EtherType)),
		)
		return nil
	})
}
