import type {
  AuthState,
  BuildConfig,
  ClusterNode,
  ClusterSummary,
  Deployment,
  IngressRoute,
  IngressStatus,
  LogEntry,
  PortMapping,
  Project,
  Service,
  SessionPublic,
  TLSMode,
  UserPublic,
  VXLANInspection,
} from "./types";

const API_BASE = process.env.NEXT_PUBLIC_API_BASE || "";

// Keep CSRF token in memory only (never localStorage/sessionStorage per OWASP Session Management Cheat Sheet).
let csrfToken = "";
let unauthorizedHandler: (() => void) | null = null;

export function setCSRFToken(token: string) {
  csrfToken = token || "";
}

export function setUnauthorizedHandler(fn: (() => void) | null) {
  unauthorizedHandler = fn;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const method = (init?.method || "GET").toUpperCase();
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    ...(init?.headers as Record<string, string> | undefined),
  };
  if (csrfToken && method !== "GET" && method !== "HEAD" && method !== "OPTIONS") {
    headers["X-CSRF-Token"] = csrfToken;
  }

  const res = await fetch(`${API_BASE}${path}`, {
    ...init,
    credentials: "same-origin",
    headers,
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    if (res.status === 401 && !path.startsWith("/api/v1/auth/") && unauthorizedHandler) {
      csrfToken = "";
      unauthorizedHandler();
    }
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as T;
}

export const api = {
  // Authentication & Session Management
  authMe: async (): Promise<AuthState> => {
    const res = await fetch(`${API_BASE}/api/v1/auth/me`, {
      credentials: "same-origin",
    });
    const text = await res.text();
    const data = (text ? JSON.parse(text) : { authenticated: false }) as AuthState;
    if (res.ok && data.authenticated && data.csrf_token) {
      csrfToken = data.csrf_token;
      return data;
    }
    csrfToken = "";
    return { authenticated: false };
  },
  login: async (username: string, password: string): Promise<AuthState> => {
    const data = await req<AuthState>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ username, password }),
    });
    if (data.csrf_token) {
      csrfToken = data.csrf_token;
    }
    return data;
  },
  logout: async () => {
    try {
      await req("/api/v1/auth/logout", { method: "POST", body: "{}" });
    } finally {
      csrfToken = "";
    }
  },
  logoutAll: async () => {
    try {
      await req("/api/v1/auth/logout-all", { method: "POST", body: "{}" });
    } finally {
      csrfToken = "";
    }
  },
  changePassword: async (current_password: string, new_password: string) => {
    const data = await req<{ ok: boolean; csrf_token: string; session_id: string }>(
      "/api/v1/auth/change-password",
      {
        method: "POST",
        body: JSON.stringify({ current_password, new_password }),
      }
    );
    if (data.csrf_token) {
      csrfToken = data.csrf_token;
    }
    return data;
  },
  listSessions: () => req<SessionPublic[]>("/api/v1/auth/sessions"),
  revokeSession: (id: string) =>
    req(`/api/v1/auth/sessions/${encodeURIComponent(id)}`, { method: "DELETE" }),

  listUsers: () => req<UserPublic[]>("/api/v1/users"),
  createUser: (payload: { username: string; email?: string; password: string; role: string }) =>
    req<UserPublic>("/api/v1/users", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  deleteUser: (id: string) =>
    req(`/api/v1/users/${encodeURIComponent(id)}`, { method: "DELETE" }),

  // Cluster & Nodes
  getCluster: () => req<ClusterSummary>("/api/v1/cluster"),
  updateCluster: (cluster_name: string) =>
    req("/api/v1/cluster", { method: "PUT", body: JSON.stringify({ cluster_name }) }),
  rotateToken: () =>
    req<{ join_token: string }>("/api/v1/cluster/rotate-token", { method: "POST" }),

  listNodes: () => req<ClusterNode[]>("/api/v1/nodes"),
  deleteNode: (id: string) => req(`/api/v1/nodes/${encodeURIComponent(id)}`, { method: "DELETE" }),
  inspectVXLAN: (id: string) =>
    req<VXLANInspection>(`/api/v1/nodes/${encodeURIComponent(id)}/vxlan`),

  // Workspaces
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

  // Services
  listServices: () => req<Service[]>("/api/v1/services"),
  getService: (id: string) => req<Service>(`/api/v1/services/${encodeURIComponent(id)}`),
  createService: (payload: {
    project_id?: string;
    name: string;
    domain?: string;
    tls_mode?: TLSMode;
    acme_email?: string;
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

  // CoreDNS + Caddy Reverse Proxy & Let's Encrypt
  getIngress: () => req<IngressStatus>("/api/v1/ingress"),
  updateIngressConfig: (payload: {
    base_domain?: string;
    acme_email?: string;
    acme_staging?: boolean;
    caddy_admin_url?: string;
  }) =>
    req<IngressStatus>("/api/v1/ingress/config", {
      method: "PUT",
      body: JSON.stringify(payload),
    }),
  createIngressRoute: (payload: {
    service_id: string;
    domain: string;
    path_prefix?: string;
    target_port?: number;
    tls_mode: TLSMode;
    acme_email?: string;
    force_https?: boolean;
    use_coredns_upstream?: boolean;
  }) =>
    req<IngressRoute>("/api/v1/ingress/routes", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  updateIngressRoute: (
    id: string,
    payload: {
      domain?: string;
      tls_mode?: TLSMode;
      acme_email?: string;
      enabled?: boolean;
      use_coredns_upstream?: boolean;
    }
  ) =>
    req<IngressRoute>(`/api/v1/ingress/routes/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(payload),
    }),
  deleteIngressRoute: (id: string) =>
    req(`/api/v1/ingress/routes/${encodeURIComponent(id)}`, { method: "DELETE" }),
  reloadIngress: () => req<IngressStatus>("/api/v1/ingress/reload", { method: "POST" }),
};
