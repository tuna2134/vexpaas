//go:build linux

package vxlan

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"syscall"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"

	"github.com/vexpaas/vexpaas/internal/model"
)

type linuxWorkspacePlane struct {
	spec      WorkspaceSpec
	vxlanName string
	bridge    netlink.Link
	vxlanLink netlink.Link
	peers     map[string]Peer
}

// LinuxManager implements per-workspace isolated VXLAN overlay data planes via Linux Netlink:
// Each workspace receives its own bridge (vxpbr<VNI>), VXLAN VTEP (vxlan.<VNI>, sharing UDP :4789
// via kernel VNI demuxing), isolated L2 FDB / L3 ARP / L3 routes, and per-container veth + netns.
type LinuxManager struct {
	mu         sync.RWMutex
	cfg        Config
	workspaces map[string]*linuxWorkspacePlane // workspaceID -> plane
	veths      map[string]*ContainerEndpoint   // replicaID -> endpoint
}

func NewLinuxManager() *LinuxManager {
	return &LinuxManager{
		workspaces: make(map[string]*linuxWorkspacePlane),
		veths:      make(map[string]*ContainerEndpoint),
	}
}

func (m *LinuxManager) Driver() string { return "netlink" }

func (m *LinuxManager) Init(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.MTU == 0 {
		cfg.MTU = 1450
	}
	if cfg.NetnsBaseDir == "" {
		cfg.NetnsBaseDir = "/var/run/netns"
	}
	m.cfg = cfg

	// Enable IPv4 forwarding for cross-node VXLAN subnet routing.
	_ = os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644)

	if err := os.MkdirAll(cfg.NetnsBaseDir, 0o755); err != nil {
		return fmt.Errorf("mkdir netns dir: %w", err)
	}
	return nil
}

func (m *LinuxManager) SyncWorkspaces(workspaces []WorkspaceSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	seen := make(map[string]bool, len(workspaces))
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
		seen[ws.WorkspaceID] = true

		plane, exists := m.workspaces[ws.WorkspaceID]
		if !exists {
			br, err := m.ensureBridgeLocked(ws)
			if err != nil {
				return fmt.Errorf("workspace %s bridge %s: %w", ws.WorkspaceID, ws.BridgeName, err)
			}
			vxName := fmt.Sprintf("vxlan.%d", ws.VNI)
			vx, err := m.ensureVXLANLocked(ws, vxName)
			if err != nil {
				return fmt.Errorf("workspace %s vxlan %s: %w", ws.WorkspaceID, vxName, err)
			}
			plane = &linuxWorkspacePlane{
				spec:      ws,
				vxlanName: vxName,
				bridge:    br,
				vxlanLink: vx,
				peers:     make(map[string]Peer),
			}
			m.workspaces[ws.WorkspaceID] = plane
		} else {
			plane.spec = ws
		}

		if err := m.syncPlanePeersLocked(plane, ws.Peers); err != nil {
			return fmt.Errorf("workspace %s sync peers: %w", ws.WorkspaceID, err)
		}
	}

	// Tear down removed workspaces
	for wsID, plane := range m.workspaces {
		if !seen[wsID] {
			if plane.vxlanLink != nil {
				_ = netlink.LinkDel(plane.vxlanLink)
			}
			if plane.bridge != nil {
				_ = netlink.LinkDel(plane.bridge)
			}
			delete(m.workspaces, wsID)
		}
	}
	return nil
}

func (m *LinuxManager) ensureBridgeLocked(ws WorkspaceSpec) (netlink.Link, error) {
	link, err := netlink.LinkByName(ws.BridgeName)
	if err != nil {
		la := netlink.NewLinkAttrs()
		la.Name = ws.BridgeName
		la.MTU = int(m.cfg.MTU)
		br := &netlink.Bridge{LinkAttrs: la}
		if err := netlink.LinkAdd(br); err != nil {
			return nil, err
		}
		link, err = netlink.LinkByName(ws.BridgeName)
		if err != nil {
			return nil, err
		}
	}

	_, ipNet, err := net.ParseCIDR(ws.SubnetCIDR)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet cidr %q: %w", ws.SubnetCIDR, err)
	}
	gwIP := net.ParseIP(ws.GatewayIP)
	if gwIP == nil {
		return nil, fmt.Errorf("invalid gateway ip %q", ws.GatewayIP)
	}
	addr := &netlink.Addr{IPNet: &net.IPNet{IP: gwIP, Mask: ipNet.Mask}}
	if err := netlink.AddrReplace(link, addr); err != nil {
		return nil, fmt.Errorf("assign gateway %s to bridge: %w", addr, err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return nil, err
	}
	return link, nil
}

