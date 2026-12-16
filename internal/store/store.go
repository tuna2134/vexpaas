package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/vexpaas/vexpaas/internal/model"
)

const (
	maxLogsPerTarget = 1000
	maxDeployments   = 200
)

var (
	bucketCluster       = []byte("cluster")
	bucketNodes         = []byte("nodes")
	bucketProjects      = []byte("projects")
	bucketServices      = []byte("services")
	bucketIngressRoutes = []byte("ingress_routes")
	bucketDeployments   = []byte("deployments")
	bucketAllocatedIPs  = []byte("allocated_ips")
	bucketUsers         = []byte("users")
	bucketUsersByName   = []byte("users_by_name")
	bucketSessions      = []byte("sessions")

	keyClusterConfig   = []byte("config")
	keyDeploymentsList = []byte("list")
)

var allBuckets = [][]byte{
	bucketCluster,
	bucketNodes,
	bucketProjects,
	bucketServices,
	bucketIngressRoutes,
	bucketDeployments,
	bucketAllocatedIPs,
	bucketUsers,
	bucketUsersByName,
	bucketSessions,
}

type legacyJSONState struct {
	Cluster       model.ClusterConfig            `json:"cluster"`
	Nodes         map[string]*model.Node         `json:"nodes"`
	Projects      map[string]*model.Project      `json:"projects"`
	Services      map[string]*model.Service      `json:"services"`
	IngressRoutes map[string]*model.IngressRoute `json:"ingress_routes"`
	Deployments   []*model.Deployment            `json:"deployments"`
	AllocatedIP   map[string]string              `json:"allocated_ip"`
}

// Store persists all cluster, VXLAN IPAM, ingress, user, and session state in bbolt (vexpaas.db),
// and maintains real-time in-memory log ring buffers with SSE pub/sub.
type Store struct {
	db *bolt.DB
	mu sync.RWMutex

	logsMu  sync.RWMutex
	logs    map[string][]model.LogEntry
	logSubs map[string]map[chan model.LogEntry]struct{}
}

