package vxlan

import (
	"crypto/sha256"
	"fmt"
	"net"

	"github.com/vexpaas/vexpaas/internal/model"
)

// Peer represents a remote cluster node participating in a workspace's VXLAN overlay mesh.
type Peer struct {
	NodeID     string
	Hostname   string
	UnderlayIP string
	VtepMAC    string
	SubnetCIDR string
	GatewayIP  string
	VNI        uint32
	UDPPort    int32
}

// Config configures base node-level VXLAN settings.
type Config struct {
	NodeID        string
	UnderlayIface string // optional; auto-detected from UnderlayIP if empty
	UnderlayIP    string
	MTU           int32  // default 1450 (1500 - 50 bytes VXLAN overhead)
	NetnsBaseDir  string // default "/var/run/netns"
}

// WorkspaceSpec defines an isolated per-workspace VXLAN overlay network on this node.
type WorkspaceSpec struct {
	WorkspaceID   string
	WorkspaceName string
	VNI           uint32
	UDPPort       int32
	NetworkCIDR   string // e.g., "10.241.0.0/16"
	SubnetCIDR    string // e.g., "10.241.2.0/24"
	GatewayIP     string // e.g., "10.241.2.1"
	BridgeName    string // e.g., "vxpbr4201"
	VtepMAC       string
	Peers         []Peer
}

// ContainerEndpoint describes the VXLAN-attached network namespace & veth allocated to a container.
type ContainerEndpoint struct {
	WorkspaceID   string
	VNI           uint32
	ReplicaID     string
	OverlayIP     string
	SubnetCIDR    string
	GatewayIP     string
	HostVeth      string
	ContainerVeth string
	MACAddress    string
	NetnsPath     string
}

// Manager abstracts a multi-workspace VXLAN overlay data plane (real Linux Netlink vs simulated).
// Each workspace receives its own Linux bridge (vxpbr<VNI>), VXLAN VTEP (vxlan.<VNI>),
// isolated FDB table, and L3 subnet routes.
type Manager interface {
	Driver() string
	Init(cfg Config) error
	SyncWorkspaces(workspaces []WorkspaceSpec) error
	AttachContainer(workspaceID, replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error)
	DetachContainer(replicaID string) error
	Inspect() *model.VXLANInspection
	Close() error
}

// GenerateVtepMAC creates a deterministic locally-administered unicast MAC for a node.
func GenerateVtepMAC(nodeID string) string {
	h := sha256.Sum256([]byte("vexpaas-vtep:" + nodeID))
	b0 := (h[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b0, h[1], h[2], h[3], h[4], h[5])
}

// GenerateWorkspaceVtepMAC creates a deterministic unique VTEP MAC per (nodeID, VNI) pair.
func GenerateWorkspaceVtepMAC(nodeID string, vni uint32) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("vexpaas-vtep:%s:%d", nodeID, vni)))
	b0 := (h[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b0, h[1], h[2], h[3], h[4], h[5])
}

// GenerateContainerMAC creates a deterministic locally-administered MAC for a container veth.
func GenerateContainerMAC(replicaID string) string {
	h := sha256.Sum256([]byte("vexpaas-veth:" + replicaID))
	b0 := (h[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b0, h[1], h[2], h[3], h[4], h[5])
}

// ShortID returns a compact Linux interface-safe suffix (max 8 chars).
func ShortID(id string) string {
	h := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%x", h[:4])
}

// DetectPrimaryIP attempts to find the host's outbound IPv4 address.
func DetectPrimaryIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP.To4() != nil {
			return addr.IP.String()
		}
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.To4() != nil {
					return ipNet.IP.String()
				}
			}
		}
	}
	return "127.0.0.1"
}
