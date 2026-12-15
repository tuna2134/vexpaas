package master_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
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
		if err == nil && len(insp.Workspaces) >= 1 && len(insp.Workspaces[0].FDBEntries) >= 2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Create a second isolated Workspace ("Staging") via HTTP API -> should allocate VNI 4201 & 10.241.0.0/16
	body := bytes.NewBufferString(`{"name":"Staging","description":"Isolated staging overlay"}`)
	resp, err := http.Post("http://"+masterHTTP+"/api/v1/projects", "application/json", body)
	if err != nil {
		t.Fatalf("create Staging workspace: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating workspace, got %d", resp.StatusCode)
	}
	var stagingWS model.Project
	if err := json.NewDecoder(resp.Body).Decode(&stagingWS); err != nil {
		t.Fatalf("decode workspace: %v", err)
	}
	if stagingWS.VNI != 4201 || stagingWS.NetworkCIDR != "10.241.0.0/16" || stagingWS.BridgeName != "vxpbr4201" {
		t.Fatalf("unexpected staging workspace network: %+v", stagingWS)
	}

	// Wait until worker-tokyo-1 receives the second workspace's VXLAN over gRPC
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		insp, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
		if err == nil && len(insp.Workspaces) == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 1. Deploy 2-replica Container Image service in Production workspace (VNI 4200, 10.240.0.0/16)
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

	// 2. Deploy Dockerfile-built service in Staging workspace (VNI 4201, 10.241.0.0/16)
	dfSvc := &model.Service{
		ID:         "svc-api",
		ProjectID:  stagingWS.ID,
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

	insp1, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
	if err != nil {
		t.Fatalf("InspectNodeVXLAN worker-tokyo-1: %v", err)
	}
	insp2, err := srv.InspectNodeVXLAN(ctx, "worker-osaka-2")
	if err != nil {
		t.Fatalf("InspectNodeVXLAN worker-osaka-2: %v", err)
	}

	if len(insp1.Workspaces) != 2 || len(insp2.Workspaces) != 2 {
		t.Fatalf("expected 2 isolated workspace VXLANs on each worker, got w1=%d w2=%d", len(insp1.Workspaces), len(insp2.Workspaces))
	}

	// Verify Production (VNI 4200, 10.240.x.y) and Staging (VNI 4201, 10.241.x.y) have distinct veths and non-overlapping CIDRs!
	prodVeths := 0
	stagingVeths := 0
	for _, insp := range []*model.VXLANInspection{insp1, insp2} {
		for _, ws := range insp.Workspaces {
			switch ws.VNI {
			case 4200:
				for _, v := range ws.VethPairs {
					if !strings.HasPrefix(v.OverlayIP, "10.240.") {
						t.Fatalf("expected Production overlay IP in 10.240.x.y, got %s", v.OverlayIP)
					}
					prodVeths++
				}
			case 4201:
				for _, v := range ws.VethPairs {
					if !strings.HasPrefix(v.OverlayIP, "10.241.") {
						t.Fatalf("expected Staging overlay IP in 10.241.x.y, got %s", v.OverlayIP)
					}
					stagingVeths++
				}
			default:
				t.Fatalf("unexpected VNI %d", ws.VNI)
			}
		}
	}
	if prodVeths != 2 || stagingVeths != 2 {
		t.Fatalf("expected 2 Production veths (VNI 4200) and 2 Staging veths (VNI 4201), got prod=%d staging=%d", prodVeths, stagingVeths)
	}
}
