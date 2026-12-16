package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vexpaas/vexpaas/internal/model"
)

const (
	LetsEncryptProdCA    = "https://acme-v02.api.letsencrypt.org/directory"
	LetsEncryptStagingCA = "https://acme-staging-v02.api.letsencrypt.org/directory"
)

// CaddyManager renders both a human-readable Caddyfile and native Caddy Admin JSON
// (with Let's Encrypt ACME / Staging / Internal CA automation policies),
// and pushes zero-downtime live updates via Caddy's Admin API (POST /load).
type CaddyManager struct {
	mu           sync.RWMutex
	dir          string
	adminURL     string
	caddyBin     string
	httpPort     int
	httpsPort    int
	driver       string // "caddy-managed", "caddy-admin-api", "config-and-builtin-proxy"
	running      bool
	caddyfile    string
	caddyJSON    string
	lastSyncErr  string
	lastSyncedAt time.Time

	cmd        *exec.Cmd
	httpClient *http.Client
}

func NewCaddyManager(dataDir, adminURL, binOverride string, httpPort, httpsPort int) *CaddyManager {
	if adminURL == "" {
		adminURL = "http://127.0.0.1:2019"
	}
	if httpPort == 0 {
		httpPort = 80
	}
	if httpsPort == 0 {
		httpsPort = 443
	}
	return &CaddyManager{
		dir:        filepath.Join(dataDir, "ingress", "caddy"),
		adminURL:   strings.TrimRight(adminURL, "/"),
		caddyBin:   binOverride,
		httpPort:   httpPort,
		httpsPort:  httpsPort,
		httpClient: &http.Client{Timeout: 3 * time.Second},
	}
}

func (c *CaddyManager) Start(ctx context.Context) error {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return fmt.Errorf("mkdir caddy dir: %w", err)
	}

	// 1. Check if an external Caddy Admin API is already reachable
	if c.pingAdminAPI() {
		c.mu.Lock()
		c.driver = "caddy-admin-api"
		c.running = true
		c.mu.Unlock()
		log.Printf("[ingress/caddy] connected to running Caddy Admin API at %s", c.adminURL)
		return nil
	}

	// 2. Otherwise, check if the caddy binary is installed and launch it
	bin := c.caddyBin
	if bin == "" {
		if found, err := exec.LookPath("caddy"); err == nil {
			bin = found
		}
	}
	if bin != "" {
		initJSON := `{"admin":{"listen":"127.0.0.1:2019"}}`
		cfgPath := filepath.Join(c.dir, "caddy.json")
		_ = os.WriteFile(cfgPath, []byte(initJSON), 0o644)

		cmd := exec.CommandContext(ctx, bin, "run", "--config", cfgPath)
		if err := cmd.Start(); err == nil {
			c.mu.Lock()
			c.driver = "caddy-managed"
			c.running = true
			c.cmd = cmd
			c.mu.Unlock()
			log.Printf("[ingress/caddy] started managed Caddy server (%s, admin=%s)", bin, c.adminURL)
			go func() {
				_ = cmd.Wait()
				c.mu.Lock()
				c.running = false
				c.mu.Unlock()
			}()
			return nil
		}
	}

	// 3. Fallback: generate Caddyfile + caddy.json on disk & serve domains via Master's built-in Host reverse proxy
	c.mu.Lock()
	c.driver = "config-and-builtin-proxy"
	c.running = false
	c.mu.Unlock()
	log.Printf("[ingress/caddy] caddy binary/admin not detected; generating Caddyfile & caddy.json in %s (domain routing active via built-in Host proxy)", c.dir)
	return nil
}

func (c *CaddyManager) pingAdminAPI() bool {
	resp, err := c.httpClient.Get(c.adminURL + "/config/")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 500
}

