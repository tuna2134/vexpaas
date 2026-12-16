package model

import "time"

type SourceType string

const (
	SourceImage      SourceType = "image"
	SourceDockerfile SourceType = "dockerfile"
)

type ServiceStatus string

const (
	StatusPending   ServiceStatus = "pending"
	StatusBuilding  ServiceStatus = "building"
	StatusDeploying ServiceStatus = "deploying"
	StatusRunning   ServiceStatus = "running"
	StatusDegraded  ServiceStatus = "degraded"
	StatusStopped   ServiceStatus = "stopped"
	StatusFailed    ServiceStatus = "failed"
)

type NodeStatus string

const (
	NodeOnline  NodeStatus = "online"
	NodeOffline NodeStatus = "offline"
)

type ClusterConfig struct {
	ClusterName    string    `json:"cluster_name"`
	ClusterCIDR    string    `json:"cluster_cidr"`
	VNI            uint32    `json:"vni"`
	VXLANPort      int32     `json:"vxlan_port"`
	JoinToken      string    `json:"join_token"`
	BaseDomain     string    `json:"base_domain"`
	ACMEEmail      string    `json:"acme_email"`
	ACMEStaging    bool      `json:"acme_staging"`
	CaddyAdminURL  string    `json:"caddy_admin_url"`
	CaddyHTTPPort  int       `json:"caddy_http_port"`
	CaddyHTTPSPort int       `json:"caddy_https_port"`
	CoreDNSAddr    string    `json:"coredns_addr"`
	CreatedAt      time.Time `json:"created_at"`
}

type NodeResources struct {
	CPUCores        int32   `json:"cpu_cores"`
	MemoryTotalMB   int64   `json:"memory_total_mb"`
	MemoryUsedMB    int64   `json:"memory_used_mb"`
	CPUUsagePercent float64 `json:"cpu_usage_percent"`
	DiskTotalGB     int64   `json:"disk_total_gb"`
	DiskUsedGB      int64   `json:"disk_used_gb"`
}

type Node struct {
	ID               string            `json:"id"`
	Hostname         string            `json:"hostname"`
	Role             string            `json:"role"` // "master" or "worker"
	Status           NodeStatus        `json:"status"`
	UnderlayIP       string            `json:"underlay_ip"`
	WorkerGRPCAddr   string            `json:"worker_grpc_addr"`
	VtepMAC          string            `json:"vtep_mac"`
	SubnetCIDR       string            `json:"subnet_cidr"`
	GatewayIP        string            `json:"gateway_ip"`
	SubnetOctet      int               `json:"subnet_octet"`
	WorkspaceSubnets map[string]string `json:"workspace_subnets,omitempty"` // workspace_id -> /24 CIDR
	RuntimeDriver    string            `json:"runtime_driver"`
	VXLANDriver      string            `json:"vxlan_driver"`
	BuilderDriver    string            `json:"builder_driver"`
	Resources        NodeResources     `json:"resources"`
	Labels           map[string]string `json:"labels,omitempty"`
	VXLANFDBEntries  int32             `json:"vxlan_fdb_entries"`
	VXLANVethCount   int32             `json:"vxlan_veth_count"`
	JoinedAt         time.Time         `json:"joined_at"`
	LastHeartbeat    time.Time         `json:"last_heartbeat"`
}

// Project represents an isolated Workspace with its own dedicated VXLAN VNI, /16 CIDR, and Linux bridge.
type Project struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	VNI         uint32    `json:"vni"`
	NetworkCIDR string    `json:"network_cidr"` // e.g., "10.240.0.0/16", "10.241.0.0/16"
	BridgeName  string    `json:"bridge_name"`  // e.g., "vxpbr4200", "vxpbr4201"
	CreatedAt   time.Time `json:"created_at"`
}

type PortMapping struct {
	ContainerPort int32  `json:"container_port"`
	HostPort      int32  `json:"host_port,omitempty"`
	Protocol      string `json:"protocol"` // "tcp" or "udp"
}

type BuildConfig struct {
	GitURL           string            `json:"git_url,omitempty"`
	GitBranch        string            `json:"git_branch,omitempty"`
	DockerfilePath   string            `json:"dockerfile_path,omitempty"`
	ContextDir       string            `json:"context_dir,omitempty"`
	InlineDockerfile string            `json:"inline_dockerfile,omitempty"`
	ContextFiles     map[string]string `json:"context_files,omitempty"`
	BuildArgs        map[string]string `json:"build_args,omitempty"`
}

