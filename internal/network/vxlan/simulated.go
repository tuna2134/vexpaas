package vxlan

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"

	"github.com/vexpaas/vexpaas/internal/model"
)

// SimulatedManager maintains an in-memory model of the VXLAN data plane (bridge, VTEP,
// FDB table, L3 routes, and container veth/netns mappings) for non-root or multi-worker
// single-host development environments.
type SimulatedManager struct {
	mu        sync.RWMutex
	cfg       Config
	vxlanName string
	peers     map[string]Peer
	veths     map[string]*ContainerEndpoint
}

func NewSimulatedManager() *SimulatedManager {
	return &SimulatedManager{
		peers: make(map[string]Peer),
		veths: make(map[string]*ContainerEndpoint),
	}
}

func (m *SimulatedManager) Driver() string { return "simulated" }

func (m *SimulatedManager) Init(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.BridgeName == "" {
		cfg.BridgeName = "vexpaas0"
	}
	if cfg.VNI == 0 {
		cfg.VNI = 4200
	}
	if cfg.UDPPort == 0 {
		cfg.UDPPort = 4789
	}
	if cfg.MTU == 0 {
		cfg.MTU = 1450
	}
	if cfg.NetnsBaseDir == "" {
		cfg.NetnsBaseDir = "/var/run/netns"
	}
	if cfg.VtepMAC == "" {
		cfg.VtepMAC = GenerateVtepMAC(cfg.NodeID)
	}
	m.cfg = cfg
	m.vxlanName = fmt.Sprintf("vxlan.%d", cfg.VNI)
	return nil
}

func (m *SimulatedManager) SyncPeers(peers []Peer) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	next := make(map[string]Peer, len(peers))
	for _, p := range peers {
		if p.NodeID == m.cfg.NodeID {
			continue
		}
		next[p.NodeID] = p
	}
	m.peers = next
	return nil
}

func (m *SimulatedManager) AttachContainer(replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	short := ShortID(replicaID)
	ep := &ContainerEndpoint{
		ReplicaID:     replicaID,
		OverlayIP:     overlayIP,
		SubnetCIDR:    subnetCIDR,
		GatewayIP:     gatewayIP,
		HostVeth:      "vxp" + short,
		ContainerVeth: "eth0",
		MACAddress:    GenerateContainerMAC(replicaID),
		NetnsPath:     filepath.Join(m.cfg.NetnsBaseDir, "vxp-"+short),
	}
	m.veths[replicaID] = ep
	return ep, nil
}

func (m *SimulatedManager) DetachContainer(replicaID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.veths, replicaID)
	return nil
}

func (m *SimulatedManager) Inspect() *model.VXLANInspection {
	m.mu.RLock()
	defer m.mu.RUnlock()

	insp := &model.VXLANInspection{
		NodeID:         m.cfg.NodeID,
		Driver:         m.Driver(),
		BridgeName:     m.cfg.BridgeName,
		VXLANInterface: m.vxlanName,
		VNI:            m.cfg.VNI,
		UDPPort:        m.cfg.UDPPort,
		UnderlayIP:     m.cfg.UnderlayIP,
		VtepMAC:        m.cfg.VtepMAC,
		SubnetCIDR:     m.cfg.SubnetCIDR,
		GatewayIP:      m.cfg.GatewayIP,
		MTU:            m.cfg.MTU,
		FDBEntries:     make([]model.VXLANFDBEntry, 0, len(m.peers)),
		Routes:         make([]model.VXLANRouteEntry, 0, len(m.peers)+1),
		VethPairs:      make([]model.VXLANVethEntry, 0, len(m.veths)),
	}

	insp.Routes = append(insp.Routes, model.VXLANRouteEntry{
		DestinationCIDR: m.cfg.SubnetCIDR,
		Gateway:         "direct",
		InterfaceName:   m.cfg.BridgeName,
		Protocol:        "kernel",
	})

	peerList := make([]Peer, 0, len(m.peers))
	for _, p := range m.peers {
		peerList = append(peerList, p)
	}
	sort.Slice(peerList, func(i, j int) bool { return peerList[i].NodeID < peerList[j].NodeID })

	for _, p := range peerList {
		insp.FDBEntries = append(insp.FDBEntries, model.VXLANFDBEntry{
			MACAddress:    p.VtepMAC,
			DstUnderlayIP: p.UnderlayIP,
			PeerNodeID:    p.NodeID,
			PeerSubnet:    p.SubnetCIDR,
		})
		insp.Routes = append(insp.Routes, model.VXLANRouteEntry{
			DestinationCIDR: p.SubnetCIDR,
			Gateway:         p.GatewayIP,
			InterfaceName:   m.vxlanName,
			Protocol:        "vxlan-static",
		})
	}

	for _, v := range m.veths {
		insp.VethPairs = append(insp.VethPairs, model.VXLANVethEntry{
			HostVeth:      v.HostVeth,
			ContainerVeth: v.ContainerVeth,
			ReplicaID:     v.ReplicaID,
			OverlayIP:     v.OverlayIP,
			MACAddress:    v.MACAddress,
			NetnsPath:     v.NetnsPath,
		})
	}
	return insp
}

func (m *SimulatedManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.veths = make(map[string]*ContainerEndpoint)
	return nil
}
