package main

import (
	"context"
	"flag"
	"log"
	"os/signal"
	"strings"
	"syscall"

	"github.com/vexpaas/vexpaas/internal/worker"
)

func main() {
	var cfg worker.Config
	var labelsRaw string

	flag.StringVar(&cfg.NodeID, "node-id", "", "Unique worker node ID (defaults to worker-<hostname>)")
	flag.StringVar(&cfg.Hostname, "hostname", "", "Worker hostname")
	flag.StringVar(&cfg.MasterGRPCAddr, "master", "127.0.0.1:9090", "Master ControlPlane gRPC address")
	flag.StringVar(&cfg.JoinToken, "token", "", "Cluster join token printed by master")
	flag.StringVar(&cfg.ListenGRPCAddr, "grpc", ":9091", "WorkerService gRPC listen address")
	flag.StringVar(&cfg.AdvertiseAddr, "advertise-grpc", "", "WorkerService gRPC address advertised to master")
	flag.StringVar(&cfg.UnderlayIP, "underlay-ip", "", "Underlay IPv4 address for VXLAN VTEP")
	flag.StringVar(&cfg.UnderlayIface, "underlay-iface", "", "Underlay network interface name (auto-detected if empty)")
	flag.StringVar(&cfg.ContainerdSocket, "containerd-socket", "/run/containerd/containerd.sock", "Path to containerd gRPC socket")
	flag.BoolVar(&cfg.Simulate, "simulate", false, "Force simulated VXLAN/containerd/builder drivers (useful for non-root multi-node dev clusters)")
	flag.StringVar(&cfg.BuilderDriver, "builder", "auto", "Dockerfile builder driver: auto, buildkit, nerdctl, docker, simulated")
	flag.StringVar(&labelsRaw, "labels", "", "Comma-separated key=value node labels (e.g. region=tokyo,tier=compute)")
	flag.Parse()

	cfg.Labels = parseLabels(labelsRaw)

	agent, err := worker.NewAgent(cfg)
	if err != nil {
		log.Fatalf("failed to initialize worker agent: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := agent.Run(ctx); err != nil && err != context.Canceled {
		log.Fatalf("worker agent exited with error: %v", err)
	}
}

func parseLabels(raw string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	for _, pair := range strings.Split(raw, ",") {
		kv := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(kv) == 2 && kv[0] != "" {
			out[kv[0]] = kv[1]
		}
	}
	return out
}
