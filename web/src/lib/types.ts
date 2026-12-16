export interface ClusterConfig {
  cluster_name: string;
  cluster_cidr: string;
  vni: number;
  vxlan_port: number;
  join_token: string;
  base_domain?: string;
  acme_email?: string;
  acme_staging?: boolean;
  caddy_admin_url?: string;
  caddy_http_port?: number;
  caddy_https_port?: number;
  coredns_addr?: string;
  created_at: string;
}

export interface ClusterSummary {
  config: ClusterConfig;
  master_grpc_addr: string;
  master_http_addr: string;
  total_nodes: number;
  total_workers: number;
  online_workers: number;
  total_workspaces: number;
  total_routes?: number;
  total_services: number;
  running_services: number;
  running_replicas: number;
  total_deployments: number;
}

export interface NodeResources {
  cpu_cores: number;
  memory_total_mb: number;
  memory_used_mb: number;
  cpu_usage_percent: number;
  disk_total_gb: number;
  disk_used_gb: number;
}

export interface ClusterNode {
  id: string;
  hostname: string;
  role: "master" | "worker";
  status: "online" | "offline";
  underlay_ip: string;
  worker_grpc_addr: string;
  vtep_mac: string;
  subnet_cidr: string;
  gateway_ip: string;
  subnet_octet: number;
  workspace_subnets?: Record<string, string>;
  runtime_driver: string;
  vxlan_driver: string;
  builder_driver: string;
  resources: NodeResources;
  labels?: Record<string, string>;
  vxlan_fdb_entries: number;
  vxlan_veth_count: number;
  joined_at: string;
  last_heartbeat: string;
}

export interface Project {
  id: string;
  name: string;
  description: string;
  vni: number;
  network_cidr: string;
  bridge_name: string;
  created_at: string;
}

export interface PortMapping {
  container_port: number;
  host_port?: number;
  protocol: string;
}

export interface BuildConfig {
  git_url?: string;
  git_branch?: string;
  dockerfile_path?: string;
  context_dir?: string;
  inline_dockerfile?: string;
  context_files?: Record<string, string>;
  build_args?: Record<string, string>;
}

export interface Replica {
  id: string;
  service_id: string;
  workspace_id?: string;
  vni?: number;
  node_id: string;
  node_host: string;
  container_id: string;
  image: string;
  overlay_ip: string;
  status: string;
  pid: number;
  cpu_percent: number;
  memory_mb: number;
  message?: string;
  updated_at: string;
}

export interface Service {
  id: string;
  project_id: string;
  workspace_vni?: number;
  workspace_cidr?: string;
  name: string;
  domain: string;
  source_type: "image" | "dockerfile";
  image: string;
  build_config?: BuildConfig;
  replicas: number;
  target_node_id?: string;
  ports: PortMapping[];
  env: Record<string, string>;
  command?: string[];
  memory_limit_mb: number;
  cpu_limit: number;
  status: "pending" | "building" | "deploying" | "running" | "degraded" | "stopped" | "failed";
  instances: Replica[];
  created_at: string;
  updated_at: string;
}

export interface Deployment {
  id: string;
  service_id: string;
  service_name: string;
  source_type: "image" | "dockerfile";
  image: string;
  builder_node?: string;
  status: string;
  error?: string;
  trigger: string;
  started_at: string;
  finished_at?: string;
}

export interface LogEntry {
  target_id: string;
  service_id: string;
  node_id: string;
  stream: "build" | "stdout" | "stderr" | "system" | string;
  line: string;
  timestamp_ms: number;
}

export interface VXLANFDBEntry {
  mac_address: string;
  dst_underlay_ip: string;
  peer_node_id: string;
  peer_subnet: string;
}

export interface VXLANRouteEntry {
  destination_cidr: string;
  gateway: string;
  interface_name: string;
  protocol: string;
}

export interface VXLANVethEntry {
  host_veth: string;
  container_veth: string;
  replica_id: string;
  overlay_ip: string;
  mac_address: string;
  netns_path: string;
  workspace_id?: string;
  vni?: number;
}

export interface WorkspaceVXLANState {
  workspace_id: string;
  workspace_name: string;
  bridge_name: string;
  vxlan_interface: string;
  vni: number;
  udp_port: number;
  vtep_mac: string;
  network_cidr: string;
  subnet_cidr: string;
  gateway_ip: string;
  mtu: number;
  fdb_entries: VXLANFDBEntry[];
  routes: VXLANRouteEntry[];
  veth_pairs: VXLANVethEntry[];
}

export interface VXLANInspection {
  node_id: string;
  driver: string;
  bridge_name: string;
  vxlan_interface: string;
  vni: number;
  udp_port: number;
  underlay_ip: string;
  vtep_mac: string;
  subnet_cidr: string;
  gateway_ip: string;
  mtu: number;
  fdb_entries: VXLANFDBEntry[];
  routes: VXLANRouteEntry[];
  veth_pairs: VXLANVethEntry[];
  workspaces?: WorkspaceVXLANState[];
}

export type TLSMode = "none" | "letsencrypt" | "letsencrypt_staging" | "internal";

export interface IngressRoute {
  id: string;
  service_id: string;
  service_name: string;
  workspace_id: string;
  workspace_name: string;
  domain: string;
  path_prefix?: string;
  target_port: number;
  tls_mode: TLSMode;
  acme_email?: string;
  force_https: boolean;
  use_coredns_upstream: boolean;
  enabled: boolean;
  cert_status: string;
  coredns_name?: string;
  upstreams?: string[];
  created_at: string;
  updated_at: string;
}

export interface DNSRecord {
  hostname: string;
  type: string;
  addresses: string[];
  workspace_id?: string;
  vni?: number;
  service_name?: string;
}

export interface IngressStatus {
  coredns_driver: string;
  coredns_running: boolean;
  coredns_addr: string;
  corefile: string;
  coredns_hosts: string;
  dns_records: DNSRecord[];
  caddy_driver: string;
  caddy_running: boolean;
  caddy_admin_url: string;
  caddy_http_port: number;
  caddy_https_port: number;
  caddyfile: string;
  caddy_json: string;
  acme_email: string;
  acme_staging: boolean;
  base_domain: string;
  last_synced_at: string;
  last_error?: string;
  routes: IngressRoute[];
}

export interface UserPublic {
  id: string;
  username: string;
  email?: string;
  role: "admin" | "member" | string;
  disabled: boolean;
  last_login_at?: string;
  created_at: string;
}

export interface SessionPublic {
  id: string;
  ip_address: string;
  user_agent: string;
  current: boolean;
  created_at: string;
  last_activity_at: string;
  expires_at: string;
}

export interface AuthState {
  authenticated: boolean;
  user?: UserPublic;
  csrf_token?: string;
  session?: SessionPublic;
}
