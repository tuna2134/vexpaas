package master

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"google.golang.org/grpc"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
	"github.com/vexpaas/vexpaas/internal/model"
	"github.com/vexpaas/vexpaas/internal/network/vxlan"
	"github.com/vexpaas/vexpaas/internal/store"
)

type Config struct {
	HTTPAddr          string // e.g., ":8080"
	GRPCAddr          string // e.g., ":9090"
	AdvertiseGRPCAddr string // e.g., "10.0.0.10:9090"
	UnderlayIP        string
	DataDir           string
	UIDir             string // optional disk override for Next.js static export
	ClusterCIDR       string
	VNI               uint32
	VXLANPort         int32
	JoinToken         string
}

type Server struct {
	cfg        Config
	store      *store.Store
	grpcServer *grpc.Server
	httpServer *http.Server

	streamsMu     sync.RWMutex
	workerStreams map[string]chan *clusterv1.NodeCommand

	pendingMu         sync.Mutex
	pendingExtraNodes map[string][]*model.Node
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = ":8080"
	}
	if cfg.GRPCAddr == "" {
		cfg.GRPCAddr = ":9090"
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data/master"
	}
	if cfg.UnderlayIP == "" {
		cfg.UnderlayIP = vxlan.DetectPrimaryIP()
	}
	if cfg.AdvertiseGRPCAddr == "" {
		_, port, _ := net.SplitHostPort(cfg.GRPCAddr)
		if port == "" {
			port = "9090"
		}
		cfg.AdvertiseGRPCAddr = net.JoinHostPort(cfg.UnderlayIP, port)
	}

	st, err := store.New(cfg.DataDir, cfg.ClusterCIDR, cfg.VNI, cfg.VXLANPort, cfg.JoinToken)
	if err != nil {
		return nil, err
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "vexpaas-master"
	}
	_, _ = st.RegisterNode(&model.Node{
		ID:            "master-0",
		Hostname:      hostname,
		Role:          "master",
		UnderlayIP:    cfg.UnderlayIP,
		VtepMAC:       vxlan.GenerateVtepMAC("master-0"),
		RuntimeDriver: "control-plane",
		VXLANDriver:   "control-plane",
		BuilderDriver: "coordinator",
		Resources: model.NodeResources{
			CPUCores:        int32(runtime.NumCPU()),
			MemoryTotalMB:   8192,
			MemoryUsedMB:    1420,
			CPUUsagePercent: 8.4,
			DiskTotalGB:     120,
			DiskUsedGB:      24,
		},
	})

	return &Server{
		cfg:               cfg,
		store:             st,
		workerStreams:     make(map[string]chan *clusterv1.NodeCommand),
		pendingExtraNodes: make(map[string][]*model.Node),
	}, nil
}

func (s *Server) registerWorkerStream(nodeID string) chan *clusterv1.NodeCommand {
	ch := make(chan *clusterv1.NodeCommand, 64)
	s.streamsMu.Lock()
	if old, ok := s.workerStreams[nodeID]; ok {
		close(old)
	}
	s.workerStreams[nodeID] = ch
	s.streamsMu.Unlock()
	return ch
}

func (s *Server) unregisterWorkerStream(nodeID string, ch chan *clusterv1.NodeCommand) {
	s.streamsMu.Lock()
	if cur, ok := s.workerStreams[nodeID]; ok && cur == ch {
		delete(s.workerStreams, nodeID)
	}
	s.streamsMu.Unlock()
}

func (s *Server) sendCommand(nodeID string, cmd *clusterv1.NodeCommand) error {
	s.streamsMu.RLock()
	ch, ok := s.workerStreams[nodeID]
	s.streamsMu.RUnlock()
	if !ok {
		return fmt.Errorf("worker node %s is not connected to command stream", nodeID)
	}
	select {
	case ch <- cmd:
		return nil
	case <-time.After(3 * time.Second):
		return fmt.Errorf("timeout dispatching command to worker %s", nodeID)
	}
}

func (s *Server) Run(ctx context.Context) error {
	// 1. Start ControlPlane gRPC Server
	grpcLis, err := net.Listen("tcp", s.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen grpc %s: %w", s.cfg.GRPCAddr, err)
	}
	s.grpcServer = grpc.NewServer()
	clusterv1.RegisterControlPlaneServiceServer(s.grpcServer, &controlPlaneServer{master: s})

	// 2. Start HTTP Server (REST API + SSE + Overlay Proxy + Embedded Next.js UI)
	s.httpServer = &http.Server{
		Addr:              s.cfg.HTTPAddr,
		Handler:           s.buildHTTPHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// 3. Node health watchdog
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if offline := s.store.MarkStaleNodesOffline(15 * time.Second); len(offline) > 0 {
					log.Printf("[master] marked stale worker nodes offline: %v", offline)
				}
			}
		}
	}()

	errCh := make(chan error, 2)
	go func() {
		cfg := s.store.GetClusterConfig()
		log.Printf("[master] ControlPlane gRPC listening on %s (VXLAN CIDR=%s VNI=%d Port=%d)",
			s.cfg.GRPCAddr, cfg.ClusterCIDR, cfg.VNI, cfg.VXLANPort)
		log.Printf("[master] Cluster Join Token: %s", cfg.JoinToken)
		if err := s.grpcServer.Serve(grpcLis); err != nil {
			errCh <- err
		}
	}()

	go func() {
		log.Printf("[master] Web Dashboard & API listening on http://%s", s.cfg.HTTPAddr)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		log.Printf("[master] shutting down...")
		s.grpcServer.GracefulStop()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	}
}