func (c *CaddyManager) Reconcile(
	cfg model.ClusterConfig,
	projects []*model.Project,
	services []*model.Service,
	routes []*model.IngressRoute,
) error {
	if cfg.CaddyAdminURL != "" {
		c.mu.Lock()
		c.adminURL = strings.TrimRight(cfg.CaddyAdminURL, "/")
		c.mu.Unlock()
	}

	svcMap := make(map[string]*model.Service, len(services))
	for _, s := range services {
		svcMap[s.ID] = s
	}
	projMap := make(map[string]*model.Project, len(projects))
	for _, p := range projects {
		projMap[p.ID] = p
	}

	caddyfile := c.renderCaddyfile(cfg, projMap, svcMap, routes)
	caddyJSON := c.renderCaddyJSON(cfg, projMap, svcMap, routes)

	_ = os.MkdirAll(c.dir, 0o755)
	_ = os.WriteFile(filepath.Join(c.dir, "Caddyfile"), []byte(caddyfile), 0o644)
	_ = os.WriteFile(filepath.Join(c.dir, "caddy.json"), []byte(caddyJSON), 0o644)

	var syncErr string
	isRunning := false
	driver := "config-and-builtin-proxy"

	if c.pingAdminAPI() {
		req, err := http.NewRequest(http.MethodPost, c.adminURL+"/load", bytes.NewBufferString(caddyJSON))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			resp, err := c.httpClient.Do(req)
			if err != nil {
				syncErr = fmt.Sprintf("caddy /load error: %v", err)
			} else {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode >= 300 {
					syncErr = fmt.Sprintf("caddy /load HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
				} else {
					isRunning = true
					c.mu.RLock()
					if c.cmd != nil {
						driver = "caddy-managed"
					} else {
						driver = "caddy-admin-api"
					}
					c.mu.RUnlock()
				}
			}
		}
	}

	c.mu.Lock()
	c.caddyfile = caddyfile
	c.caddyJSON = caddyJSON
	c.lastSyncErr = syncErr
	c.lastSyncedAt = time.Now().UTC()
	if isRunning {
		c.running = true
		c.driver = driver
	}
	c.mu.Unlock()

	return nil
}

func resolveUpstreams(route *model.IngressRoute, svc *model.Service, ws *model.Project) ([]string, string) {
	port := route.TargetPort
	if port == 0 && svc != nil && len(svc.Ports) > 0 {
		port = svc.Ports[0].ContainerPort
	}
	if port == 0 {
		port = 80
	}

	wsName := "default"
	if ws != nil {
		wsName = ws.Name
	}
	coreDNSName := ""
	if svc != nil {
		coreDNSName = ServiceCoreDNSName(svc.Name, wsName)
	}

	if route.UseCoreDNSUpstream && coreDNSName != "" {
		return []string{fmt.Sprintf("%s:%d", coreDNSName, port)}, coreDNSName
	}

	var dials []string
	if svc != nil {
		for _, inst := range svc.Instances {
			if inst.OverlayIP != "" && inst.Status == "running" {
				dials = append(dials, fmt.Sprintf("%s:%d", inst.OverlayIP, port))
			}
		}
	}
	if len(dials) == 0 && coreDNSName != "" {
		dials = append(dials, fmt.Sprintf("%s:%d", coreDNSName, port))
	}
	return dials, coreDNSName
}