func New(dataDir string, clusterCIDR string, vni uint32, vxlanPort int32, joinToken string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "vexpaas.db")
	db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bbolt db %s: %w", dbPath, err)
	}

	s := &Store{
		db:      db,
		logs:    make(map[string][]model.LogEntry),
		logSubs: make(map[string]map[chan model.LogEntry]struct{}),
	}

	if err := db.Update(func(tx *bolt.Tx) error {
		for _, b := range allBuckets {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}

		// Initialize or migrate ClusterConfig
		cb := tx.Bucket(bucketCluster)
		existingCfg := cb.Get(keyClusterConfig)
		if existingCfg == nil {
			// Check for legacy state.json for seamless one-time migration
			legacyPath := filepath.Join(dataDir, "state.json")
			if raw, err := os.ReadFile(legacyPath); err == nil {
				var legacy legacyJSONState
				if json.Unmarshal(raw, &legacy) == nil && legacy.Cluster.ClusterCIDR != "" {
					if joinToken != "" {
						legacy.Cluster.JoinToken = joinToken
					}
					ensureClusterDefaults(&legacy.Cluster, clusterCIDR, vni, vxlanPort, joinToken)
					if err := putJSON(cb, keyClusterConfig, &legacy.Cluster); err != nil {
						return err
					}
					for id, n := range legacy.Nodes {
						_ = putJSON(tx.Bucket(bucketNodes), []byte(id), n)
					}
					for id, p := range legacy.Projects {
						_ = putJSON(tx.Bucket(bucketProjects), []byte(id), p)
					}
					for id, svc := range legacy.Services {
						_ = putJSON(tx.Bucket(bucketServices), []byte(id), svc)
					}
					for id, rt := range legacy.IngressRoutes {
						_ = putJSON(tx.Bucket(bucketIngressRoutes), []byte(id), rt)
					}
					_ = putJSON(tx.Bucket(bucketDeployments), keyDeploymentsList, legacy.Deployments)
					ab := tx.Bucket(bucketAllocatedIPs)
					for k, v := range legacy.AllocatedIP {
						_ = ab.Put([]byte(k), []byte(v))
					}
					return ensureDefaultWorkspaceTx(tx)
				}
			}

			var cfg model.ClusterConfig
			ensureClusterDefaults(&cfg, clusterCIDR, vni, vxlanPort, joinToken)
			cfg.CreatedAt = time.Now().UTC()
			if err := putJSON(cb, keyClusterConfig, &cfg); err != nil {
				return err
			}
		} else {
			var cfg model.ClusterConfig
			if err := json.Unmarshal(existingCfg, &cfg); err != nil {
				return err
			}
			if joinToken != "" {
				cfg.JoinToken = joinToken
			}
			ensureClusterDefaults(&cfg, clusterCIDR, vni, vxlanPort, joinToken)
			if err := putJSON(cb, keyClusterConfig, &cfg); err != nil {
				return err
			}
		}

		return ensureDefaultWorkspaceTx(tx)
	}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init bbolt schema: %w", err)
	}

	return s, nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func ensureClusterDefaults(cfg *model.ClusterConfig, clusterCIDR string, vni uint32, vxlanPort int32, joinToken string) {
	if cfg.ClusterName == "" {
		cfg.ClusterName = "vexpaas-cluster"
	}
	if cfg.ClusterCIDR == "" {
		if clusterCIDR != "" {
			cfg.ClusterCIDR = clusterCIDR
		} else {
			cfg.ClusterCIDR = "10.240.0.0/16"
		}
	}
	if cfg.VNI == 0 {
		if vni != 0 {
			cfg.VNI = vni
		} else {
			cfg.VNI = 4200
		}
	}
	if cfg.VXLANPort == 0 {
		if vxlanPort != 0 {
			cfg.VXLANPort = vxlanPort
		} else {
			cfg.VXLANPort = 4789
		}
	}
	if cfg.JoinToken == "" {
		if joinToken != "" {
			cfg.JoinToken = joinToken
		} else {
			cfg.JoinToken = GenerateToken(24)
		}
	}
	if cfg.BaseDomain == "" {
		cfg.BaseDomain = "vexpaas.local"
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
	if cfg.CoreDNSAddr == "" {
		cfg.CoreDNSAddr = ":1053"
	}
}

func ensureDefaultWorkspaceTx(tx *bolt.Tx) error {
	cfg := getClusterConfigTx(tx)
	pb := tx.Bucket(bucketProjects)
	count := 0
	_ = pb.ForEach(func(k, v []byte) error {
		count++
		return nil
	})
	if count == 0 {
		defaultProj := &model.Project{
			ID:          "proj-default",
			Name:        "Production",
			Description: "Default workspace with dedicated VXLAN overlay network",
			VNI:         cfg.VNI,
			NetworkCIDR: cfg.ClusterCIDR,
			BridgeName:  fmt.Sprintf("vxpbr%d", cfg.VNI),
			CreatedAt:   time.Now().UTC(),
		}
		return putJSON(pb, []byte(defaultProj.ID), defaultProj)
	}
	// Backfill any migrated workspace missing VNI/CIDR/BridgeName
	var toUpdate []*model.Project
	_ = pb.ForEach(func(k, v []byte) error {
		var p model.Project
		if json.Unmarshal(v, &p) == nil {
			changed := false
			if p.VNI == 0 {
				p.VNI = nextAvailableVNITx(tx)
				changed = true
			}
			if p.NetworkCIDR == "" {
				p.NetworkCIDR = nextAvailableWorkspaceCIDRTx(tx)
				changed = true
			}
			if p.BridgeName == "" {
				p.BridgeName = fmt.Sprintf("vxpbr%d", p.VNI)
				changed = true
			}
			if changed {
				toUpdate = append(toUpdate, &p)
			}
		}
		return nil
	})
	for _, p := range toUpdate {
		if err := putJSON(pb, []byte(p.ID), p); err != nil {
			return err
		}
	}
	return nil
}

func putJSON(b *bolt.Bucket, key []byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put(key, data)
}

func getClusterConfigTx(tx *bolt.Tx) model.ClusterConfig {
	var cfg model.ClusterConfig
	if raw := tx.Bucket(bucketCluster).Get(keyClusterConfig); raw != nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

func nextAvailableVNITx(tx *bolt.Tx) uint32 {
	cfg := getClusterConfigTx(tx)
	base := cfg.VNI
	if base == 0 {
		base = 4200
	}
	used := make(map[uint32]bool)
	_ = tx.Bucket(bucketProjects).ForEach(func(k, v []byte) error {
		var p model.Project
		if json.Unmarshal(v, &p) == nil && p.VNI > 0 {
			used[p.VNI] = true
		}
		return nil
	})
	for cand := base; cand < base+10000; cand++ {
		if !used[cand] {
			return cand
		}
	}
	return base + 1
}

func nextAvailableWorkspaceCIDRTx(tx *bolt.Tx) string {
	cfg := getClusterConfigTx(tx)
	baseIP, _, err := net.ParseCIDR(cfg.ClusterCIDR)
	if err != nil || baseIP.To4() == nil {
		baseIP = net.ParseIP("10.240.0.0")
	}
	ip4 := baseIP.To4()
	used := make(map[string]bool)
	_ = tx.Bucket(bucketProjects).ForEach(func(k, v []byte) error {
		var p model.Project
		if json.Unmarshal(v, &p) == nil && p.NetworkCIDR != "" {
			used[p.NetworkCIDR] = true
		}
		return nil
	})
	startSecond := int(ip4[1])
	for offset := 0; offset < 254; offset++ {
		second := (startSecond + offset) % 255
		if second == 0 {
			continue
		}
		cand := fmt.Sprintf("%d.%d.0.0/16", ip4[0], second)
		if !used[cand] {
			return cand
		}
	}
	return "10.250.0.0/16"
}

// ComputeNodeWorkspaceSubnet derives the deterministic /24 subnet & gateway for a (workspace, node) pair.
func ComputeNodeWorkspaceSubnet(ws *model.Project, nodeOctet int) (string, string, error) {
	baseIP, _, err := net.ParseCIDR(ws.NetworkCIDR)
	if err != nil || baseIP.To4() == nil {
		return "", "", fmt.Errorf("invalid workspace CIDR %q", ws.NetworkCIDR)
	}
	ip4 := baseIP.To4()
	subnet := fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], nodeOctet)
	gw := fmt.Sprintf("%d.%d.%d.1", ip4[0], ip4[1], nodeOctet)
	return subnet, gw, nil
}

func GenerateToken(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return "vxp_" + hex.EncodeToString(b)
}

