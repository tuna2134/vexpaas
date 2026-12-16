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
	"github.com/vexpaas/vexpaas/internal/auth"
	"github.com/vexpaas/vexpaas/internal/ingress"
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

	// Authentication bootstrap (reads ADMIN_BOOTSTRAP_PASSWORD env var if empty)
	AdminBootstrapPassword string

	// CoreDNS + Caddy Ingress + Let's Encrypt
	CoreDNSAddr    string // e.g., ":1053" or ":53"
	CoreDNSBin     string
	CaddyAdminURL  string // e.g., "http://127.0.0.1:2019"
	CaddyBin       string
	CaddyHTTPPort  int // default 80
	CaddyHTTPSPort int // default 443
	ACMEEmail      string
}

type Server struct {
	cfg        Config
	store      *store.Store
	auth       *auth.Service
	ingress    *ingress.Manager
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
	if cfg.CoreDNSAddr == "" {
		cfg.CoreDNSAddr = ":1053"
	}
	if cfg.CaddyAdminURL == "" {
		cfg.CaddyAdminURL = "http://127.0.0.1:2019"
	}
	if cfg.CaddyHTTPPort == 0 {
		cfg.CaddyHTTPPort = 80
	}
	if cfg.CaddyHTTPSPort == 0 {
		cfg.CaddyHTTPSPort = 443
	}
	if cfg.AdminBootstrapPassword == "" {
		cfg.AdminBootstrapPassword = os.Getenv("ADMIN_BOOTSTRAP_PASSWORD")
	}

	st, err := store.New(cfg.DataDir, cfg.ClusterCIDR, cfg.VNI, cfg.VXLANPort, cfg.JoinToken)
	if err != nil {
		return nil, err
	}
	if cfg.ACMEEmail != "" {
		_, _ = st.UpdateIngressConfig(nil, &cfg.ACMEEmail, nil, nil)
	}
	if cfg.CaddyAdminURL != "" {
		_, _ = st.UpdateIngressConfig(nil, nil, nil, &cfg.CaddyAdminURL)
	}

	authSvc := auth.NewService(st)
	if _, err := authSvc.BootstrapAdmin(cfg.AdminBootstrapPassword); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("bootstrap admin user: %w", err)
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

	ing := ingress.NewManager(ingress.Config{
		DataDir:        cfg.DataDir,
		CoreDNSAddr:    cfg.CoreDNSAddr,
		CoreDNSBin:     cfg.CoreDNSBin,
		CaddyAdminURL:  cfg.CaddyAdminURL,
		CaddyBin:       cfg.CaddyBin,
		CaddyHTTPPort:  cfg.CaddyHTTPPort,
		CaddyHTTPSPort: cfg.CaddyHTTPSPort,
	})

	return &Server{
		cfg:               cfg,
		store:             st,
		auth:              authSvc,
		ingress:           ing,
		workerStreams:     make(map[string]chan *clusterv1.NodeCommand),
		pendingExtraNodes: make(map[string][]*model.Node),
	}, nil
}

// ReconcileIngress updates CoreDNS hosts/records and reloads Caddy reverse proxy + Let's Encrypt policies.
func (s *Server) ReconcileIngress() {
	if s.ingress == nil {
		return
	}
	cfg := s.store.GetClusterConfig()
	if err := s.ingress.Reconcile(
		s.cfg.UnderlayIP,
		cfg,
		s.store.ListProjects(),
		s.store.ListServices(),
		s.store.ListIngressRoutes(),
	); err != nil {
		log.Printf("[master] ingress reconcile error: %v", err)
	}
}

// IngressStatus returns live CoreDNS & Caddy status, DNS records, and rendered configs.
func (s *Server) IngressStatus() *model.IngressStatus {
	return s.ingress.Status(
		s.store.GetClusterConfig(),
		s.store.ListProjects(),
		s.store.ListServices(),
		s.store.ListIngressRoutes(),
	)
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
	defer s.store.Close()

	// 0. Start session reaper and CoreDNS + Caddy Ingress Manager
	s.auth.StartReaper(ctx)
	if err := s.ingress.Start(ctx); err != nil {
		log.Printf("[master] ingress start warning: %v", err)
	}
	s.ReconcileIngress()

	// 1. Start ControlPlane gRPC Server
	grpcLis, err := net.Listen("tcp", s.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen grpc %s: %w", s.cfg.GRPCAddr, err)
	}
	s.grpcServer = grpc.NewServer()
	clusterv1.RegisterControlPlaneServiceServer(s.grpcServer, &controlPlaneServer{master: s})

	// 2. Start HTTP Server (REST API + SSE + Domain Host Proxy + Embedded Next.js UI)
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
