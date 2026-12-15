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
	"sync"
	"time"

	"github.com/vexpaas/vexpaas/internal/model"
)

const (
	maxLogsPerTarget = 1000
	maxDeployments   = 200
)

type persistedState struct {
	Cluster     model.ClusterConfig       `json:"cluster"`
	Nodes       map[string]*model.Node    `json:"nodes"`
	Projects    map[string]*model.Project `json:"projects"`
	Services    map[string]*model.Service `json:"services"`
	Deployments []*model.Deployment       `json:"deployments"`
	AllocatedIP map[string]string         `json:"allocated_ip"` // "<workspaceID>:<ip>" -> replica_id
}

// Store provides thread-safe persistent cluster state, per-workspace VXLAN IPAM, and log ring buffers.
type Store struct {
	mu       sync.RWMutex
	filePath string
	state    persistedState

	logsMu  sync.RWMutex
	logs    map[string][]model.LogEntry
	logSubs map[string]map[chan model.LogEntry]struct{}
}

func New(dataDir string, clusterCIDR string, vni uint32, vxlanPort int32, joinToken string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	fp := filepath.Join(dataDir, "state.json")

	s := &Store{
		filePath: fp,
		logs:     make(map[string][]model.LogEntry),
		logSubs:  make(map[string]map[chan model.LogEntry]struct{}),
		state: persistedState{
			Nodes:       make(map[string]*model.Node),
			Projects:    make(map[string]*model.Project),
			Services:    make(map[string]*model.Service),
			Deployments: make([]*model.Deployment, 0),
			AllocatedIP: make(map[string]string),
		},
	}

	if data, err := os.ReadFile(fp); err == nil {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("parse state file: %w", err)
		}
		if s.state.Nodes == nil {
			s.state.Nodes = make(map[string]*model.Node)
		}
		if s.state.Projects == nil {
			s.state.Projects = make(map[string]*model.Project)
		}
		if s.state.Services == nil {
			s.state.Services = make(map[string]*model.Service)
		}
		if s.state.AllocatedIP == nil {
			s.state.AllocatedIP = make(map[string]string)
		}
		if joinToken != "" {
			s.state.Cluster.JoinToken = joinToken
		}
		// Backfill per-workspace VNI / CIDR for migrated state files
		s.ensureProjectNetworksLocked()
		_ = s.saveLocked()
	} else {
		if joinToken == "" {
			joinToken = GenerateToken(24)
		}
		if clusterCIDR == "" {
			clusterCIDR = "10.240.0.0/16"
		}
		if vni == 0 {
			vni = 4200
		}
		if vxlanPort == 0 {
			vxlanPort = 4789
		}
		s.state.Cluster = model.ClusterConfig{
			ClusterName: "vexpaas-cluster",
			ClusterCIDR: clusterCIDR,
			VNI:         vni,
			VXLANPort:   vxlanPort,
			JoinToken:   joinToken,
			CreatedAt:   time.Now().UTC(),
		}
		defaultProj := &model.Project{
			ID:          "proj-default",
			Name:        "Production",
			Description: "Default workspace with dedicated VXLAN overlay network",
			VNI:         vni,
			NetworkCIDR: clusterCIDR,
			BridgeName:  fmt.Sprintf("vxpbr%d", vni),
			CreatedAt:   time.Now().UTC(),
		}
		s.state.Projects[defaultProj.ID] = defaultProj
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}

	return s, nil
}

func (s *Store) ensureProjectNetworksLocked() {
	if len(s.state.Projects) == 0 {
		vni := s.state.Cluster.VNI
		if vni == 0 {
			vni = 4200
		}
		cidr := s.state.Cluster.ClusterCIDR
		if cidr == "" {
			cidr = "10.240.0.0/16"
		}
		s.state.Projects["proj-default"] = &model.Project{
			ID:          "proj-default",
			Name:        "Production",
			Description: "Default workspace with dedicated VXLAN overlay network",
			VNI:         vni,
			NetworkCIDR: cidr,
			BridgeName:  fmt.Sprintf("vxpbr%d", vni),
			CreatedAt:   time.Now().UTC(),
		}
		return
	}
	for _, p := range s.state.Projects {
		if p.VNI == 0 {
			p.VNI = s.nextAvailableVNILocked()
		}
		if p.NetworkCIDR == "" {
			p.NetworkCIDR = s.nextAvailableWorkspaceCIDRLocked()
		}
		if p.BridgeName == "" {
			p.BridgeName = fmt.Sprintf("vxpbr%d", p.VNI)
		}
	}
	for _, svc := range s.state.Services {
		if p, ok := s.state.Projects[svc.ProjectID]; ok {
			svc.WorkspaceVNI = p.VNI
			svc.WorkspaceCIDR = p.NetworkCIDR
		}
	}
}

