import type {
  BuildConfig,
  ClusterNode,
  ClusterSummary,
  Deployment,
  LogEntry,
  PortMapping,
  Project,
  Service,
  VXLANInspection,
} from "./types";

const API_BASE = process.env.NEXT_PUBLIC_API_BASE || "";

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(init?.headers || {}),
    },
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as T;
}

export const api = {
  getCluster: () => req<ClusterSummary>("/api/v1/cluster"),
  updateCluster: (cluster_name: string) =>
    req("/api/v1/cluster", { method: "PUT", body: JSON.stringify({ cluster_name }) }),
  rotateToken: () =>
    req<{ join_token: string }>("/api/v1/cluster/rotate-token", { method: "POST" }),

  listNodes: () => req<ClusterNode[]>("/api/v1/nodes"),
  deleteNode: (id: string) => req(`/api/v1/nodes/${encodeURIComponent(id)}`, { method: "DELETE" }),
  inspectVXLAN: (id: string) =>
    req<VXLANInspection>(`/api/v1/nodes/${encodeURIComponent(id)}/vxlan`),

  listProjects: () => req<Project[]>("/api/v1/projects"),
  createProject: (payload: {
    name: string;
    description?: string;
    network_cidr?: string;
    vni?: number;
  }) =>
    req<Project>("/api/v1/projects", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  deleteProject: (id: string) =>
    req(`/api/v1/projects/${encodeURIComponent(id)}`, { method: "DELETE" }),

  listServices: () => req<Service[]>("/api/v1/services"),
  getService: (id: string) => req<Service>(`/api/v1/services/${encodeURIComponent(id)}`),
  createService: (payload: {
    project_id?: string;
    name: string;
    domain?: string;
    source_type: "image" | "dockerfile";
    image?: string;
    build_config?: BuildConfig;
    replicas: number;
    target_node_id?: string;
    ports: PortMapping[];
    env: Record<string, string>;
    memory_limit_mb: number;
    cpu_limit: number;
  }) =>
    req<{ service: Service; deployment?: Deployment; warning?: string }>("/api/v1/services", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  updateService: (
    id: string,
    payload: {
      image?: string;
      domain?: string;
      env?: Record<string, string>;
      build_config?: BuildConfig;
      memory_limit_mb?: number;
      cpu_limit?: number;
      target_node_id?: string;
      redeploy?: boolean;
    }
  ) =>
    req<Service>(`/api/v1/services/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(payload),
    }),
  deleteService: (id: string) =>
    req(`/api/v1/services/${encodeURIComponent(id)}`, { method: "DELETE" }),
  deployService: (id: string) =>
    req<{ service: Service; deployment: Deployment }>(
      `/api/v1/services/${encodeURIComponent(id)}/deploy`,
      { method: "POST" }
    ),
  stopService: (id: string) =>
    req<Service>(`/api/v1/services/${encodeURIComponent(id)}/stop`, { method: "POST" }),
  scaleService: (id: string, replicas: number) =>
    req<Service>(`/api/v1/services/${encodeURIComponent(id)}/scale`, {
      method: "POST",
      body: JSON.stringify({ replicas }),
    }),

  getServiceLogs: (id: string) =>
    req<LogEntry[]>(`/api/v1/services/${encodeURIComponent(id)}/logs`),
  getServiceLogStreamURL: (id: string) =>
    `${API_BASE}/api/v1/services/${encodeURIComponent(id)}/logs/stream`,

  listDeployments: (serviceId?: string) =>
    req<Deployment[]>(
      `/api/v1/deployments${serviceId ? `?service_id=${encodeURIComponent(serviceId)}` : ""}`
    ),
  getDeploymentLogs: (id: string) =>
    req<LogEntry[]>(`/api/v1/deployments/${encodeURIComponent(id)}/logs`),
  getDeploymentLogStreamURL: (id: string) =>
    `${API_BASE}/api/v1/deployments/${encodeURIComponent(id)}/logs/stream`,
};
