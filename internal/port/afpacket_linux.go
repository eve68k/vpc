//go:build linux

package port

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

type AFPacket struct {
	file *os.File
	conn syscall.RawConn
	name string
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }

func openAFPacket(ifname string) (Port, error) {
	ifi, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	proto := htons(syscall.ETH_P_ALL)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, int(proto))
	if err != nil {
		return nil, fmt.Errorf("socket: %w", err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: proto, Ifindex: ifi.Index}); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("bind %s: %w", ifname, err)
	}
	file := os.NewFile(uintptr(fd), ifname)
	conn, err := file.SyscallConn()
	if err != nil {
		file.Close()
		return nil, err
	}
	return &AFPacket{file: file, conn: conn, name: ifname}, nil
}

func (p *AFPacket) Name() string { return p.name }

func (p *AFPacket) ReadFrame(buf []byte) (int, error) {
	for {
		var (
			n    int
			from syscall.Sockaddr
			rerr error
		)
		err := p.conn.Read(func(fd uintptr) bool {
			n, from, rerr = syscall.Recvfrom(int(fd), buf, 0)
			return rerr != syscall.EAGAIN
		})
		if err != nil {
			return 0, closedOr(err)
		}
		if rerr == syscall.EINTR {
			continue
		}
		if rerr != nil {
			return 0, rerr
		}
		if ll, ok := from.(*syscall.SockaddrLinklayer); ok && ll.Pkttype == syscall.PACKET_OUTGOING {
			continue
		}
		return n, nil
	}
}

func (p *AFPacket) WriteFrame(frame []byte) error {
	var werr error
	err := p.conn.Write(func(fd uintptr) bool {
		_, werr = syscall.Write(int(fd), frame)
		return werr != syscall.EAGAIN
	})
	if err != nil {
		return closedOr(err)
	}
	return werr
}

func (p *AFPacket) Close() error {
	if err := p.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

func closedOr(err error) error {
	if errors.Is(err, os.ErrClosed) {
		return ErrClosed
	}
	return err
}
