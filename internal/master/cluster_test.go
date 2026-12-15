package master_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/vexpaas/vexpaas/internal/master"
	"github.com/vexpaas/vexpaas/internal/model"
	"github.com/vexpaas/vexpaas/internal/worker"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestMultiNodeClusterGRPCVXLANAndDeploy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	masterHTTP := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	masterGRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	w1GRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	w2GRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	token := "vxp_test_token_123"

	srv, err := master.NewServer(master.Config{
		HTTPAddr:          masterHTTP,
		GRPCAddr:          masterGRPC,
		AdvertiseGRPCAddr: masterGRPC,
		UnderlayIP:        "192.168.10.10",
		DataDir:           t.TempDir(),
		ClusterCIDR:       "10.240.0.0/16",
		VNI:               4200,
		VXLANPort:         4789,
		JoinToken:         token,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = srv.Run(ctx) }()
	time.Sleep(250 * time.Millisecond)

	// Start Worker 1 & Worker 2
	for idx, w := range []struct {
		id, host, ip, addr string
	}{
		{"worker-tokyo-1", "tokyo-1", "192.168.10.11", w1GRPC},
		{"worker-osaka-2", "osaka-2", "192.168.10.12", w2GRPC},
	} {
		agent, err := worker.NewAgent(worker.Config{
			NodeID:         w.id,
			Hostname:       w.host,
			MasterGRPCAddr: masterGRPC,
			JoinToken:      token,
			ListenGRPCAddr: w.addr,
			AdvertiseAddr:  w.addr,
			UnderlayIP:     w.ip,
			Simulate:       true,
			BuilderDriver:  "simulated",
		})
		if err != nil {
			t.Fatalf("NewAgent %d: %v", idx, err)
		}
		go func(a *worker.Agent) { _ = a.Run(ctx) }(agent)
	}

	// Wait until both workers register and sync VXLAN peers
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		insp, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
		if err == nil && len(insp.FDBEntries) >= 2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	insp1, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
	if err != nil {
		t.Fatalf("InspectNodeVXLAN worker-tokyo-1: %v", err)
	}
	if insp1.VNI != 4200 || len(insp1.FDBEntries) < 2 {
		t.Fatalf("expected VNI 4200 and >=2 VXLAN FDB peer entries, got VNI=%d fdb=%d", insp1.VNI, len(insp1.FDBEntries))
	}

	// 1. Deploy 2-replica Container Image service
	imgSvc := &model.Service{
		ID:         "svc-nginx",
		ProjectID:  "proj-default",
		Name:       "edge-nginx",
		Domain:     "edge-nginx.vexpaas.local",
		SourceType: model.SourceImage,
		Image:      "nginx:alpine",
		Replicas:   2,
		Ports:      []model.PortMapping{{ContainerPort: 80, Protocol: "tcp"}},
		Env:        map[string]string{"ENV": "prod"},
	}
	if _, err := srv.DeployService(imgSvc, "test"); err != nil {
		t.Fatalf("DeployService (image): %v", err)
	}

	// 2. Deploy Dockerfile-built service
	dfSvc := &model.Service{
		ID:         "svc-api",
		ProjectID:  "proj-default",
		Name:       "go-api",
		Domain:     "go-api.vexpaas.local",
		SourceType: model.SourceDockerfile,
		BuildConfig: &model.BuildConfig{
			InlineDockerfile: "FROM golang:1.24-alpine\nWORKDIR /app\nCOPY . .\nRUN go build -o server .\nEXPOSE 8080\nCMD [\"./server\"]",
		},
		Replicas: 2,
		Ports:    []model.PortMapping{{ContainerPort: 8080, Protocol: "tcp"}},
		Env:      map[string]string{"PORT": "8080"},
	}
	if _, err := srv.DeployService(dfSvc, "test"); err != nil {
		t.Fatalf("DeployService (dockerfile): %v", err)
	}

	// Wait for deployments & veth attachments to complete
	time.Sleep(2500 * time.Millisecond)

	insp1After, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
	if err != nil {
		t.Fatalf("InspectNodeVXLAN after deploy: %v", err)
	}
	insp2After, err := srv.InspectNodeVXLAN(ctx, "worker-osaka-2")
	if err != nil {
		t.Fatalf("InspectNodeVXLAN worker-osaka-2 after deploy: %v", err)
	}
	totalVeths := len(insp1After.VethPairs) + len(insp2After.VethPairs)
	if totalVeths < 4 {
		t.Fatalf("expected 4 VXLAN container veth pairs across 2 workers, got %d (w1=%d, w2=%d)",
			totalVeths, len(insp1After.VethPairs), len(insp2After.VethPairs))
	}
}
