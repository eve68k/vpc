package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/eve68k/vpc/internal/agent"
	"github.com/eve68k/vpc/internal/api"
	"github.com/eve68k/vpc/internal/dataplane"
	"github.com/eve68k/vpc/internal/dataplane/dhcp"
	"github.com/eve68k/vpc/internal/mapping"
	"github.com/eve68k/vpc/internal/port"
	"github.com/eve68k/vpc/internal/pve"
	"github.com/eve68k/vpc/internal/vpc"
)

type config struct {
	host          string
	apiAddr       string
	portKind      string
	mappingFile   string
	pveFakeFile   string
	dhcpServerMAC string
	dhcpLeaseTime uint
}

func main() {
	hostname, _ := os.Hostname()
	var c config
	flag.StringVar(&c.host, "host", hostname, "このホストの名前。VNI レコードの placement と照合する")
	flag.StringVar(&c.apiAddr, "api-addr", "127.0.0.1:7070", "Northbound API の待ち受けアドレス")
	flag.StringVar(&c.portKind, "port-kind", "afpacket", "Port 実装 (afpacket)")
	flag.StringVar(&c.mappingFile, "mapping-file", "", "Mapping Service の代わりに読み込む VNI レコードの JSON")
	flag.StringVar(&c.pveFakeFile, "pve-fake-file", "", "VMController のフェイクに読み込む VM ID → PVE vmid の JSON")
	flag.StringVar(&c.dhcpServerMAC, "dhcp-server-mac", "02:00:00:00:00:fe", "DHCP サーバーとして名乗る MAC アドレス")
	flag.UintVar(&c.dhcpLeaseTime, "dhcp-lease-time", 3600, "DHCP のリース時間 (秒)")
	flag.Parse()

	log := slog.Default()
	if err := run(c, log); err != nil {
		log.Error("vpc-agent", "err", err)
		os.Exit(1)
	}
}

func run(c config, log *slog.Logger) error {
	if c.mappingFile == "" || c.pveFakeFile == "" {
		return errors.New("-mapping-file and -pve-fake-file are required")
	}
	mappingService, err := mapping.LoadStatic(c.mappingFile)
	if err != nil {
		return err
	}
	vms, err := pve.LoadFake(c.pveFakeFile)
	if err != nil {
		return err
	}
	serverMAC, err := net.ParseMAC(c.dhcpServerMAC)
	if err != nil {
		return fmt.Errorf("-dhcp-server-mac: %w", err)
	}

	dhcpServer := &dhcp.Server{ServerMAC: serverMAC, LeaseTime: uint32(c.dhcpLeaseTime)}
	egress := dataplane.Chain(dataplane.LogFrames(log),
		dhcpServer.Middleware,
	)
	dp := dataplane.New(egress, log)
	defer dp.Close()

	a := &agent.Agent{
		Host:      vpc.Host(c.host),
		VMs:       vms,
		Mapping:   mappingService,
		Dataplane: dp,
		OpenPort: func(ifname string) (dataplane.Port, error) {
			return port.Open(c.portKind, ifname)
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Addr: c.apiAddr, Handler: api.NewHandler(a)}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()

	log.Info("vpc-agent started", "host", c.host, "api", c.apiAddr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