// --- Cluster Config ---

func (s *Store) GetClusterConfig() model.ClusterConfig {
	var cfg model.ClusterConfig
	_ = s.db.View(func(tx *bolt.Tx) error {
		cfg = getClusterConfigTx(tx)
		return nil
	})
	return cfg
}

func (s *Store) RotateJoinToken() (string, error) {
	var token string
	err := s.db.Update(func(tx *bolt.Tx) error {
		cfg := getClusterConfigTx(tx)
		cfg.JoinToken = GenerateToken(24)
		token = cfg.JoinToken
		return putJSON(tx.Bucket(bucketCluster), keyClusterConfig, &cfg)
	})
	return token, err
}

func (s *Store) UpdateClusterName(name string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		cfg := getClusterConfigTx(tx)
		cfg.ClusterName = name
		return putJSON(tx.Bucket(bucketCluster), keyClusterConfig, &cfg)
	})
}

func (s *Store) UpdateIngressConfig(baseDomain, acmeEmail *string, acmeStaging *bool, caddyAdminURL *string) (model.ClusterConfig, error) {
	var out model.ClusterConfig
	err := s.db.Update(func(tx *bolt.Tx) error {
		cfg := getClusterConfigTx(tx)
		if baseDomain != nil && *baseDomain != "" {
			cfg.BaseDomain = *baseDomain
		}
		if acmeEmail != nil {
			cfg.ACMEEmail = *acmeEmail
		}
		if acmeStaging != nil {
			cfg.ACMEStaging = *acmeStaging
		}
		if caddyAdminURL != nil && *caddyAdminURL != "" {
			cfg.CaddyAdminURL = *caddyAdminURL
		}
		out = cfg
		return putJSON(tx.Bucket(bucketCluster), keyClusterConfig, &cfg)
	})
	return out, err
}

// --- Users (OWASP Auth backed by bbolt) ---

func (s *Store) CountUsers() int {
	n := 0
	_ = s.db.View(func(tx *bolt.Tx) error {
		n = tx.Bucket(bucketUsers).Stats().KeyN
		return nil
	})
	return n
}

func (s *Store) ListUsers() []*model.User {
	var out []*model.User
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketUsers).ForEach(func(k, v []byte) error {
			var u model.User
			if json.Unmarshal(v, &u) == nil {
				out = append(out, &u)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

func (s *Store) GetUserByID(id string) (*model.User, bool) {
	var u model.User
	var found bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketUsers).Get([]byte(id)); raw != nil {
			if json.Unmarshal(raw, &u) == nil {
				found = true
			}
		}
		return nil
	})
	if !found {
		return nil, false
	}
	return &u, true
}

func (s *Store) GetUserByUsername(username string) (*model.User, bool) {
	key := []byte(strings.ToLower(strings.TrimSpace(username)))
	var u model.User
	var found bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		uid := tx.Bucket(bucketUsersByName).Get(key)
		if uid == nil {
			return nil
		}
		if raw := tx.Bucket(bucketUsers).Get(uid); raw != nil {
			if json.Unmarshal(raw, &u) == nil {
				found = true
			}
		}
		return nil
	})
	if !found {
		return nil, false
	}
	return &u, true
}

func (s *Store) CreateUser(u *model.User) error {
	normName := strings.ToLower(strings.TrimSpace(u.Username))
	if normName == "" {
		return errors.New("username is required")
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		idx := tx.Bucket(bucketUsersByName)
		if idx.Get([]byte(normName)) != nil {
			return errors.New("username already exists")
		}
		now := time.Now().UTC()
		if u.CreatedAt.IsZero() {
			u.CreatedAt = now
		}
		u.UpdatedAt = now
		if err := putJSON(tx.Bucket(bucketUsers), []byte(u.ID), u); err != nil {
			return err
		}
		return idx.Put([]byte(normName), []byte(u.ID))
	})
}

func (s *Store) UpdateUser(u *model.User) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		u.UpdatedAt = time.Now().UTC()
		return putJSON(tx.Bucket(bucketUsers), []byte(u.ID), u)
	})
}

func (s *Store) DeleteUser(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		ub := tx.Bucket(bucketUsers)
		raw := ub.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("user %s not found", id)
		}
		var u model.User
		if json.Unmarshal(raw, &u) == nil {
			_ = tx.Bucket(bucketUsersByName).Delete([]byte(strings.ToLower(u.Username)))
		}
		// Revoke all sessions belonging to the deleted user
		sb := tx.Bucket(bucketSessions)
		var delKeys [][]byte
		_ = sb.ForEach(func(k, v []byte) error {
			var sess model.Session
			if json.Unmarshal(v, &sess) == nil && sess.UserID == id {
				cp := make([]byte, len(k))
				copy(cp, k)
				delKeys = append(delKeys, cp)
			}
			return nil
		})
		for _, k := range delKeys {
			_ = sb.Delete(k)
		}
		return ub.Delete([]byte(id))
	})
}

// --- Sessions (OWASP Server-Side Session Storage in bbolt, keyed by SHA-256(rawToken)) ---

func (s *Store) SaveSession(sess *model.Session) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketSessions), []byte(sess.TokenHash), sess)
	})
}

