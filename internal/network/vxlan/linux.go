//go:build linux

package vxlan

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"

	"github.com/vexpaas/vexpaas/internal/model"
)

// LinuxManager implements the VXLAN overlay data plane using Linux Netlink:
// - Bridge device (e.g. vexpaas0) with node's /24 gateway IP
// - VXLAN VTEP interface (e.g. vxlan.4200) bound to the underlay NIC
// - L2 FDB + L3 ARP neighbor + L3 static routes for each remote cluster peer
// - Per-container network namespace + veth pair bridged to vexpaas0
type LinuxManager struct {
	mu        sync.RWMutex
	cfg       Config
	vxlanName string
	bridge    netlink.Link
	vxlanLink netlink.Link
	peers     map[string]Peer
	veths     map[string]*ContainerEndpoint
}

func NewLinuxManager() *LinuxManager {
	return &LinuxManager{
		peers: make(map[string]Peer),
		veths: make(map[string]*ContainerEndpoint),
	}
}

func (m *LinuxManager) Driver() string { return "netlink" }

func (m *LinuxManager) Init(cfg Config) error {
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

	// 1. Ensure IPv4 forwarding is enabled for cross-subnet VXLAN routing.
	_ = os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644)

	// 2. Create or fetch container bridge (vexpaas0).
	br, err := m.ensureBridgeLocked()
	if err != nil {
		return fmt.Errorf("setup bridge %s: %w", cfg.BridgeName, err)
	}
	m.bridge = br

	// 3. Create or fetch VXLAN VTEP interface (vxlan.<VNI>).
	vx, err := m.ensureVXLANLocked()
	if err != nil {
		return fmt.Errorf("setup vxlan %s: %w", m.vxlanName, err)
	}
	m.vxlanLink = vx

	if err := os.MkdirAll(cfg.NetnsBaseDir, 0o755); err != nil {
		return fmt.Errorf("mkdir netns dir: %w", err)
	}

	return nil
}