func (c *CaddyManager) renderCaddyfile(
	cfg model.ClusterConfig,
	projMap map[string]*model.Project,
	svcMap map[string]*model.Service,
	routes []*model.IngressRoute,
) string {
	var b strings.Builder
	b.WriteString("# Auto-generated by VexPaaS Master Control Plane (Caddy + CoreDNS + Let's Encrypt)\n")
	b.WriteString("{\n")
	adminListen := strings.TrimPrefix(strings.TrimPrefix(c.adminURL, "http://"), "https://")
	if adminListen == "" {
		adminListen = "127.0.0.1:2019"
	}
	fmt.Fprintf(&b, "    admin %s\n", adminListen)
	fmt.Fprintf(&b, "    http_port %d\n", c.httpPort)
	fmt.Fprintf(&b, "    https_port %d\n", c.httpsPort)
	if cfg.ACMEEmail != "" {
		fmt.Fprintf(&b, "    email %s\n", cfg.ACMEEmail)
	}
	if cfg.ACMEStaging {
		fmt.Fprintf(&b, "    acme_ca %s\n", LetsEncryptStagingCA)
	}
	b.WriteString("}\n\n")

	enabledCount := 0
	for _, rt := range routes {
		if !rt.Enabled || rt.Domain == "" {
			continue
		}
		enabledCount++
		svc := svcMap[rt.ServiceID]
		ws := projMap[rt.WorkspaceID]
		upstreams, coreDNSName := resolveUpstreams(rt, svc, ws)

		siteAddr := rt.Domain
		if rt.TLSMode == model.TLSNone {
			siteAddr = "http://" + rt.Domain
		}

		fmt.Fprintf(&b, "# Service: %s (workspace=%s, coredns=%s)\n", rt.ServiceName, rt.WorkspaceName, coreDNSName)
		fmt.Fprintf(&b, "%s {\n", siteAddr)

		switch rt.TLSMode {
		case model.TLSLetsEncrypt:
			email := rt.ACMEEmail
			if email == "" {
				email = cfg.ACMEEmail
			}
			if email != "" {
				fmt.Fprintf(&b, "    tls %s {\n", email)
				fmt.Fprintf(&b, "        ca %s\n", LetsEncryptProdCA)
				b.WriteString("    }\n")
			} else {
				b.WriteString("    tls {\n")
				fmt.Fprintf(&b, "        ca %s\n", LetsEncryptProdCA)
				b.WriteString("    }\n")
			}
		case model.TLSLetsEncryptStaging:
			email := rt.ACMEEmail
			if email == "" {
				email = cfg.ACMEEmail
			}
			if email != "" {
				fmt.Fprintf(&b, "    tls %s {\n", email)
			} else {
				b.WriteString("    tls {\n")
			}
			fmt.Fprintf(&b, "        ca %s\n", LetsEncryptStagingCA)
			b.WriteString("    }\n")
		case model.TLSInternal:
			b.WriteString("    tls internal\n")
		}

		b.WriteString("    encode zstd gzip\n")

		proxyBlock := func(indent string) {
			fmt.Fprintf(&b, "%sreverse_proxy %s {\n", indent, strings.Join(upstreams, " "))
			fmt.Fprintf(&b, "%s    lb_policy round_robin\n", indent)
			fmt.Fprintf(&b, "%s    header_up X-Forwarded-Proto {scheme}\n", indent)
			fmt.Fprintf(&b, "%s    header_up X-VexPaaS-Service %s\n", indent, rt.ServiceName)
			fmt.Fprintf(&b, "%s    header_up X-VexPaaS-Workspace %s\n", indent, rt.WorkspaceName)
			fmt.Fprintf(&b, "%s}\n", indent)
		}

		if rt.PathPrefix != "" && rt.PathPrefix != "/" {
			fmt.Fprintf(&b, "    handle %s* {\n", strings.TrimRight(rt.PathPrefix, "/"))
			proxyBlock("        ")
			b.WriteString("    }\n")
		} else {
			proxyBlock("    ")
		}

		b.WriteString("}\n\n")
	}

	if enabledCount == 0 {
		b.WriteString("# No domain reverse proxy routes configured yet.\n")
	}
	return b.String()
}