func (s *Store) GetSessionByTokenHash(tokenHash string) (*model.Session, bool) {
	var sess model.Session
	var found bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketSessions).Get([]byte(tokenHash)); raw != nil {
			if json.Unmarshal(raw, &sess) == nil {
				found = true
			}
		}
		return nil
	})
	if !found {
		return nil, false
	}
	return &sess, true
}

func (s *Store) DeleteSessionByTokenHash(tokenHash string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketSessions).Delete([]byte(tokenHash))
	})
}

func (s *Store) DeleteSessionByIDForUser(userID, sessionID string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketSessions)
		var targetKey []byte
		_ = sb.ForEach(func(k, v []byte) error {
			var sess model.Session
			if json.Unmarshal(v, &sess) == nil && sess.UserID == userID && sess.ID == sessionID {
				targetKey = append([]byte(nil), k...)
			}
			return nil
		})
		if targetKey == nil {
			return fmt.Errorf("session not found")
		}
		return sb.Delete(targetKey)
	})
}

func (s *Store) ListSessionsForUser(userID string) []*model.Session {
	var out []*model.Session
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketSessions).ForEach(func(k, v []byte) error {
			var sess model.Session
			if json.Unmarshal(v, &sess) == nil && sess.UserID == userID {
				out = append(out, &sess)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastActivityAt.After(out[j].LastActivityAt)
	})
	return out
}

func (s *Store) RevokeUserSessions(userID string, exceptTokenHash string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketSessions)
		var toDel [][]byte
		_ = sb.ForEach(func(k, v []byte) error {
			var sess model.Session
			if json.Unmarshal(v, &sess) == nil && sess.UserID == userID && sess.TokenHash != exceptTokenHash {
				toDel = append(toDel, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range toDel {
			_ = sb.Delete(k)
		}
		return nil
	})
}

func (s *Store) PurgeExpiredSessions(idleTimeout time.Duration) int {
	now := time.Now().UTC()
	purged := 0
	_ = s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketSessions)
		var toDel [][]byte
		_ = sb.ForEach(func(k, v []byte) error {
			var sess model.Session
			if json.Unmarshal(v, &sess) != nil || now.After(sess.ExpiresAt) || now.Sub(sess.LastActivityAt) > idleTimeout {
				toDel = append(toDel, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range toDel {
			if sb.Delete(k) == nil {
				purged++
			}
		}
		return nil
	})
	return purged
}

// --- Ingress Routes (Domain -> Service + Let's Encrypt TLS) ---

func (s *Store) ListIngressRoutes() []*model.IngressRoute {
	res := make([]*model.IngressRoute, 0)
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketIngressRoutes).ForEach(func(k, v []byte) error {
			var r model.IngressRoute
			if json.Unmarshal(v, &r) == nil {
				res = append(res, &r)
			}
			return nil
		})
	})
	sort.Slice(res, func(i, j int) bool {
		if res[i].Domain != res[j].Domain {
			return res[i].Domain < res[j].Domain
		}
		return res[i].CreatedAt.Before(res[j].CreatedAt)
	})
	return res
}

func (s *Store) GetIngressRoute(id string) (*model.IngressRoute, bool) {
	var r model.IngressRoute
	var ok bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketIngressRoutes).Get([]byte(id)); raw != nil {
			if json.Unmarshal(raw, &r) == nil {
				ok = true
			}
		}
		return nil
	})
	if !ok {
		return nil, false
	}
	return &r, true
}

func (s *Store) GetIngressRouteByDomain(domain string) (*model.IngressRoute, bool) {
	var matched *model.IngressRoute
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketIngressRoutes).ForEach(func(k, v []byte) error {
			var r model.IngressRoute
			if json.Unmarshal(v, &r) == nil && r.Enabled && r.Domain == domain {
				matched = &r
			}
			return nil
		})
	})
	if matched == nil {
		return nil, false
	}
	return matched, true
}