func (m *LinuxManager) ensureBridgeLocked() (netlink.Link, error) {
	link, err := netlink.LinkByName(m.cfg.BridgeName)
	if err != nil {
		la := netlink.NewLinkAttrs()
		la.Name = m.cfg.BridgeName
		la.MTU = int(m.cfg.MTU)
		br := &netlink.Bridge{LinkAttrs: la}
		if err := netlink.LinkAdd(br); err != nil {
			return nil, err
		}
		link, err = netlink.LinkByName(m.cfg.BridgeName)
		if err != nil {
			return nil, err
		}
	}

	_, ipNet, err := net.ParseCIDR(m.cfg.SubnetCIDR)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet cidr %q: %w", m.cfg.SubnetCIDR, err)
	}
	gwIP := net.ParseIP(m.cfg.GatewayIP)
	if gwIP == nil {
		return nil, fmt.Errorf("invalid gateway ip %q", m.cfg.GatewayIP)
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
	// Fallback: default route interface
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

func (m *LinuxManager) ensureVXLANLocked() (netlink.Link, error) {
	link, err := netlink.LinkByName(m.vxlanName)
	if err != nil {
		parentIdx, srcIP, err := m.detectParentIndexLocked()
		if err != nil {
			return nil, err
		}
		mac, err := net.ParseMAC(m.cfg.VtepMAC)
		if err != nil {
			return nil, fmt.Errorf("invalid vtep mac %q: %w", m.cfg.VtepMAC, err)
		}
		la := netlink.NewLinkAttrs()
		la.Name = m.vxlanName
		la.MTU = int(m.cfg.MTU)
		la.HardwareAddr = mac

		vxlanDev := &netlink.Vxlan{
			LinkAttrs:    la,
			VxlanId:      int(m.cfg.VNI),
			VtepDevIndex: parentIdx,
			SrcAddr:      srcIP,
			Port:         int(m.cfg.UDPPort),
			Learning:     false,
			NoAge:        true,
			GBP:          false,
		}
		if err := netlink.LinkAdd(vxlanDev); err != nil {
			return nil, err
		}
		link, err = netlink.LinkByName(m.vxlanName)
		if err != nil {
			return nil, err
		}
	}

	// Assign the node's VTEP overlay IP (/32) onto the VXLAN interface for L3 routing.
	gwIP := net.ParseIP(m.cfg.GatewayIP)
	if gwIP != nil {
		vtepAddr := &netlink.Addr{IPNet: &net.IPNet{IP: gwIP, Mask: net.CIDRMask(32, 32)}}
		_ = netlink.AddrReplace(link, vtepAddr)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return nil, err
	}
	return link, nil
}

// SyncPeers programs FDB entries, L3 neighbor entries, and subnet routes for every remote worker node.
func (m *LinuxManager) SyncPeers(peers []Peer) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.vxlanLink == nil {
		return fmt.Errorf("vxlan interface not initialized")
	}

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

		// 1. L2 FDB entry: remote VTEP MAC -> remote node Underlay IP
		fdb := &netlink.Neigh{
			LinkIndex:    m.vxlanLink.Attrs().Index,
			Family:       syscall.AF_BRIDGE,
			State:        netlink.NUD_PERMANENT,
			Flags:        netlink.NTF_SELF,
			IP:           underlayIP,
			HardwareAddr: mac,
		}
		if err := netlink.NeighAppend(fdb); err != nil {
			// Ignore already-exists errors on re-sync
			_ = netlink.NeighSet(fdb)
		}

		// 2. L3 ARP neighbor entry: remote VTEP Gateway IP -> remote VTEP MAC
		arp := &netlink.Neigh{
			LinkIndex:    m.vxlanLink.Attrs().Index,
			State:        netlink.NUD_PERMANENT,
			IP:           peerGW,
			HardwareAddr: mac,
		}
		_ = netlink.NeighSet(arp)

		// 3. L3 static route: remote /24 subnet via remote VTEP Gateway on VXLAN device
		route := &netlink.Route{
			LinkIndex: m.vxlanLink.Attrs().Index,
			Dst:       peerNet,
			Gw:        peerGW,
			Flags:     int(netlink.FLAG_ONLINK),
		}
		if err := netlink.RouteReplace(route); err != nil {
			return fmt.Errorf("install vxlan route to %s (%s): %w", p.SubnetCIDR, p.NodeID, err)
		}
	}

	// Remove stale peers that left the cluster
	for oldID, oldPeer := range m.peers {
		if _, exists := nextPeers[oldID]; !exists {
			if _, peerNet, err := net.ParseCIDR(oldPeer.SubnetCIDR); err == nil {
				_ = netlink.RouteDel(&netlink.Route{
					LinkIndex: m.vxlanLink.Attrs().Index,
					Dst:       peerNet,
				})
			}
		}
	}

	m.peers = nextPeers
	return nil
}

// AttachContainer creates a Linux network namespace + veth pair connected to the VXLAN bridge.
func (m *LinuxManager) AttachContainer(replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.bridge == nil {
		return nil, fmt.Errorf("bridge not initialized")
	}
	short := ShortID(replicaID)
	nsName := "vxp-" + short
	nsPath := filepath.Join(m.cfg.NetnsBaseDir, nsName)
	hostVethName := "vxp" + short
	peerTempName := "vxc" + short
	macStr := GenerateContainerMAC(replicaID)

	// Lock OS thread while manipulating Linux network namespaces.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	origNS, err := netns.Get()
	if err != nil {
		return nil, fmt.Errorf("get current netns: %w", err)
	}
	defer origNS.Close()

	// Create new netns and bind-mount it at nsPath
	targetNS, err := netns.NewNamed(nsName)
	if err != nil {
		return nil, fmt.Errorf("create netns %s: %w", nsName, err)
	}
	defer targetNS.Close()

	// Return to host netns to create the veth pair
	if err := netns.Set(origNS); err != nil {
		return nil, err
	}

	// Remove any leftover host veth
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
	if err := netlink.LinkSetMaster(hostLink, m.bridge); err != nil {
		_ = netlink.LinkDel(hostLink)
		return nil, fmt.Errorf("attach host veth to bridge: %w", err)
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

	// Switch into container netns to configure eth0, IP, MAC, and default route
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
	for _, p := range m.peers {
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