func (m *LinuxManager) detectParentIndexLocked() (int, net.IP, error) {
	if m.cfg.UnderlayIface != "" {
		l, err := netlink.LinkByName(m.cfg.UnderlayIface)
		if err != nil {
			return 0, nil, err
		}
		return l.Attrs().Index, net.ParseIP(m.cfg.UnderlayIP), nil
	}
	targetIP := net.ParseIP(m.cfg.UnderlayIP)
	links, err := netlink.LinkList()
	if err != nil {
		return 0, nil, err
	}
	for _, l := range links {
		if l.Attrs().Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := netlink.AddrList(l, netlink.FAMILY_V4)
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if targetIP != nil && a.IP.Equal(targetIP) {
				return l.Attrs().Index, a.IP, nil
			}
		}
	}
	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err == nil {
		for _, r := range routes {
			if r.Dst == nil || r.Dst.String() == "0.0.0.0/0" {
				return r.LinkIndex, targetIP, nil
			}
		}
	}
	return 0, targetIP, fmt.Errorf("unable to detect underlay parent interface for IP %s", m.cfg.UnderlayIP)
}

func (m *LinuxManager) ensureVXLANLocked(ws WorkspaceSpec, vxlanName string) (netlink.Link, error) {
	link, err := netlink.LinkByName(vxlanName)
	if err != nil {
		parentIdx, srcIP, err := m.detectParentIndexLocked()
		if err != nil {
			return nil, err
		}
		mac, err := net.ParseMAC(ws.VtepMAC)
		if err != nil {
			return nil, fmt.Errorf("invalid vtep mac %q: %w", ws.VtepMAC, err)
		}
		la := netlink.NewLinkAttrs()
		la.Name = vxlanName
		la.MTU = int(m.cfg.MTU)
		la.HardwareAddr = mac

		vxlanDev := &netlink.Vxlan{
			LinkAttrs:    la,
			VxlanId:      int(ws.VNI),
			VtepDevIndex: parentIdx,
			SrcAddr:      srcIP,
			Port:         int(ws.UDPPort),
			Learning:     false,
			NoAge:        true,
			GBP:          false,
		}
		if err := netlink.LinkAdd(vxlanDev); err != nil {
			return nil, err
		}
		link, err = netlink.LinkByName(vxlanName)
		if err != nil {
			return nil, err
		}
	}

	gwIP := net.ParseIP(ws.GatewayIP)
	if gwIP != nil {
		vtepAddr := &netlink.Addr{IPNet: &net.IPNet{IP: gwIP, Mask: net.CIDRMask(32, 32)}}
		_ = netlink.AddrReplace(link, vtepAddr)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return nil, err
	}
	return link, nil
}

func (m *LinuxManager) syncPlanePeersLocked(plane *linuxWorkspacePlane, peers []Peer) error {
	nextPeers := make(map[string]Peer, len(peers))
	for _, p := range peers {
		if p.NodeID == m.cfg.NodeID {
			continue
		}
		nextPeers[p.NodeID] = p

		mac, err := net.ParseMAC(p.VtepMAC)
		if err != nil {
			continue
		}
		underlayIP := net.ParseIP(p.UnderlayIP)
		peerGW := net.ParseIP(p.GatewayIP)
		_, peerNet, err := net.ParseCIDR(p.SubnetCIDR)
		if underlayIP == nil || peerGW == nil || err != nil {
			continue
		}

		// 1. L2 FDB entry scoped to this workspace's VXLAN interface (vxlan.<VNI>)
		fdb := &netlink.Neigh{
			LinkIndex:    plane.vxlanLink.Attrs().Index,
			Family:       syscall.AF_BRIDGE,
			State:        netlink.NUD_PERMANENT,
			Flags:        netlink.NTF_SELF,
			IP:           underlayIP,
			HardwareAddr: mac,
		}
		if err := netlink.NeighAppend(fdb); err != nil {
			_ = netlink.NeighSet(fdb)
		}

		// 2. L3 ARP neighbor entry
		arp := &netlink.Neigh{
			LinkIndex:    plane.vxlanLink.Attrs().Index,
			State:        netlink.NUD_PERMANENT,
			IP:           peerGW,
			HardwareAddr: mac,
		}
		_ = netlink.NeighSet(arp)

		// 3. L3 static route for remote peer's workspace /24 subnet via this workspace's VXLAN
		route := &netlink.Route{
			LinkIndex: plane.vxlanLink.Attrs().Index,
			Dst:       peerNet,
			Gw:        peerGW,
			Flags:     int(netlink.FLAG_ONLINK),
		}
		if err := netlink.RouteReplace(route); err != nil {
			return fmt.Errorf("install vxlan route to %s (%s): %w", p.SubnetCIDR, p.NodeID, err)
		}
	}

	for oldID, oldPeer := range plane.peers {
		if _, exists := nextPeers[oldID]; !exists {
			if _, peerNet, err := net.ParseCIDR(oldPeer.SubnetCIDR); err == nil {
				_ = netlink.RouteDel(&netlink.Route{
					LinkIndex: plane.vxlanLink.Attrs().Index,
					Dst:       peerNet,
				})
			}
		}
	}
	plane.peers = nextPeers
	return nil
}