type Replica struct {
	ID          string    `json:"id"`
	ServiceID   string    `json:"service_id"`
	WorkspaceID string    `json:"workspace_id"`
	VNI         uint32    `json:"vni"`
	NodeID      string    `json:"node_id"`
	NodeHost    string    `json:"node_host"`
	ContainerID string    `json:"container_id"`
	Image       string    `json:"image"`
	OverlayIP   string    `json:"overlay_ip"`
	Status      string    `json:"status"`
	PID         int32     `json:"pid"`
	CPUPercent  float64   `json:"cpu_percent"`
	MemoryMB    int64     `json:"memory_mb"`
	Message     string    `json:"message,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Service struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	WorkspaceVNI  uint32            `json:"workspace_vni"`
	WorkspaceCIDR string            `json:"workspace_cidr"`
	Name          string            `json:"name"`
	Domain        string            `json:"domain"`
	SourceType    SourceType        `json:"source_type"`
	Image         string            `json:"image"`
	BuildConfig   *BuildConfig      `json:"build_config,omitempty"`
	Replicas      int               `json:"replicas"`
	TargetNodeID  string            `json:"target_node_id,omitempty"` // optional pinning
	Ports         []PortMapping     `json:"ports"`
	Env           map[string]string `json:"env"`
	Command       []string          `json:"command,omitempty"`
	MemoryLimitMB int64             `json:"memory_limit_mb"`
	CPULimit      float64           `json:"cpu_limit"`
	Status        ServiceStatus     `json:"status"`
	Instances     []*Replica        `json:"instances"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

type Deployment struct {
	ID          string     `json:"id"`
	ServiceID   string     `json:"service_id"`
	ServiceName string     `json:"service_name"`
	SourceType  SourceType `json:"source_type"`
	Image       string     `json:"image"`
	BuilderNode string     `json:"builder_node,omitempty"`
	Status      string     `json:"status"` // "queued", "building", "deploying", "succeeded", "failed"
	Error       string     `json:"error,omitempty"`
	Trigger     string     `json:"trigger"` // "manual", "scale", "config_update", "create"
	StartedAt   time.Time  `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type LogEntry struct {
	TargetID    string `json:"target_id"`
	ServiceID   string `json:"service_id"`
	NodeID      string `json:"node_id"`
	Stream      string `json:"stream"` // "build", "stdout", "stderr", "system"
	Line        string `json:"line"`
	TimestampMs int64  `json:"timestamp_ms"`
}

type VXLANFDBEntry struct {
	MACAddress    string `json:"mac_address"`
	DstUnderlayIP string `json:"dst_underlay_ip"`
	PeerNodeID    string `json:"peer_node_id"`
	PeerSubnet    string `json:"peer_subnet"`
}

type VXLANRouteEntry struct {
	DestinationCIDR string `json:"destination_cidr"`
	Gateway         string `json:"gateway"`
	InterfaceName   string `json:"interface_name"`
	Protocol        string `json:"protocol"`
}

type VXLANVethEntry struct {
	HostVeth      string `json:"host_veth"`
	ContainerVeth string `json:"container_veth"`
	ReplicaID     string `json:"replica_id"`
	OverlayIP     string `json:"overlay_ip"`
	MACAddress    string `json:"mac_address"`
	NetnsPath     string `json:"netns_path"`
	WorkspaceID   string `json:"workspace_id"`
	VNI           uint32 `json:"vni"`
}

type WorkspaceVXLANState struct {
	WorkspaceID    string            `json:"workspace_id"`
	WorkspaceName  string            `json:"workspace_name"`
	BridgeName     string            `json:"bridge_name"`
	VXLANInterface string            `json:"vxlan_interface"`
	VNI            uint32            `json:"vni"`
	UDPPort        int32             `json:"udp_port"`
	VtepMAC        string            `json:"vtep_mac"`
	NetworkCIDR    string            `json:"network_cidr"`
	SubnetCIDR     string            `json:"subnet_cidr"`
	GatewayIP      string            `json:"gateway_ip"`
	MTU            int32             `json:"mtu"`
	FDBEntries     []VXLANFDBEntry   `json:"fdb_entries"`
	Routes         []VXLANRouteEntry `json:"routes"`
	VethPairs      []VXLANVethEntry  `json:"veth_pairs"`
}

type VXLANInspection struct {
	NodeID         string                `json:"node_id"`
	Driver         string                `json:"driver"`
	BridgeName     string                `json:"bridge_name"`
	VXLANInterface string                `json:"vxlan_interface"`
	VNI            uint32                `json:"vni"`
	UDPPort        int32                 `json:"udp_port"`
	UnderlayIP     string                `json:"underlay_ip"`
	VtepMAC        string                `json:"vtep_mac"`
	SubnetCIDR     string                `json:"subnet_cidr"`
	GatewayIP      string                `json:"gateway_ip"`
	MTU            int32                 `json:"mtu"`
	FDBEntries     []VXLANFDBEntry       `json:"fdb_entries"`
	Routes         []VXLANRouteEntry     `json:"routes"`
	VethPairs      []VXLANVethEntry      `json:"veth_pairs"`
	Workspaces     []WorkspaceVXLANState `json:"workspaces"`
}

type TLSMode string

const (
	TLSNone               TLSMode = "none"
	TLSLetsEncrypt        TLSMode = "letsencrypt"
	TLSLetsEncryptStaging TLSMode = "letsencrypt_staging"
	TLSInternal           TLSMode = "internal"
)

// IngressRoute binds a domain name (with optional Let's Encrypt TLS) to a service via Caddy + CoreDNS.
type IngressRoute struct {
	ID                 string    `json:"id"`
	ServiceID          string    `json:"service_id"`
	ServiceName        string    `json:"service_name"`
	WorkspaceID        string    `json:"workspace_id"`
	WorkspaceName      string    `json:"workspace_name"`
	Domain             string    `json:"domain"`
	PathPrefix         string    `json:"path_prefix,omitempty"`
	TargetPort         int32     `json:"target_port"`
	TLSMode            TLSMode   `json:"tls_mode"` // "none", "letsencrypt", "letsencrypt_staging", "internal"
	ACMEEmail          string    `json:"acme_email,omitempty"`
	ForceHTTPS         bool      `json:"force_https"`
	UseCoreDNSUpstream bool      `json:"use_coredns_upstream"`
	Enabled            bool      `json:"enabled"`
	CertStatus         string    `json:"cert_status"` // "disabled", "acme_managed", "acme_staging", "internal_ca", "error"
	CoreDNSName        string    `json:"coredns_name,omitempty"`
	Upstreams          []string  `json:"upstreams,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type DNSRecord struct {
	Hostname    string   `json:"hostname"`
	Type        string   `json:"type"` // "A"
	Addresses   []string `json:"addresses"`
	WorkspaceID string   `json:"workspace_id,omitempty"`
	VNI         uint32   `json:"vni,omitempty"`
	ServiceName string   `json:"service_name,omitempty"`
}

type IngressStatus struct {
	CoreDNSDriver   string          `json:"coredns_driver"` // "coredns", "embedded-dns"
	CoreDNSRunning  bool            `json:"coredns_running"`
	CoreDNSAddr     string          `json:"coredns_addr"`
	Corefile        string          `json:"corefile"`
	CoreDNSHosts    string          `json:"coredns_hosts"`
	DNSRecords      []DNSRecord     `json:"dns_records"`
	CaddyDriver     string          `json:"caddy_driver"` // "caddy-admin-api", "caddy-managed", "config-and-builtin-proxy"
	CaddyRunning    bool            `json:"caddy_running"`
	CaddyAdminURL   string          `json:"caddy_admin_url"`
	CaddyHTTPPort   int             `json:"caddy_http_port"`
	CaddyHTTPSPort  int             `json:"caddy_https_port"`
	Caddyfile       string          `json:"caddyfile"`
	CaddyJSON       string          `json:"caddy_json"`
	ACMEEmail       string          `json:"acme_email"`
	ACMEStaging     bool            `json:"acme_staging"`
	BaseDomain      string          `json:"base_domain"`
	LastSyncedAt    time.Time       `json:"last_synced_at"`
	LastError       string          `json:"last_error,omitempty"`
	Routes          []*IngressRoute `json:"routes"`
}

// User represents a persisted user account stored in bbolt.
type User struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	Email              string     `json:"email,omitempty"`
	Role               string     `json:"role"` // "admin" or "member"
	PasswordHash       string     `json:"password_hash"`
	Disabled           bool       `json:"disabled"`
	BootstrapManaged   bool       `json:"bootstrap_managed"`
	FailedLoginCount   int        `json:"failed_login_count"`
	FirstFailedAt      *time.Time `json:"first_failed_at,omitempty"`
	LockedUntil        *time.Time `json:"locked_until,omitempty"`
	LockoutEscalations int        `json:"lockout_escalations"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// UserPublic is the safe API projection of User (never exposes PasswordHash).
type UserPublic struct {
	ID          string     `json:"id"`
	Username    string     `json:"username"`
	Email       string     `json:"email,omitempty"`
	Role        string     `json:"role"`
	Disabled    bool       `json:"disabled"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (u *User) Public() UserPublic {
	return UserPublic{
		ID:          u.ID,
		Username:    u.Username,
		Email:       u.Email,
		Role:        u.Role,
		Disabled:    u.Disabled,
		LastLoginAt: u.LastLoginAt,
		CreatedAt:   u.CreatedAt,
	}
}

// Session represents a server-side session stored in bbolt keyed by SHA-256(rawSessionID).
type Session struct {
	ID             string    `json:"id"`           // public session reference ID (UUID) for listing/revoking
	TokenHash      string    `json:"token_hash"`   // hex(SHA-256(raw_cookie_token))
	UserID         string    `json:"user_id"`
	Username       string    `json:"username"`
	Role           string    `json:"role"`
	CSRFToken      string    `json:"csrf_token"`
	IPAddress      string    `json:"ip_address"`
	UserAgent      string    `json:"user_agent"`
	CreatedAt      time.Time `json:"created_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
	LastRotatedAt  time.Time `json:"last_rotated_at"`
	ExpiresAt      time.Time `json:"expires_at"` // absolute timeout
}

// SessionPublic is the safe API projection of an active session for session management UI.
type SessionPublic struct {
	ID             string    `json:"id"`
	IPAddress      string    `json:"ip_address"`
	UserAgent      string    `json:"user_agent"`
	Current        bool      `json:"current"`
	CreatedAt      time.Time `json:"created_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
	ExpiresAt      time.Time `json:"expires_at"`
}