func (s *Store) nextAvailableVNILocked() uint32 {
	base := s.state.Cluster.VNI
	if base == 0 {
		base = 4200
	}
	used := make(map[uint32]bool)
	for _, p := range s.state.Projects {
		if p.VNI > 0 {
			used[p.VNI] = true
		}
	}
	for cand := base; cand < base+10000; cand++ {
		if !used[cand] {
			return cand
		}
	}
	return base + uint32(len(s.state.Projects))
}

func (s *Store) nextAvailableWorkspaceCIDRLocked() string {
	baseIP, _, err := net.ParseCIDR(s.state.Cluster.ClusterCIDR)
	if err != nil || baseIP.To4() == nil {
		baseIP = net.ParseIP("10.240.0.0")
	}
	ip4 := baseIP.To4()
	used := make(map[string]bool)
	for _, p := range s.state.Projects {
		if p.NetworkCIDR != "" {
			used[p.NetworkCIDR] = true
		}
	}
	// Allocate unique /16 blocks: 10.240.0.0/16, 10.241.0.0/16, ... 10.254.0.0/16, then 10.100..239.0.0/16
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
	return fmt.Sprintf("10.%d.0.0/16", 240+len(s.state.Projects))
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

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(&s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// --- Cluster Config ---

func (s *Store) GetClusterConfig() model.ClusterConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Cluster
}

func (s *Store) RotateJoinToken() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Cluster.JoinToken = GenerateToken(24)
	return s.state.Cluster.JoinToken, s.saveLocked()
}

func (s *Store) UpdateClusterName(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Cluster.ClusterName = name
	return s.saveLocked()
}

// --- Nodes & Per-Workspace Subnet IPAM ---

func (s *Store) RegisterNode(n *model.Node) (*model.Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.state.Nodes[n.ID]; ok {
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
		_ = s.saveLocked()
		return s.cloneNodeWithSubnetsLocked(existing), nil
	}

	octet, subnet, gw, err := s.allocateNodeSubnetLocked()
	if err != nil {
		return nil, err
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

	s.state.Nodes[n.ID] = n
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s.cloneNodeWithSubnetsLocked(n), nil
}

func (s *Store) cloneNodeWithSubnetsLocked(n *model.Node) *model.Node {
	cp := *n
	cp.WorkspaceSubnets = make(map[string]string, len(s.state.Projects))
	for _, ws := range s.state.Projects {
		if sub, _, err := ComputeNodeWorkspaceSubnet(ws, n.SubnetOctet); err == nil {
			cp.WorkspaceSubnets[ws.ID] = sub
		}
	}
	return &cp
}

func (s *Store) allocateNodeSubnetLocked() (int, string, string, error) {
	baseIP, _, err := net.ParseCIDR(s.state.Cluster.ClusterCIDR)
	if err != nil {
		baseIP = net.ParseIP("10.240.0.0")
	}
	ip4 := baseIP.To4()
	if ip4 == nil {
		return 0, "", "", errors.New("cluster CIDR must be IPv4")
	}
	used := make(map[int]bool)
	for _, node := range s.state.Nodes {
		used[node.SubnetOctet] = true
	}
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
	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.state.Nodes[nodeID]
	if !ok {
		return "", "", "", 0, fmt.Errorf("node %s not found", nodeID)
	}
	ws, ok := s.state.Projects[workspaceID]
	if !ok {
		ws = s.state.Projects["proj-default"]
	}
	if ws == nil {
		return "", "", "", 0, fmt.Errorf("workspace %s not found", workspaceID)
	}

	subnet, gw, err := ComputeNodeWorkspaceSubnet(ws, node.SubnetOctet)
	if err != nil {
		return "", "", "", 0, err
	}
	baseIP, _, err := net.ParseCIDR(subnet)
	if err != nil {
		return "", "", "", 0, err
	}
	ip4 := baseIP.To4()
	for host := 2; host <= 254; host++ {
		candidate := fmt.Sprintf("%d.%d.%d.%d", ip4[0], ip4[1], ip4[2], host)
		allocKey := ws.ID + ":" + candidate
		if _, taken := s.state.AllocatedIP[allocKey]; !taken {
			if _, legacyTaken := s.state.AllocatedIP[candidate]; !legacyTaken {
				s.state.AllocatedIP[allocKey] = replicaID
				_ = s.saveLocked()
				return candidate, subnet, gw, ws.VNI, nil
			}
		}
	}
	return "", "", "", 0, fmt.Errorf("no free overlay IPs in workspace %s subnet %s", ws.Name, subnet)
}

func (s *Store) ReleaseOverlayIP(workspaceID, ip string) {
	if ip == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.state.AllocatedIP, workspaceID+":"+ip)
	delete(s.state.AllocatedIP, ip)
	_ = s.saveLocked()
}

