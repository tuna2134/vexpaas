package vxlan

import (
	"crypto/sha256"
	"fmt"
	"net"

	"github.com/vexpaas/vexpaas/internal/model"
)

// Peer represents a remote cluster node participating in the VXLAN overlay mesh.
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

// Config configures the local node's VXLAN VTEP and container bridge.
type Config struct {
	NodeID          string
	UnderlayIface   string // optional; auto-detected from UnderlayIP if empty
	UnderlayIP      string
	VtepMAC         string
	BridgeName      string // default "vexpaas0"
	VNI             uint32 // default 4200
	UDPPort         int32  // default 4789
	SubnetCIDR      string // e.g., "10.240.1.0/24"
	GatewayIP       string // e.g., "10.240.1.1"
	MTU             int32  // default 1450 (1500 - 50 bytes VXLAN overhead)
	NetnsBaseDir    string // default "/var/run/netns"
}

// ContainerEndpoint describes the VXLAN-attached network namespace & veth allocated to a container.
type ContainerEndpoint struct {
	ReplicaID     string
	OverlayIP     string
	SubnetCIDR    string
	GatewayIP     string
	HostVeth      string
	ContainerVeth string
	MACAddress    string
	NetnsPath     string
}

// Manager abstracts the VXLAN overlay data plane (real Linux Netlink vs simulated).
type Manager interface {
	Driver() string
	Init(cfg Config) error
	SyncPeers(peers []Peer) error
	AttachContainer(replicaID, overlayIP, subnetCIDR, gatewayIP string) (*ContainerEndpoint, error)
	DetachContainer(replicaID string) error
	Inspect() *model.VXLANInspection
	Close() error
}

// GenerateVtepMAC creates a deterministic locally-administered unicast MAC for a node.
func GenerateVtepMAC(nodeID string) string {
	h := sha256.Sum256([]byte("vexpaas-vtep:" + nodeID))
	// Set locally administered bit (0x02), clear multicast bit (0x01)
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