func (s *Store) SaveIngressRoute(route *model.IngressRoute) (*model.IngressRoute, error) {
	var saved model.IngressRoute
	err := s.db.Update(func(tx *bolt.Tx) error {
		rb := tx.Bucket(bucketIngressRoutes)
		var dupErr error
		_ = rb.ForEach(func(k, v []byte) error {
			var existing model.IngressRoute
			if json.Unmarshal(v, &existing) == nil && existing.ID != route.ID && existing.Domain == route.Domain && existing.PathPrefix == route.PathPrefix {
				dupErr = fmt.Errorf("domain %q (path %q) is already routed to service %q", route.Domain, route.PathPrefix, existing.ServiceName)
			}
			return nil
		})
		if dupErr != nil {
			return dupErr
		}

		if raw := tx.Bucket(bucketServices).Get([]byte(route.ServiceID)); raw != nil {
			var svc model.Service
			if json.Unmarshal(raw, &svc) == nil {
				route.ServiceName = svc.Name
				route.WorkspaceID = svc.ProjectID
				if pRaw := tx.Bucket(bucketProjects).Get([]byte(svc.ProjectID)); pRaw != nil {
					var ws model.Project
					if json.Unmarshal(pRaw, &ws) == nil {
						route.WorkspaceName = ws.Name
					}
				}
				if route.TargetPort == 0 && len(svc.Ports) > 0 {
					route.TargetPort = svc.Ports[0].ContainerPort
				}
			}
		}
		if route.TargetPort == 0 {
			route.TargetPort = 80
		}
		if route.TLSMode == "" {
			route.TLSMode = model.TLSNone
		}
		route.UpdatedAt = time.Now().UTC()
		if route.CreatedAt.IsZero() {
			route.CreatedAt = route.UpdatedAt
		}
		saved = *route
		return putJSON(rb, []byte(route.ID), route)
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func (s *Store) DeleteIngressRoute(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		rb := tx.Bucket(bucketIngressRoutes)
		if rb.Get([]byte(id)) == nil {
			return fmt.Errorf("ingress route %s not found", id)
		}
		return rb.Delete([]byte(id))
	})
}

func (s *Store) DeleteIngressRoutesByService(serviceID string) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		rb := tx.Bucket(bucketIngressRoutes)
		var delKeys [][]byte
		_ = rb.ForEach(func(k, v []byte) error {
			var r model.IngressRoute
			if json.Unmarshal(v, &r) == nil && r.ServiceID == serviceID {
				delKeys = append(delKeys, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range delKeys {
			_ = rb.Delete(k)
		}
		return nil
	})
}

// --- Nodes & Per-Workspace Subnet IPAM ---

func (s *Store) RegisterNode(n *model.Node) (*model.Node, error) {
	var result *model.Node
	err := s.db.Update(func(tx *bolt.Tx) error {
		nb := tx.Bucket(bucketNodes)
		if raw := nb.Get([]byte(n.ID)); raw != nil {
			var existing model.Node
			if err := json.Unmarshal(raw, &existing); err == nil {
				existing.Hostname = n.Hostname
				existing.UnderlayIP = n.UnderlayIP
				existing.WorkerGRPCAddr = n.WorkerGRPCAddr
				if n.VtepMAC != "" {
					existing.VtepMAC = n.VtepMAC
				}
				existing.RuntimeDriver = n.RuntimeDriver
				existing.VXLANDriver = n.VXLANDriver
				existing.BuilderDriver = n.BuilderDriver
				existing.Resources = n.Resources
				existing.Labels = n.Labels
				existing.Status = model.NodeOnline
				existing.LastHeartbeat = time.Now().UTC()
				if err := putJSON(nb, []byte(existing.ID), &existing); err != nil {
					return err
				}
				result = enrichNodeSubnetsTx(tx, &existing)
				return nil
			}
		}

		octet, subnet, gw, err := allocateNodeSubnetTx(tx)
		if err != nil {
			return err
		}
		if n.VtepMAC == "" {
			n.VtepMAC = fmt.Sprintf("02:42:ac:f0:%02x:01", octet)
		}
		n.SubnetOctet = octet
		n.SubnetCIDR = subnet
		n.GatewayIP = gw
		n.Status = model.NodeOnline
		now := time.Now().UTC()
		n.JoinedAt = now
		n.LastHeartbeat = now
		if n.Role == "" {
			n.Role = "worker"
		}
		if err := putJSON(nb, []byte(n.ID), n); err != nil {
			return err
		}
		result = enrichNodeSubnetsTx(tx, n)
		return nil
	})
	return result, err
}

func enrichNodeSubnetsTx(tx *bolt.Tx, n *model.Node) *model.Node {
	cp := *n
	cp.WorkspaceSubnets = make(map[string]string)
	_ = tx.Bucket(bucketProjects).ForEach(func(k, v []byte) error {
		var ws model.Project
		if json.Unmarshal(v, &ws) == nil {
			if sub, _, err := ComputeNodeWorkspaceSubnet(&ws, n.SubnetOctet); err == nil {
				cp.WorkspaceSubnets[ws.ID] = sub
			}
		}
		return nil
	})
	return &cp
}

func allocateNodeSubnetTx(tx *bolt.Tx) (int, string, string, error) {
	cfg := getClusterConfigTx(tx)
	baseIP, _, err := net.ParseCIDR(cfg.ClusterCIDR)
	if err != nil {
		baseIP = net.ParseIP("10.240.0.0")
	}
	ip4 := baseIP.To4()
	if ip4 == nil {
		return 0, "", "", errors.New("cluster CIDR must be IPv4")
	}
	used := make(map[int]bool)
	_ = tx.Bucket(bucketNodes).ForEach(func(k, v []byte) error {
		var node model.Node
		if json.Unmarshal(v, &node) == nil {
			used[node.SubnetOctet] = true
		}
		return nil
	})
	for octet := 1; octet <= 254; octet++ {
		if !used[octet] {
			subnet := fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], octet)
			gw := fmt.Sprintf("%d.%d.%d.1", ip4[0], ip4[1], octet)
			return octet, subnet, gw, nil
		}
	}
	return 0, "", "", errors.New("no available /24 subnets in cluster CIDR")
}