func (c *CaddyManager) renderCaddyJSON(
	cfg model.ClusterConfig,
	projMap map[string]*model.Project,
	svcMap map[string]*model.Service,
	routes []*model.IngressRoute,
) string {
	adminListen := strings.TrimPrefix(strings.TrimPrefix(c.adminURL, "http://"), "https://")
	if adminListen == "" {
		adminListen = "127.0.0.1:2019"
	}

	httpRoutes := make([]map[string]any, 0)
	tlsPolicies := make([]map[string]any, 0)
	hasHTTPS := false

	for _, rt := range routes {
		if !rt.Enabled || rt.Domain == "" {
			continue
		}
		svc := svcMap[rt.ServiceID]
		ws := projMap[rt.WorkspaceID]
		upstreams, _ := resolveUpstreams(rt, svc, ws)

		upstreamObjs := make([]map[string]any, 0, len(upstreams))
		for _, dial := range upstreams {
			upstreamObjs = append(upstreamObjs, map[string]any{"dial": dial})
		}

		matchObj := map[string]any{
			"host": []string{rt.Domain},
		}
		if rt.PathPrefix != "" && rt.PathPrefix != "/" {
			matchObj["path"] = []string{strings.TrimRight(rt.PathPrefix, "/") + "*"}
		}

		httpRoutes = append(httpRoutes, map[string]any{
			"match": []map[string]any{matchObj},
			"handle": []map[string]any{
				{
					"handler":   "reverse_proxy",
					"upstreams": upstreamObjs,
					"load_balancing": map[string]any{
						"selection_policy": map[string]any{"policy": "round_robin"},
					},
					"headers": map[string]any{
						"request": map[string]any{
							"set": map[string][]string{
								"X-VexPaaS-Service":   {rt.ServiceName},
								"X-VexPaaS-Workspace": {rt.WorkspaceName},
							},
						},
					},
				},
			},
			"terminal": true,
		})

		// TLS / Let's Encrypt Automation Policy per domain
		email := rt.ACMEEmail
		if email == "" {
			email = cfg.ACMEEmail
		}

		switch rt.TLSMode {
		case model.TLSLetsEncrypt:
			hasHTTPS = true
			issuer := map[string]any{
				"module": "acme",
				"ca":     LetsEncryptProdCA,
			}
			if email != "" {
				issuer["email"] = email
			}
			tlsPolicies = append(tlsPolicies, map[string]any{
				"subjects": []string{rt.Domain},
				"issuers":  []map[string]any{issuer},
			})
		case model.TLSLetsEncryptStaging:
			hasHTTPS = true
			issuer := map[string]any{
				"module": "acme",
				"ca":     LetsEncryptStagingCA,
			}
			if email != "" {
				issuer["email"] = email
			}
			tlsPolicies = append(tlsPolicies, map[string]any{
				"subjects": []string{rt.Domain},
				"issuers":  []map[string]any{issuer},
			})
		case model.TLSInternal:
			hasHTTPS = true
			tlsPolicies = append(tlsPolicies, map[string]any{
				"subjects": []string{rt.Domain},
				"issuers":  []map[string]any{{"module": "internal"}},
			})
		}
	}

	listenAddrs := []string{fmt.Sprintf(":%d", c.httpPort)}
	if hasHTTPS {
		listenAddrs = append(listenAddrs, fmt.Sprintf(":%d", c.httpsPort))
	}

	apps := map[string]any{
		"http": map[string]any{
			"http_port":  c.httpPort,
			"https_port": c.httpsPort,
			"servers": map[string]any{
				"vexpaas_ingress": map[string]any{
					"listen": listenAddrs,
					"routes": httpRoutes,
				},
			},
		},
	}
	if len(tlsPolicies) > 0 {
		apps["tls"] = map[string]any{
			"automation": map[string]any{
				"policies": tlsPolicies,
			},
		}
	}

	doc := map[string]any{
		"admin": map[string]any{"listen": adminListen},
		"apps":  apps,
	}
	data, _ := json.MarshalIndent(doc, "", "  ")
	return string(data)
}

func (c *CaddyManager) Snapshot() (driver string, running bool, adminURL string, httpPort, httpsPort int, caddyfile, caddyJSON, lastErr string, lastSynced time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.driver, c.running, c.adminURL, c.httpPort, c.httpsPort, c.caddyfile, c.caddyJSON, c.lastSyncErr, c.lastSyncedAt
}