func (s *Store) UpdateHeartbeat(nodeID string, res model.NodeResources, fdbCount, vethCount int32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.state.Nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %s not registered", nodeID)
	}
	n.Resources = res
	n.VXLANFDBEntries = fdbCount
	n.VXLANVethCount = vethCount
	n.Status = model.NodeOnline
	n.LastHeartbeat = time.Now().UTC()
	return nil
}

func (s *Store) MarkStaleNodesOffline(timeout time.Duration) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var offline []string
	cutoff := time.Now().UTC().Add(-timeout)
	for _, n := range s.state.Nodes {
		if n.Role == "worker" && n.Status == model.NodeOnline && n.LastHeartbeat.Before(cutoff) {
			n.Status = model.NodeOffline
			offline = append(offline, n.ID)
		}
	}
	if len(offline) > 0 {
		_ = s.saveLocked()
	}
	return offline
}

func (s *Store) GetNode(id string) (*model.Node, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.state.Nodes[id]
	if !ok {
		return nil, false
	}
	return s.cloneNodeWithSubnetsLocked(n), true
}

func (s *Store) ListNodes() []*model.Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]*model.Node, 0, len(s.state.Nodes))
	for _, n := range s.state.Nodes {
		res = append(res, s.cloneNodeWithSubnetsLocked(n))
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Role != res[j].Role {
			return res[i].Role == "master"
		}
		return res[i].JoinedAt.Before(res[j].JoinedAt)
	})
	return res
}

func (s *Store) DeleteNode(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.state.Nodes[id]; !ok {
		return fmt.Errorf("node %s not found", id)
	}
	delete(s.state.Nodes, id)
	return s.saveLocked()
}

// --- Projects / Workspaces ---

func (s *Store) ListProjects() []*model.Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]*model.Project, 0, len(s.state.Projects))
	for _, p := range s.state.Projects {
		cp := *p
		res = append(res, &cp)
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].VNI != res[j].VNI {
			return res[i].VNI < res[j].VNI
		}
		return res[i].CreatedAt.Before(res[j].CreatedAt)
	})
	return res
}

func (s *Store) GetProject(id string) (*model.Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.state.Projects[id]
	if !ok {
		return nil, false
	}
	cp := *p
	return &cp, true
}

func (s *Store) CreateProject(p *model.Project) (*model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if p.VNI == 0 {
		p.VNI = s.nextAvailableVNILocked()
	} else {
		for _, existing := range s.state.Projects {
			if existing.VNI == p.VNI {
				return nil, fmt.Errorf("VXLAN VNI %d is already assigned to workspace %q", p.VNI, existing.Name)
			}
		}
	}

	if p.NetworkCIDR == "" {
		p.NetworkCIDR = s.nextAvailableWorkspaceCIDRLocked()
	} else {
		ip, ipNet, err := net.ParseCIDR(p.NetworkCIDR)
		if err != nil || ip.To4() == nil {
			return nil, fmt.Errorf("invalid IPv4 network CIDR %q (expected e.g. 10.241.0.0/16)", p.NetworkCIDR)
		}
		ones, _ := ipNet.Mask.Size()
		if ones > 16 {
			return nil, fmt.Errorf("workspace network CIDR %q must be /16 or wider so each node gets a /24 subnet", p.NetworkCIDR)
		}
		p.NetworkCIDR = ipNet.String()
		for _, existing := range s.state.Projects {
			if existing.NetworkCIDR == p.NetworkCIDR {
				return nil, fmt.Errorf("network CIDR %s is already assigned to workspace %q", p.NetworkCIDR, existing.Name)
			}
		}
	}

	if p.BridgeName == "" {
		p.BridgeName = fmt.Sprintf("vxpbr%d", p.VNI)
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}

	s.state.Projects[p.ID] = p
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	cp := *p
	return &cp, nil
}

