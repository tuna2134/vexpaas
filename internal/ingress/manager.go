package ingress

import (
	"context"

	"github.com/vexpaas/vexpaas/internal/model"
)

// Manager coordinates CoreDNS (internal VXLAN service discovery) and Caddy
// (domain-based reverse proxy + Let's Encrypt ACME TLS certificates).
type Manager struct {
	CoreDNS *CoreDNSManager
	Caddy   *CaddyManager
}

type Config struct {
	DataDir        string
	CoreDNSAddr    string
	CoreDNSBin     string
	CaddyAdminURL  string
	CaddyBin       string
	CaddyHTTPPort  int
	CaddyHTTPSPort int
}

func NewManager(cfg Config) *Manager {
	return &Manager{
		CoreDNS: NewCoreDNSManager(cfg.DataDir, cfg.CoreDNSAddr, cfg.CoreDNSBin),
		Caddy:   NewCaddyManager(cfg.DataDir, cfg.CaddyAdminURL, cfg.CaddyBin, cfg.CaddyHTTPPort, cfg.CaddyHTTPSPort),
	}
}

func (m *Manager) Start(ctx context.Context) error {
	if err := m.CoreDNS.Start(ctx); err != nil {
		return err
	}
	return m.Caddy.Start(ctx)
}

func (m *Manager) Reconcile(
	masterUnderlayIP string,
	cfg model.ClusterConfig,
	projects []*model.Project,
	services []*model.Service,
	routes []*model.IngressRoute,
) error {
	if err := m.CoreDNS.Reconcile(masterUnderlayIP, projects, services, routes); err != nil {
		return err
	}
	return m.Caddy.Reconcile(cfg, projects, services, routes)
}

func (m *Manager) Status(
	cfg model.ClusterConfig,
	projects []*model.Project,
	services []*model.Service,
	routes []*model.IngressRoute,
) *model.IngressStatus {
	dnsDriver, dnsRunning, dnsAddr, corefile, hosts, records := m.CoreDNS.Snapshot()
	caddyDriver, caddyRunning, adminURL, httpPort, httpsPort, caddyfile, caddyJSON, lastErr, lastSynced := m.Caddy.Snapshot()

	projMap := make(map[string]*model.Project, len(projects))
	for _, p := range projects {
		projMap[p.ID] = p
	}
	svcMap := make(map[string]*model.Service, len(services))
	for _, s := range services {
		svcMap[s.ID] = s
	}

	enriched := make([]*model.IngressRoute, 0, len(routes))
	for _, r := range routes {
		cp := *r
		svc := svcMap[cp.ServiceID]
		ws := projMap[cp.WorkspaceID]
		upstreams, coreDNSName := resolveUpstreams(&cp, svc, ws)
		cp.Upstreams = upstreams
		cp.CoreDNSName = coreDNSName
		switch cp.TLSMode {
		case model.TLSLetsEncrypt:
			if cp.Enabled {
				cp.CertStatus = "acme_managed"
			} else {
				cp.CertStatus = "disabled"
			}
		case model.TLSLetsEncryptStaging:
			cp.CertStatus = "acme_staging"
		case model.TLSInternal:
			cp.CertStatus = "internal_ca"
		default:
			cp.CertStatus = "http_only"
		}
		enriched = append(enriched, &cp)
	}

	return &model.IngressStatus{
		CoreDNSDriver:  dnsDriver,
		CoreDNSRunning: dnsRunning,
		CoreDNSAddr:    dnsAddr,
		Corefile:       corefile,
		CoreDNSHosts:   hosts,
		DNSRecords:     records,
		CaddyDriver:    caddyDriver,
		CaddyRunning:   caddyRunning,
		CaddyAdminURL:  adminURL,
		CaddyHTTPPort:  httpPort,
		CaddyHTTPSPort: httpsPort,
		Caddyfile:      caddyfile,
		CaddyJSON:      caddyJSON,
		ACMEEmail:      cfg.ACMEEmail,
		ACMEStaging:    cfg.ACMEStaging,
		BaseDomain:     cfg.BaseDomain,
		LastSyncedAt:   lastSynced,
		LastError:      lastErr,
		Routes:         enriched,
	}
}