// AllocateOverlayIP allocates an unused container overlay IP within the workspace's /24 subnet on nodeID.
func (s *Store) AllocateOverlayIP(workspaceID, nodeID, replicaID string) (string, string, string, uint32, error) {
	var overlayIP, subnet, gw string
	var vni uint32

	err := s.db.Update(func(tx *bolt.Tx) error {
		nRaw := tx.Bucket(bucketNodes).Get([]byte(nodeID))
		if nRaw == nil {
			return fmt.Errorf("node %s not found", nodeID)
		}
		var node model.Node
		if err := json.Unmarshal(nRaw, &node); err != nil {
			return err
		}

		pb := tx.Bucket(bucketProjects)
		pRaw := pb.Get([]byte(workspaceID))
		if pRaw == nil {
			pRaw = pb.Get([]byte("proj-default"))
		}
		if pRaw == nil {
			return fmt.Errorf("workspace %s not found", workspaceID)
		}
		var ws model.Project
		if err := json.Unmarshal(pRaw, &ws); err != nil {
			return err
		}

		var err error
		subnet, gw, err = ComputeNodeWorkspaceSubnet(&ws, node.SubnetOctet)
		if err != nil {
			return err
		}
		baseIP, _, err := net.ParseCIDR(subnet)
		if err != nil {
			return err
		}
		ip4 := baseIP.To4()
		ab := tx.Bucket(bucketAllocatedIPs)
		for host := 2; host <= 254; host++ {
			candidate := fmt.Sprintf("%d.%d.%d.%d", ip4[0], ip4[1], ip4[2], host)
			allocKey := []byte(ws.ID + ":" + candidate)
			if ab.Get(allocKey) == nil && ab.Get([]byte(candidate)) == nil {
				if err := ab.Put(allocKey, []byte(replicaID)); err != nil {
					return err
				}
				overlayIP = candidate
				vni = ws.VNI
				return nil
			}
		}
		return fmt.Errorf("no free overlay IPs in workspace %s subnet %s", ws.Name, subnet)
	})
	return overlayIP, subnet, gw, vni, err
}

func (s *Store) ReleaseOverlayIP(workspaceID, ip string) {
	if ip == "" {
		return
	}
	_ = s.db.Update(func(tx *bolt.Tx) error {
		ab := tx.Bucket(bucketAllocatedIPs)
		_ = ab.Delete([]byte(workspaceID + ":" + ip))
		_ = ab.Delete([]byte(ip))
		return nil
	})
}

func (s *Store) UpdateHeartbeat(nodeID string, res model.NodeResources, fdbCount, vethCount int32) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		nb := tx.Bucket(bucketNodes)
		raw := nb.Get([]byte(nodeID))
		if raw == nil {
			return fmt.Errorf("node %s not registered", nodeID)
		}
		var n model.Node
		if err := json.Unmarshal(raw, &n); err != nil {
			return err
		}
		n.Resources = res
		n.VXLANFDBEntries = fdbCount
		n.VXLANVethCount = vethCount
		n.Status = model.NodeOnline
		n.LastHeartbeat = time.Now().UTC()
		return putJSON(nb, []byte(nodeID), &n)
	})
}

func (s *Store) MarkStaleNodesOffline(timeout time.Duration) []string {
	var offline []string
	cutoff := time.Now().UTC().Add(-timeout)
	_ = s.db.Update(func(tx *bolt.Tx) error {
		nb := tx.Bucket(bucketNodes)
		var updated []*model.Node
		_ = nb.ForEach(func(k, v []byte) error {
			var n model.Node
			if json.Unmarshal(v, &n) == nil {
				if n.Role == "worker" && n.Status == model.NodeOnline && n.LastHeartbeat.Before(cutoff) {
					n.Status = model.NodeOffline
					updated = append(updated, &n)
					offline = append(offline, n.ID)
				}
			}
			return nil
		})
		for _, n := range updated {
			_ = putJSON(nb, []byte(n.ID), n)
		}
		return nil
	})
	return offline
}

func (s *Store) GetNode(id string) (*model.Node, bool) {
	var out *model.Node
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketNodes).Get([]byte(id)); raw != nil {
			var n model.Node
			if json.Unmarshal(raw, &n) == nil {
				out = enrichNodeSubnetsTx(tx, &n)
			}
		}
		return nil
	})
	if out == nil {
		return nil, false
	}
	return out, true
}

func (s *Store) ListNodes() []*model.Node {
	res := make([]*model.Node, 0)
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketNodes).ForEach(func(k, v []byte) error {
			var n model.Node
			if json.Unmarshal(v, &n) == nil {
				res = append(res, enrichNodeSubnetsTx(tx, &n))
			}
			return nil
		})
	})
	sort.Slice(res, func(i, j int) bool {
		if res[i].Role != res[j].Role {
			return res[i].Role == "master"
		}
		return res[i].JoinedAt.Before(res[j].JoinedAt)
	})
	return res
}

func (s *Store) DeleteNode(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		nb := tx.Bucket(bucketNodes)
		if nb.Get([]byte(id)) == nil {
			return fmt.Errorf("node %s not found", id)
		}
		return nb.Delete([]byte(id))
	})
}

// --- Projects / Workspaces ---

func (s *Store) ListProjects() []*model.Project {
	res := make([]*model.Project, 0)
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketProjects).ForEach(func(k, v []byte) error {
			var p model.Project
			if json.Unmarshal(v, &p) == nil {
				res = append(res, &p)
			}
			return nil
		})
	})
	sort.Slice(res, func(i, j int) bool {
		if res[i].VNI != res[j].VNI {
			return res[i].VNI < res[j].VNI
		}
		return res[i].CreatedAt.Before(res[j].CreatedAt)
	})
	return res
}

func (s *Store) GetProject(id string) (*model.Project, bool) {
	var p model.Project
	var ok bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketProjects).Get([]byte(id)); raw != nil {
			if json.Unmarshal(raw, &p) == nil {
				ok = true
			}
		}
		return nil
	})
	if !ok {
		return nil, false
	}
	return &p, true
}