func (s *Store) DeleteProject(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "proj-default" {
		return errors.New("cannot delete the default Production workspace")
	}
	if _, ok := s.state.Projects[id]; !ok {
		return fmt.Errorf("workspace %s not found", id)
	}
	for _, svc := range s.state.Services {
		if svc.ProjectID == id {
			return fmt.Errorf("workspace still has active service %q; delete its services first", svc.Name)
		}
	}
	delete(s.state.Projects, id)
	return s.saveLocked()
}

// --- Services ---

func (s *Store) SaveService(svc *model.Service) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ws, ok := s.state.Projects[svc.ProjectID]; ok {
		svc.WorkspaceVNI = ws.VNI
		svc.WorkspaceCIDR = ws.NetworkCIDR
	}
	svc.UpdatedAt = time.Now().UTC()
	s.state.Services[svc.ID] = svc
	return s.saveLocked()
}

func (s *Store) GetService(id string) (*model.Service, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	svc, ok := s.state.Services[id]
	if !ok {
		return nil, false
	}
	return cloneService(svc), true
}

func (s *Store) GetServiceByName(name string) (*model.Service, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, svc := range s.state.Services {
		if svc.Name == name || svc.Domain == name {
			return cloneService(svc), true
		}
	}
	return nil, false
}

func (s *Store) ListServices() []*model.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]*model.Service, 0, len(s.state.Services))
	for _, svc := range s.state.Services {
		res = append(res, cloneService(svc))
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].CreatedAt.After(res[j].CreatedAt)
	})
	return res
}

func (s *Store) DeleteService(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if svc, ok := s.state.Services[id]; ok {
		for _, inst := range svc.Instances {
			delete(s.state.AllocatedIP, svc.ProjectID+":"+inst.OverlayIP)
			delete(s.state.AllocatedIP, inst.OverlayIP)
		}
		delete(s.state.Services, id)
		return s.saveLocked()
	}
	return fmt.Errorf("service %s not found", id)
}

func (s *Store) UpdateServiceReplica(serviceID string, replica *model.Replica) {
	s.mu.Lock()
	defer s.mu.Unlock()
	svc, ok := s.state.Services[serviceID]
	if !ok {
		return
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
	recomputeServiceStatusLocked(svc)
	_ = s.saveLocked()
}

func (s *Store) RemoveServiceReplica(serviceID, replicaID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	svc, ok := s.state.Services[serviceID]
	if !ok {
		return
	}
	next := make([]*model.Replica, 0, len(svc.Instances))
	for _, inst := range svc.Instances {
		if inst.ID == replicaID {
			delete(s.state.AllocatedIP, svc.ProjectID+":"+inst.OverlayIP)
			delete(s.state.AllocatedIP, inst.OverlayIP)
			continue
		}
		next = append(next, inst)
	}
	svc.Instances = next
	recomputeServiceStatusLocked(svc)
	_ = s.saveLocked()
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

func cloneService(svc *model.Service) *model.Service {
	data, _ := json.Marshal(svc)
	var cp model.Service
	_ = json.Unmarshal(data, &cp)
	return &cp
}

// --- Deployments ---

func (s *Store) AddDeployment(d *model.Deployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Deployments = append([]*model.Deployment{d}, s.state.Deployments...)
	if len(s.state.Deployments) > maxDeployments {
		s.state.Deployments = s.state.Deployments[:maxDeployments]
	}
	return s.saveLocked()
}

func (s *Store) UpdateDeployment(id string, fn func(d *model.Deployment)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.state.Deployments {
		if d.ID == id {
			fn(d)
			_ = s.saveLocked()
			return
		}
	}
}

func (s *Store) ListDeployments(serviceID string) []*model.Deployment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := make([]*model.Deployment, 0)
	for _, d := range s.state.Deployments {
		if serviceID == "" || d.ServiceID == serviceID {
			cp := *d
			res = append(res, &cp)
		}
	}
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
