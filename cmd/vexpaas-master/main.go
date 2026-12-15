package main

import (
	"context"
	"flag"
	"log"
	"os/signal"
	"syscall"

	"github.com/vexpaas/vexpaas/internal/master"
)

func main() {
	var cfg master.Config
	var vni uint
	var vxlanPort int

	flag.StringVar(&cfg.HTTPAddr, "http", ":8080", "HTTP listen address for Web UI, REST API, and overlay proxy")
	flag.StringVar(&cfg.GRPCAddr, "grpc", ":9090", "gRPC listen address for ControlPlaneService")
	flag.StringVar(&cfg.AdvertiseGRPCAddr, "advertise-grpc", "", "Advertised gRPC address for worker nodes (defaults to <underlay-ip>:<grpc-port>)")
	flag.StringVar(&cfg.UnderlayIP, "underlay-ip", "", "Node underlay IPv4 address for VXLAN")
	flag.StringVar(&cfg.DataDir, "data-dir", "./data/master", "Directory for persistent cluster state")
	flag.StringVar(&cfg.UIDir, "ui-dir", "", "Optional directory path to serve Next.js static export from disk instead of embedded bundle")
	flag.StringVar(&cfg.ClusterCIDR, "cluster-cidr", "10.240.0.0/16", "VXLAN overlay CIDR for the cluster")
	flag.UintVar(&vni, "vni", 4200, "VXLAN Network Identifier (VNI)")
	flag.IntVar(&vxlanPort, "vxlan-port", 4789, "VXLAN UDP encapsulation port")
	flag.StringVar(&cfg.JoinToken, "token", "", "Static cluster join token (auto-generated if empty)")
	flag.Parse()

	cfg.VNI = uint32(vni)
	cfg.VXLANPort = int32(vxlanPort)

	srv, err := master.NewServer(cfg)
	if err != nil {
		log.Fatalf("failed to initialize master server: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		log.Fatalf("master server exited with error: %v", err)
	}
}