// AttachContainer connects a container's network namespace & veth pair to its workspace's isolated bridge.
func (m *LinuxManager) AttachContainer(workspaceID, replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	plane, ok := m.workspaces[workspaceID]
	if !ok {
		// Fallback to first workspace if unspecified
		for _, p := range m.workspaces {
			plane = p
			workspaceID = p.spec.WorkspaceID
			break
		}
	}
	if plane == nil || plane.bridge == nil {
		return nil, fmt.Errorf("workspace %q bridge not initialized", workspaceID)
	}

	short := ShortID(replicaID)
	nsName := "vxp-" + short
	nsPath := filepath.Join(m.cfg.NetnsBaseDir, nsName)
	hostVethName := "vxp" + short
	peerTempName := "vxc" + short
	macStr := GenerateContainerMAC(replicaID)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	origNS, err := netns.Get()
	if err != nil {
		return nil, fmt.Errorf("get current netns: %w", err)
	}
	defer origNS.Close()

	targetNS, err := netns.NewNamed(nsName)
	if err != nil {
		return nil, fmt.Errorf("create netns %s: %w", nsName, err)
	}
	defer targetNS.Close()

	if err := netns.Set(origNS); err != nil {
		return nil, err
	}

	if old, err := netlink.LinkByName(hostVethName); err == nil {
		_ = netlink.LinkDel(old)
	}

	veth := &netlink.Veth{
		LinkAttrs: netlink.LinkAttrs{
			Name: hostVethName,
			MTU:  int(m.cfg.MTU),
		},
		PeerName: peerTempName,
	}
	if err := netlink.LinkAdd(veth); err != nil {
		_ = netns.DeleteNamed(nsName)
		return nil, fmt.Errorf("create veth pair: %w", err)
	}

	hostLink, err := netlink.LinkByName(hostVethName)
	if err != nil {
		return nil, err
	}
	if err := netlink.LinkSetMaster(hostLink, plane.bridge); err != nil {
		_ = netlink.LinkDel(hostLink)
		return nil, fmt.Errorf("attach host veth to workspace bridge %s: %w", plane.spec.BridgeName, err)
	}
	if err := netlink.LinkSetUp(hostLink); err != nil {
		return nil, err
	}

	peerLink, err := netlink.LinkByName(peerTempName)
	if err != nil {
		return nil, err
	}
	if err := netlink.LinkSetNsFd(peerLink, int(targetNS)); err != nil {
		_ = netlink.LinkDel(hostLink)
		return nil, fmt.Errorf("move peer veth to netns: %w", err)
	}

	if err := netns.Set(targetNS); err != nil {
		return nil, err
	}
	defer netns.Set(origNS)

	if lo, err := netlink.LinkByName("lo"); err == nil {
		_ = netlink.LinkSetUp(lo)
	}

	cLink, err := netlink.LinkByName(peerTempName)
	if err != nil {
		return nil, err
	}
	if err := netlink.LinkSetName(cLink, "eth0"); err != nil {
		return nil, err
	}
	if mac, err := net.ParseMAC(macStr); err == nil {
		_ = netlink.LinkSetHardwareAddr(cLink, mac)
	}
	_, ipNet, err := net.ParseCIDR(subnetCIDR)
	if err != nil {
		return nil, err
	}
	cIP := net.ParseIP(overlayIP)
	addr := &netlink.Addr{IPNet: &net.IPNet{IP: cIP, Mask: ipNet.Mask}}
	if err := netlink.AddrAdd(cLink, addr); err != nil {
		return nil, fmt.Errorf("assign overlay ip %s: %w", overlayIP, err)
	}
	if err := netlink.LinkSetUp(cLink); err != nil {
		return nil, err
	}
	gw := net.ParseIP(gatewayIP)
	if err := netlink.RouteAdd(&netlink.Route{
		LinkIndex: cLink.Attrs().Index,
		Gw:        gw,
	}); err != nil {
		return nil, fmt.Errorf("set container default route via %s: %w", gatewayIP, err)
	}

	ep := &ContainerEndpoint{
		WorkspaceID:   workspaceID,
		VNI:           plane.spec.VNI,
		ReplicaID:     replicaID,
		OverlayIP:     overlayIP,
		SubnetCIDR:    subnetCIDR,
		GatewayIP:     gatewayIP,
		HostVeth:      hostVethName,
		ContainerVeth: "eth0",
		MACAddress:    macStr,
		NetnsPath:     nsPath,
	}
	m.veths[replicaID] = ep
	return ep, nil
}

func (m *LinuxManager) DetachContainer(replicaID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	ep, ok := m.veths[replicaID]
	if !ok {
		return nil
	}
	if link, err := netlink.LinkByName(ep.HostVeth); err == nil {
		_ = netlink.LinkDel(link)
	}
	nsName := filepath.Base(ep.NetnsPath)
	_ = netns.DeleteNamed(nsName)
	delete(m.veths, replicaID)
	return nil
}

func (m *LinuxManager) Inspect() *model.VXLANInspection {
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

	planes := make([]*linuxWorkspacePlane, 0, len(m.workspaces))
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

func (m *LinuxManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, ep := range m.veths {
		if link, err := netlink.LinkByName(ep.HostVeth); err == nil {
			_ = netlink.LinkDel(link)
		}
		_ = netns.DeleteNamed(filepath.Base(ep.NetnsPath))
		delete(m.veths, id)
	}
	return nil
}
