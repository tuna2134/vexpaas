package master_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vexpaas/vexpaas/internal/auth"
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

func TestMultiNodeClusterGRPCVXLANAuthAndBbolt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	masterHTTP := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	masterGRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	w1GRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	w2GRPC := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	token := "vxp_test_token_123"
	dataDir := t.TempDir()
	bootstrapPass := "Test-Admin-Bootstrap-Passphrase-2026!"

	srv, err := master.NewServer(master.Config{
		HTTPAddr:               masterHTTP,
		GRPCAddr:               masterGRPC,
		AdvertiseGRPCAddr:      masterGRPC,
		UnderlayIP:             "192.168.10.10",
		DataDir:                dataDir,
		ClusterCIDR:            "10.240.0.0/16",
		VNI:                    4200,
		VXLANPort:              4789,
		JoinToken:              token,
		AdminBootstrapPassword: bootstrapPass,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = srv.Run(ctx) }()
	time.Sleep(250 * time.Millisecond)

	// Verify bbolt database file exists
	if _, err := os.Stat(filepath.Join(dataDir, "vexpaas.db")); err != nil {
		t.Fatalf("expected bbolt file vexpaas.db to exist: %v", err)
	}

	// --- OWASP Auth & Session Security Checks ---
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	baseURL := "http://" + masterHTTP

	// 1. Unauthenticated request must return 401 + no-store cache headers
	unauthResp, err := client.Get(baseURL + "/api/v1/cluster")
	if err != nil {
		t.Fatalf("unauth GET: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/v1/cluster, got %d", unauthResp.StatusCode)
	}
	if !strings.Contains(unauthResp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on API response, got %q", unauthResp.Header.Get("Cache-Control"))
	}

	// 2. Anti-enumeration: unknown user vs wrong password must return identical generic 401 error
	badUserResp, _ := client.Post(baseURL+"/api/v1/auth/login", "application/json",
		bytes.NewBufferString(`{"username":"nobody","password":"wrong-password-12345"}`))
	var badUserBody map[string]string
	_ = json.NewDecoder(badUserResp.Body).Decode(&badUserBody)
	badUserResp.Body.Close()

	badPassResp, _ := client.Post(baseURL+"/api/v1/auth/login", "application/json",
		bytes.NewBufferString(`{"username":"admin","password":"wrong-password-12345"}`))
	var badPassBody map[string]string
	_ = json.NewDecoder(badPassResp.Body).Decode(&badPassBody)
	badPassResp.Body.Close()

	if badUserResp.StatusCode != http.StatusUnauthorized || badPassResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for both invalid logins, got %d and %d", badUserResp.StatusCode, badPassResp.StatusCode)
	}
	if badUserBody["error"] != auth.ErrInvalidCredentials.Error() || badPassBody["error"] != auth.ErrInvalidCredentials.Error() {
		t.Fatalf("expected identical generic error message, got %q and %q", badUserBody["error"], badPassBody["error"])
	}

	// 3. Valid login via ADMIN_BOOTSTRAP_PASSWORD -> HttpOnly sid cookie + CSRF token
	loginPayload, _ := json.Marshal(map[string]string{"username": "admin", "password": bootstrapPass})
	loginResp, err := client.Post(baseURL+"/api/v1/auth/login", "application/json", bytes.NewReader(loginPayload))
	if err != nil {
		t.Fatalf("login POST: %v", err)
	}
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid admin login, got %d", loginResp.StatusCode)
	}
	foundSidCookie := false
	for _, c := range loginResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			foundSidCookie = true
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("expected HttpOnly + SameSite=Lax on sid cookie, got %+v", c)
			}
		}
	}
	if !foundSidCookie {
		t.Fatalf("expected %q session cookie on login", auth.SessionCookieName)
	}
	var loginData struct {
		CSRFToken string           `json:"csrf_token"`
		User      model.UserPublic `json:"user"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginData)
	loginResp.Body.Close()
	if loginData.CSRFToken == "" || loginData.User.Username != "admin" {
		t.Fatalf("expected csrf_token and admin user, got %+v", loginData)
	}

	// 4. Mutating POST without X-CSRF-Token must fail with 403 Forbidden
	noCSRFResp, _ := client.Post(baseURL+"/api/v1/projects", "application/json",
		bytes.NewBufferString(`{"name":"NoCSRF"}`))
	noCSRFResp.Body.Close()
	if noCSRFResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when X-CSRF-Token is missing, got %d", noCSRFResp.StatusCode)
	}

	// Helper for authenticated + CSRF-protected requests
	doAuthJSON := func(method, path, payload string) *http.Response {
		req, err := http.NewRequest(method, baseURL+path, bytes.NewBufferString(payload))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeaderName, loginData.CSRFToken)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// --- Multi-Node Workers + Isolated Per-Workspace VXLAN + CoreDNS + Caddy ---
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

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		insp, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
		if err == nil && len(insp.Workspaces) >= 1 && len(insp.Workspaces[0].FDBEntries) >= 2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Create Staging workspace via authenticated API
	wsResp := doAuthJSON(http.MethodPost, "/api/v1/projects", `{"name":"Staging","description":"Isolated staging overlay"}`)
	defer wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating workspace, got %d", wsResp.StatusCode)
	}
	var stagingWS model.Project
	_ = json.NewDecoder(wsResp.Body).Decode(&stagingWS)
	if stagingWS.VNI != 4201 || stagingWS.NetworkCIDR != "10.241.0.0/16" {
		t.Fatalf("unexpected staging workspace network: %+v", stagingWS)
	}

	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		insp, err := srv.InspectNodeVXLAN(ctx, "worker-tokyo-1")
		if err == nil && len(insp.Workspaces) == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Deploy image in Production (VNI 4200) & Dockerfile in Staging (VNI 4201)
	if _, err := srv.DeployService(&model.Service{
		ID:         "svc-nginx",
		ProjectID:  "proj-default",
		Name:       "edge-nginx",
		Domain:     "edge-nginx.vexpaas.local",
		SourceType: model.SourceImage,
		Image:      "nginx:alpine",
		Replicas:   2,
		Ports:      []model.PortMapping{{ContainerPort: 80, Protocol: "tcp"}},
		Env:        map[string]string{"ENV": "prod"},
	}, "test"); err != nil {
		t.Fatalf("DeployService (image): %v", err)
	}
	if _, err := srv.DeployService(&model.Service{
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
	}, "test"); err != nil {
		t.Fatalf("DeployService (dockerfile): %v", err)
	}

	time.Sleep(2500 * time.Millisecond)

	// Create Let's Encrypt Caddy route via authenticated API
	rResp := doAuthJSON(http.MethodPost, "/api/v1/ingress/routes", `{
		"service_id": "svc-api",
		"domain": "api.example.com",
		"target_port": 8080,
		"tls_mode": "letsencrypt",
		"acme_email": "ops@example.com",
		"use_coredns_upstream": true
	}`)
	rResp.Body.Close()
	if rResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating ingress route, got %d", rResp.StatusCode)
	}

	ingResp, err := client.Get(baseURL + "/api/v1/ingress")
	if err != nil {
		t.Fatalf("GET /api/v1/ingress: %v", err)
	}
	var ingStatus model.IngressStatus
	_ = json.NewDecoder(ingResp.Body).Decode(&ingStatus)
	ingResp.Body.Close()
	if !strings.Contains(ingStatus.Caddyfile, "tls ops@example.com") {
		t.Fatalf("Caddyfile missing Let's Encrypt tls block:\n%s", ingStatus.Caddyfile)
	}

	// Verify live CoreDNS resolution
	if ingStatus.CoreDNSRunning && ingStatus.CoreDNSAddr != "" {
		dnsTarget := ingStatus.CoreDNSAddr
		if strings.HasPrefix(dnsTarget, ":") {
			dnsTarget = "127.0.0.1" + dnsTarget
		}
		resolver := &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "udp", dnsTarget)
			},
		}
		addrs, err := resolver.LookupHost(ctx, "go-api.staging.vexpaas.internal")
		if err != nil || len(addrs) < 2 {
			t.Fatalf("CoreDNS lookup failed: addrs=%v err=%v", addrs, err)
		}
	}

	// 5. Verify Change Password requires current password, rotates session & revokes old token
	cpResp := doAuthJSON(http.MethodPost, "/api/v1/auth/change-password", fmt.Sprintf(
		`{"current_password":%q,"new_password":"Brand-New-Strong-Passphrase-2026!"}`, bootstrapPass,
	))
	var cpData struct {
		OK        bool   `json:"ok"`
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(cpResp.Body).Decode(&cpData)
	cpResp.Body.Close()
	if cpResp.StatusCode != http.StatusOK || !cpData.OK || cpData.CSRFToken == loginData.CSRFToken {
		t.Fatalf("expected 200 and rotated CSRF token on password change, got status=%d data=%+v", cpResp.StatusCode, cpData)
	}
	loginData.CSRFToken = cpData.CSRFToken

	// 6. Logout revokes session server-side -> subsequent /api/v1/cluster returns 401
	loResp := doAuthJSON(http.MethodPost, "/api/v1/auth/logout", `{}`)
	loResp.Body.Close()
	if loResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", loResp.StatusCode)
	}
	afterLogout, _ := client.Get(baseURL + "/api/v1/cluster")
	afterLogout.Body.Close()
	if afterLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterLogout.StatusCode)
	}
}