func (s *Store) CreateProject(p *model.Project) (*model.Project, error) {
	var saved model.Project
	err := s.db.Update(func(tx *bolt.Tx) error {
		pb := tx.Bucket(bucketProjects)
		if p.VNI == 0 {
			p.VNI = nextAvailableVNITx(tx)
		} else {
			var conflict error
			_ = pb.ForEach(func(k, v []byte) error {
				var ex model.Project
				if json.Unmarshal(v, &ex) == nil && ex.VNI == p.VNI {
					conflict = fmt.Errorf("VXLAN VNI %d is already assigned to workspace %q", p.VNI, ex.Name)
				}
				return nil
			})
			if conflict != nil {
				return conflict
			}
		}

		if p.NetworkCIDR == "" {
			p.NetworkCIDR = nextAvailableWorkspaceCIDRTx(tx)
		} else {
			ip, ipNet, err := net.ParseCIDR(p.NetworkCIDR)
			if err != nil || ip.To4() == nil {
				return fmt.Errorf("invalid IPv4 network CIDR %q (expected e.g. 10.241.0.0/16)", p.NetworkCIDR)
			}
			ones, _ := ipNet.Mask.Size()
			if ones > 16 {
				return fmt.Errorf("workspace network CIDR %q must be /16 or wider so each node gets a /24 subnet", p.NetworkCIDR)
			}
			p.NetworkCIDR = ipNet.String()
			var conflict error
			_ = pb.ForEach(func(k, v []byte) error {
				var ex model.Project
				if json.Unmarshal(v, &ex) == nil && ex.NetworkCIDR == p.NetworkCIDR {
					conflict = fmt.Errorf("network CIDR %s is already assigned to workspace %q", p.NetworkCIDR, ex.Name)
				}
				return nil
			})
			if conflict != nil {
				return conflict
			}
		}

		if p.BridgeName == "" {
			p.BridgeName = fmt.Sprintf("vxpbr%d", p.VNI)
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = time.Now().UTC()
		}
		saved = *p
		return putJSON(pb, []byte(p.ID), p)
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func (s *Store) DeleteProject(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if id == "proj-default" {
			return errors.New("cannot delete the default Production workspace")
		}
		pb := tx.Bucket(bucketProjects)
		if pb.Get([]byte(id)) == nil {
			return fmt.Errorf("workspace %s not found", id)
		}
		var inUseErr error
		_ = tx.Bucket(bucketServices).ForEach(func(k, v []byte) error {
			var svc model.Service
			if json.Unmarshal(v, &svc) == nil && svc.ProjectID == id {
				inUseErr = fmt.Errorf("workspace still has active service %q; delete its services first", svc.Name)
			}
			return nil
		})
		if inUseErr != nil {
			return inUseErr
		}
		return pb.Delete([]byte(id))
	})
}

// --- Services ---

func (s *Store) SaveService(svc *model.Service) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketProjects).Get([]byte(svc.ProjectID)); raw != nil {
			var ws model.Project
			if json.Unmarshal(raw, &ws) == nil {
				svc.WorkspaceVNI = ws.VNI
				svc.WorkspaceCIDR = ws.NetworkCIDR
			}
		}
		svc.UpdatedAt = time.Now().UTC()
		return putJSON(tx.Bucket(bucketServices), []byte(svc.ID), svc)
	})
}

func (s *Store) GetService(id string) (*model.Service, bool) {
	var svc model.Service
	var ok bool
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketServices).Get([]byte(id)); raw != nil {
			if json.Unmarshal(raw, &svc) == nil {
				ok = true
			}
		}
		return nil
	})
	if !ok {
		return nil, false
	}
	return &svc, true
}

func (s *Store) GetServiceByName(name string) (*model.Service, bool) {
	var matched *model.Service
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketServices).ForEach(func(k, v []byte) error {
			var svc model.Service
			if json.Unmarshal(v, &svc) == nil && (svc.Name == name || svc.Domain == name) {
				matched = &svc
			}
			return nil
		})
	})
	if matched == nil {
		return nil, false
	}
	return matched, true
}

func (s *Store) ListServices() []*model.Service {
	res := make([]*model.Service, 0)
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketServices).ForEach(func(k, v []byte) error {
			var svc model.Service
			if json.Unmarshal(v, &svc) == nil {
				res = append(res, &svc)
			}
			return nil
		})
	})
	sort.Slice(res, func(i, j int) bool {
		return res[i].CreatedAt.After(res[j].CreatedAt)
	})
	return res
}

func (s *Store) DeleteService(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketServices)
		raw := sb.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("service %s not found", id)
		}
		var svc model.Service
		if json.Unmarshal(raw, &svc) == nil {
			ab := tx.Bucket(bucketAllocatedIPs)
			for _, inst := range svc.Instances {
				_ = ab.Delete([]byte(svc.ProjectID + ":" + inst.OverlayIP))
				_ = ab.Delete([]byte(inst.OverlayIP))
			}
		}
		return sb.Delete([]byte(id))
	})
}

