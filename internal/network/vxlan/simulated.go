package vxlan

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"

	"github.com/vexpaas/vexpaas/internal/model"
)

type simWorkspacePlane struct {
	spec      WorkspaceSpec
	vxlanName string
	peers     map[string]Peer
}

// SimulatedManager models per-workspace isolated VXLAN overlays (bridge, VXLAN VNI device,
// FDB table, L3 routes, and container veth/netns mappings) in memory for dev/non-root clusters.
type SimulatedManager struct {
	mu         sync.RWMutex
	cfg        Config
	workspaces map[string]*simWorkspacePlane
	veths      map[string]*ContainerEndpoint
}

func NewSimulatedManager() *SimulatedManager {
	return &SimulatedManager{
		workspaces: make(map[string]*simWorkspacePlane),
		veths:      make(map[string]*ContainerEndpoint),
	}
}

func (m *SimulatedManager) Driver() string { return "simulated" }

func (m *SimulatedManager) Init(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.MTU == 0 {
		cfg.MTU = 1450
	}
	if cfg.NetnsBaseDir == "" {
		cfg.NetnsBaseDir = "/var/run/netns"
	}
	m.cfg = cfg
	return nil
}

func (m *SimulatedManager) SyncWorkspaces(workspaces []WorkspaceSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	next := make(map[string]*simWorkspacePlane, len(workspaces))
	for _, ws := range workspaces {
		if ws.BridgeName == "" {
			ws.BridgeName = fmt.Sprintf("vxpbr%d", ws.VNI)
		}
		if ws.UDPPort == 0 {
			ws.UDPPort = 4789
		}
		if ws.VtepMAC == "" {
			ws.VtepMAC = GenerateWorkspaceVtepMAC(m.cfg.NodeID, ws.VNI)
		}
		peers := make(map[string]Peer, len(ws.Peers))
		for _, p := range ws.Peers {
			if p.NodeID == m.cfg.NodeID {
				continue
			}
			peers[p.NodeID] = p
		}
		next[ws.WorkspaceID] = &simWorkspacePlane{
			spec:      ws,
			vxlanName: fmt.Sprintf("vxlan.%d", ws.VNI),
			peers:     peers,
		}
	}
	m.workspaces = next
	return nil
}

func (m *SimulatedManager) AttachContainer(workspaceID, replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	plane, ok := m.workspaces[workspaceID]
	if !ok {
		for _, p := range m.workspaces {
			plane = p
			workspaceID = p.spec.WorkspaceID
			break
		}
	}
	var vni uint32
	if plane != nil {
		vni = plane.spec.VNI
	}

	short := ShortID(replicaID)
	ep := &ContainerEndpoint{
		WorkspaceID:   workspaceID,
		VNI:           vni,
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
		NodeID:     m.cfg.NodeID,
		Driver:     m.Driver(),
		UnderlayIP: m.cfg.UnderlayIP,
		MTU:        m.cfg.MTU,
		FDBEntries: make([]model.VXLANFDBEntry, 0),
		Routes:     make([]model.VXLANRouteEntry, 0),
		VethPairs:  make([]model.VXLANVethEntry, 0, len(m.veths)),
		Workspaces: make([]model.WorkspaceVXLANState, 0, len(m.workspaces)),
	}

	planes := make([]*simWorkspacePlane, 0, len(m.workspaces))
	for _, p := range m.workspaces {
		planes = append(planes, p)
	}
	sort.Slice(planes, func(i, j int) bool { return planes[i].spec.VNI < planes[j].spec.VNI })

	for idx, plane := range planes {
		wsState := model.WorkspaceVXLANState{
			WorkspaceID:    plane.spec.WorkspaceID,
			WorkspaceName:  plane.spec.WorkspaceName,
			BridgeName:     plane.spec.BridgeName,
			VXLANInterface: plane.vxlanName,
			VNI:            plane.spec.VNI,
			UDPPort:        plane.spec.UDPPort,
			VtepMAC:        plane.spec.VtepMAC,
			NetworkCIDR:    plane.spec.NetworkCIDR,
			SubnetCIDR:     plane.spec.SubnetCIDR,
			GatewayIP:      plane.spec.GatewayIP,
			MTU:            m.cfg.MTU,
			FDBEntries:     make([]model.VXLANFDBEntry, 0, len(plane.peers)),
			Routes:         make([]model.VXLANRouteEntry, 0, len(plane.peers)+1),
			VethPairs:      make([]model.VXLANVethEntry, 0),
		}

		localRoute := model.VXLANRouteEntry{
			DestinationCIDR: plane.spec.SubnetCIDR,
			Gateway:         "direct",
			InterfaceName:   plane.spec.BridgeName,
			Protocol:        "kernel",
		}
		wsState.Routes = append(wsState.Routes, localRoute)
		insp.Routes = append(insp.Routes, localRoute)

		peerList := make([]Peer, 0, len(plane.peers))
		for _, p := range plane.peers {
			peerList = append(peerList, p)
		}
		sort.Slice(peerList, func(i, j int) bool { return peerList[i].NodeID < peerList[j].NodeID })

		for _, p := range peerList {
			fdb := model.VXLANFDBEntry{
				MACAddress:    p.VtepMAC,
				DstUnderlayIP: p.UnderlayIP,
				PeerNodeID:    p.NodeID,
				PeerSubnet:    p.SubnetCIDR,
			}
			rt := model.VXLANRouteEntry{
				DestinationCIDR: p.SubnetCIDR,
				Gateway:         p.GatewayIP,
				InterfaceName:   plane.vxlanName,
				Protocol:        "vxlan-static",
			}
			wsState.FDBEntries = append(wsState.FDBEntries, fdb)
			wsState.Routes = append(wsState.Routes, rt)
			insp.FDBEntries = append(insp.FDBEntries, fdb)
			insp.Routes = append(insp.Routes, rt)
		}

		for _, v := range m.veths {
			if v.WorkspaceID == plane.spec.WorkspaceID {
				ve := model.VXLANVethEntry{
					HostVeth:      v.HostVeth,
					ContainerVeth: v.ContainerVeth,
					ReplicaID:     v.ReplicaID,
					OverlayIP:     v.OverlayIP,
					MACAddress:    v.MACAddress,
					NetnsPath:     v.NetnsPath,
					WorkspaceID:   v.WorkspaceID,
					VNI:           v.VNI,
				}
				wsState.VethPairs = append(wsState.VethPairs, ve)
				insp.VethPairs = append(insp.VethPairs, ve)
			}
		}

		if idx == 0 {
			insp.BridgeName = wsState.BridgeName
			insp.VXLANInterface = wsState.VXLANInterface
			insp.VNI = wsState.VNI
			insp.UDPPort = wsState.UDPPort
			insp.VtepMAC = wsState.VtepMAC
			insp.SubnetCIDR = wsState.SubnetCIDR
			insp.GatewayIP = wsState.GatewayIP
		}
		insp.Workspaces = append(insp.Workspaces, wsState)
	}
	return insp
}

func (m *SimulatedManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.veths = make(map[string]*ContainerEndpoint)
	return nil
}