func (s *Store) UpdateServiceReplica(serviceID string, replica *model.Replica) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketServices)
		raw := sb.Get([]byte(serviceID))
		if raw == nil {
			return nil
		}
		var svc model.Service
		if err := json.Unmarshal(raw, &svc); err != nil {
			return err
		}
		if replica.WorkspaceID == "" {
			replica.WorkspaceID = svc.ProjectID
		}
		if replica.VNI == 0 {
			replica.VNI = svc.WorkspaceVNI
		}
		found := false
		for i, inst := range svc.Instances {
			if inst.ID == replica.ID {
				svc.Instances[i] = replica
				found = true
				break
			}
		}
		if !found {
			svc.Instances = append(svc.Instances, replica)
		}
		recomputeServiceStatusLocked(&svc)
		return putJSON(sb, []byte(serviceID), &svc)
	})
}

func (s *Store) RemoveServiceReplica(serviceID, replicaID string) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket(bucketServices)
		raw := sb.Get([]byte(serviceID))
		if raw == nil {
			return nil
		}
		var svc model.Service
		if err := json.Unmarshal(raw, &svc); err != nil {
			return err
		}
		ab := tx.Bucket(bucketAllocatedIPs)
		next := make([]*model.Replica, 0, len(svc.Instances))
		for _, inst := range svc.Instances {
			if inst.ID == replicaID {
				_ = ab.Delete([]byte(svc.ProjectID + ":" + inst.OverlayIP))
				_ = ab.Delete([]byte(inst.OverlayIP))
				continue
			}
			next = append(next, inst)
		}
		svc.Instances = next
		recomputeServiceStatusLocked(&svc)
		return putJSON(sb, []byte(serviceID), &svc)
	})
}

func recomputeServiceStatusLocked(svc *model.Service) {
	if svc.Status == model.StatusBuilding {
		return
	}
	if len(svc.Instances) == 0 {
		if svc.Replicas == 0 {
			svc.Status = model.StatusStopped
		}
		return
	}
	running := 0
	failed := 0
	deploying := 0
	for _, inst := range svc.Instances {
		switch inst.Status {
		case "running":
			running++
		case "failed":
			failed++
		case "pulling", "starting", "building":
			deploying++
		}
	}
	switch {
	case running >= svc.Replicas && svc.Replicas > 0:
		svc.Status = model.StatusRunning
	case deploying > 0:
		svc.Status = model.StatusDeploying
	case running > 0:
		svc.Status = model.StatusDegraded
	case failed > 0:
		svc.Status = model.StatusFailed
	default:
		svc.Status = model.StatusStopped
	}
}

// --- Deployments ---

func (s *Store) AddDeployment(d *model.Deployment) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		db := tx.Bucket(bucketDeployments)
		var list []*model.Deployment
		if raw := db.Get(keyDeploymentsList); raw != nil {
			_ = json.Unmarshal(raw, &list)
		}
		list = append([]*model.Deployment{d}, list...)
		if len(list) > maxDeployments {
			list = list[:maxDeployments]
		}
		return putJSON(db, keyDeploymentsList, list)
	})
}

func (s *Store) UpdateDeployment(id string, fn func(d *model.Deployment)) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		db := tx.Bucket(bucketDeployments)
		var list []*model.Deployment
		if raw := db.Get(keyDeploymentsList); raw != nil {
			_ = json.Unmarshal(raw, &list)
		}
		for _, d := range list {
			if d.ID == id {
				fn(d)
				return putJSON(db, keyDeploymentsList, list)
			}
		}
		return nil
	})
}

func (s *Store) ListDeployments(serviceID string) []*model.Deployment {
	res := make([]*model.Deployment, 0)
	_ = s.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(bucketDeployments).Get(keyDeploymentsList); raw != nil {
			var list []*model.Deployment
			if json.Unmarshal(raw, &list) == nil {
				for _, d := range list {
					if serviceID == "" || d.ServiceID == serviceID {
						cp := *d
						res = append(res, &cp)
					}
				}
			}
		}
		return nil
	})
	return res
}

// --- Live Logs & SSE Pub/Sub ---

func (s *Store) AppendLog(entry model.LogEntry) {
	if entry.TimestampMs == 0 {
		entry.TimestampMs = time.Now().UnixMilli()
	}
	s.logsMu.Lock()
	keys := []string{entry.TargetID}
	if entry.ServiceID != "" && entry.ServiceID != entry.TargetID {
		keys = append(keys, entry.ServiceID)
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		buf := append(s.logs[k], entry)
		if len(buf) > maxLogsPerTarget {
			buf = buf[len(buf)-maxLogsPerTarget:]
		}
		s.logs[k] = buf
		for ch := range s.logSubs[k] {
			select {
			case ch <- entry:
			default:
			}
		}
	}
	s.logsMu.Unlock()
}

func (s *Store) GetLogs(targetID string, limit int) []model.LogEntry {
	s.logsMu.RLock()
	defer s.logsMu.RUnlock()
	entries := s.logs[targetID]
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	out := make([]model.LogEntry, len(entries))
	copy(out, entries)
	return out
}

func (s *Store) SubscribeLogs(targetID string) (chan model.LogEntry, func()) {
	ch := make(chan model.LogEntry, 128)
	s.logsMu.Lock()
	if s.logSubs[targetID] == nil {
		s.logSubs[targetID] = make(map[chan model.LogEntry]struct{})
	}
	s.logSubs[targetID][ch] = struct{}{}
	s.logsMu.Unlock()

	cancel := func() {
		s.logsMu.Lock()
		delete(s.logSubs[targetID], ch)
		close(ch)
		s.logsMu.Unlock()
	}
	return ch, cancel
}
