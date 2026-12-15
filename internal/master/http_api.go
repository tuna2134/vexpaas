package master

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/vexpaas/vexpaas/internal/model"
)

var slugRegex = regexp.MustCompile(`[^a-z0-9-]+`)

func (s *Server) buildHTTPHandler() http.Handler {
	mux := http.NewServeMux()

	// Cluster overview & settings
	mux.HandleFunc("GET /api/v1/cluster", s.handleGetCluster)
	mux.HandleFunc("POST /api/v1/cluster/rotate-token", s.handleRotateToken)
	mux.HandleFunc("PUT /api/v1/cluster", s.handleUpdateCluster)

	// Nodes & VXLAN inspector
	mux.HandleFunc("GET /api/v1/nodes", s.handleListNodes)
	mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.handleDeleteNode)
	mux.HandleFunc("GET /api/v1/nodes/{id}/vxlan", s.handleInspectVXLAN)

	// Projects / Workspaces
	mux.HandleFunc("GET /api/v1/projects", s.handleListProjects)
	mux.HandleFunc("POST /api/v1/projects", s.handleCreateProject)
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.handleDeleteProject)

	// Services
	mux.HandleFunc("GET /api/v1/services", s.handleListServices)
	mux.HandleFunc("POST /api/v1/services", s.handleCreateService)
	mux.HandleFunc("GET /api/v1/services/{id}", s.handleGetService)
	mux.HandleFunc("PUT /api/v1/services/{id}", s.handleUpdateService)
	mux.HandleFunc("DELETE /api/v1/services/{id}", s.handleDeleteService)
	mux.HandleFunc("POST /api/v1/services/{id}/deploy", s.handleDeployService)
	mux.HandleFunc("POST /api/v1/services/{id}/stop", s.handleStopService)
	mux.HandleFunc("POST /api/v1/services/{id}/scale", s.handleScaleService)
	mux.HandleFunc("GET /api/v1/services/{id}/logs", s.handleGetServiceLogs)
	mux.HandleFunc("GET /api/v1/services/{id}/logs/stream", s.handleStreamServiceLogs)

	// Deployments & build logs
	mux.HandleFunc("GET /api/v1/deployments", s.handleListDeployments)
	mux.HandleFunc("GET /api/v1/deployments/{id}/logs", s.handleGetDeploymentLogs)
	mux.HandleFunc("GET /api/v1/deployments/{id}/logs/stream", s.handleStreamDeploymentLogs)

	// Built-in overlay reverse proxy: /proxy/<serviceName>/...
	mux.HandleFunc("/proxy/", s.handleOverlayProxy)

	// Serve Next.js static export UI
	mux.Handle("/", s.buildStaticUIHandler())

	return corsMiddleware(mux)
}

func (s *Server) buildStaticUIHandler() http.Handler {
	var uiFS fs.FS
	if s.cfg.UIDir != "" {
		uiFS = os.DirFS(s.cfg.UIDir)
	} else {
		sub, err := fs.Sub(embeddedUIFS, "dist")
		if err == nil {
			uiFS = sub
		}
	}

	if uiFS == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "UI bundle not found", http.StatusNotFound)
		})
	}

	fileServer := http.FileServer(http.FS(uiFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if cleanPath == "" || cleanPath == "." {
			cleanPath = "index.html"
		}
		if f, err := uiFS.Open(cleanPath); err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}
		// Check trailing slash index.html (Next.js trailingSlash: true)
		if f, err := uiFS.Open(path.Join(cleanPath, "index.html")); err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA fallback to root index.html
		data, err := fs.ReadFile(uiFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})
}

// --- Cluster Handlers ---

func (s *Server) handleGetCluster(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.GetClusterConfig()
	nodes := s.store.ListNodes()
	services := s.store.ListServices()
	deployments := s.store.ListDeployments("")

	onlineWorkers := 0
	totalWorkers := 0
	runningReplicas := 0
	runningServices := 0
	for _, n := range nodes {
		if n.Role == "worker" {
			totalWorkers++
			if n.Status == model.NodeOnline {
				onlineWorkers++
			}
		}
	}
	for _, svc := range services {
		if svc.Status == model.StatusRunning {
			runningServices++
		}
		for _, inst := range svc.Instances {
			if inst.Status == "running" {
				runningReplicas++
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"config":            cfg,
		"master_grpc_addr":  s.cfg.AdvertiseGRPCAddr,
		"master_http_addr":  s.cfg.HTTPAddr,
		"total_nodes":       len(nodes),
		"total_workers":     totalWorkers,
		"online_workers":    onlineWorkers,
		"total_workspaces":  len(s.store.ListProjects()),
		"total_services":    len(services),
		"running_services":  runningServices,
		"running_replicas":  runningReplicas,
		"total_deployments": len(deployments),
	})
}

func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	token, err := s.store.RotateJoinToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"join_token": token})
}

func (s *Server) handleUpdateCluster(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClusterName string `json:"cluster_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if body.ClusterName != "" {
		_ = s.store.UpdateClusterName(body.ClusterName)
	}
	writeJSON(w, http.StatusOK, s.store.GetClusterConfig())
}

// --- Nodes & VXLAN Handlers ---

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.ListNodes())
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteNode(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	go s.BroadcastVXLANPeers()
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleInspectVXLAN(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	insp, err := s.InspectNodeVXLAN(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, insp)
}

// --- Projects / Workspaces ---

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.ListProjects())
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		NetworkCIDR string `json:"network_cidr"`
		VNI         uint32 `json:"vni"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeErr(w, http.StatusBadRequest, "workspace name is required")
		return
	}
	p, err := s.store.CreateProject(&model.Project{
		ID:          "ws-" + uuid.NewString()[:8],
		Name:        strings.TrimSpace(body.Name),
		Description: strings.TrimSpace(body.Description),
		NetworkCIDR: strings.TrimSpace(body.NetworkCIDR),
		VNI:         body.VNI,
		CreatedAt:   time.Now().UTC(),
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Immediately provision the new workspace's isolated VXLAN VNI & bridge on all worker nodes!
	go s.BroadcastVXLANPeers()
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteProject(id); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	go s.BroadcastVXLANPeers()
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// --- Services ---

func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.ListServices())
}

type createServiceRequest struct {
	ProjectID     string               `json:"project_id"`
	Name          string               `json:"name"`
	Domain        string               `json:"domain"`
	SourceType    model.SourceType     `json:"source_type"`
	Image         string               `json:"image"`
	BuildConfig   *model.BuildConfig   `json:"build_config"`
	Replicas      int                  `json:"replicas"`
	TargetNodeID  string               `json:"target_node_id"`
	Ports         []model.PortMapping  `json:"ports"`
	Env           map[string]string    `json:"env"`
	Command       []string             `json:"command"`
	MemoryLimitMB int64                `json:"memory_limit_mb"`
	CPULimit      float64              `json:"cpu_limit"`
	AutoDeploy    *bool                `json:"auto_deploy"`
}

func (s *Server) handleCreateService(w http.ResponseWriter, r *http.Request) {
	var req createServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request payload: "+err.Error())
		return
	}
	name := slugRegex.ReplaceAllString(strings.ToLower(strings.TrimSpace(req.Name)), "-")
	name = strings.Trim(name, "-")
	if name == "" {
		writeErr(w, http.StatusBadRequest, "service name is required")
		return
	}
	if req.SourceType == "" {
		req.SourceType = model.SourceImage
	}
	if req.SourceType == model.SourceImage && strings.TrimSpace(req.Image) == "" {
		writeErr(w, http.StatusBadRequest, "image is required for container image deployment")
		return
	}
	if req.SourceType == model.SourceDockerfile && (req.BuildConfig == nil || (req.BuildConfig.GitURL == "" && req.BuildConfig.InlineDockerfile == "")) {
		writeErr(w, http.StatusBadRequest, "git_url or inline_dockerfile is required for Dockerfile deployment")
		return
	}
	if req.ProjectID == "" {
		req.ProjectID = "proj-default"
	}
	if req.Replicas <= 0 {
		req.Replicas = 1
	}
	if len(req.Ports) == 0 {
		req.Ports = []model.PortMapping{{ContainerPort: 80, Protocol: "tcp"}}
	}
	if req.Env == nil {
		req.Env = make(map[string]string)
	}
	if req.MemoryLimitMB == 0 {
		req.MemoryLimitMB = 256
	}
	if req.CPULimit == 0 {
		req.CPULimit = 0.5
	}
	domain := req.Domain
	if domain == "" {
		domain = name + ".vexpaas.local"
	}

	now := time.Now().UTC()
	svc := &model.Service{
		ID:            "svc-" + uuid.NewString()[:8],
		ProjectID:     req.ProjectID,
		Name:          name,
		Domain:        domain,
		SourceType:    req.SourceType,
		Image:         strings.TrimSpace(req.Image),
		BuildConfig:   req.BuildConfig,
		Replicas:      req.Replicas,
		TargetNodeID:  req.TargetNodeID,
		Ports:         req.Ports,
		Env:           req.Env,
		Command:       req.Command,
		MemoryLimitMB: req.MemoryLimitMB,
		CPULimit:      req.CPULimit,
		Status:        model.StatusPending,
		Instances:     []*model.Replica{},
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := s.store.SaveService(svc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	var dep *model.Deployment
	autoDeploy := req.AutoDeploy == nil || *req.AutoDeploy
	if autoDeploy {
		var err error
		dep, err = s.DeployService(svc, "create")
		if err != nil {
			svc.Status = model.StatusPending
			_ = s.store.SaveService(svc)
			writeJSON(w, http.StatusCreated, map[string]any{
				"service": svc,
				"warning": err.Error(),
			})
			return
		}
	}

	latest, _ := s.store.GetService(svc.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"service":    latest,
		"deployment": dep,
	})
}

func (s *Server) handleGetService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	writeJSON(w, http.StatusOK, svc)
}

func (s *Server) handleUpdateService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	var body struct {
		Image         *string              `json:"image"`
		Domain        *string              `json:"domain"`
		Env           map[string]string    `json:"env"`
		Ports         []model.PortMapping  `json:"ports"`
		BuildConfig   *model.BuildConfig   `json:"build_config"`
		MemoryLimitMB *int64               `json:"memory_limit_mb"`
		CPULimit      *float64             `json:"cpu_limit"`
		TargetNodeID  *string              `json:"target_node_id"`
		Redeploy      bool                 `json:"redeploy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if body.Image != nil {
		svc.Image = *body.Image
	}
	if body.Domain != nil {
		svc.Domain = *body.Domain
	}
	if body.Env != nil {
		svc.Env = body.Env
	}
	if body.Ports != nil {
		svc.Ports = body.Ports
	}
	if body.BuildConfig != nil {
		svc.BuildConfig = body.BuildConfig
	}
	if body.MemoryLimitMB != nil {
		svc.MemoryLimitMB = *body.MemoryLimitMB
	}
	if body.CPULimit != nil {
		svc.CPULimit = *body.CPULimit
	}
	if body.TargetNodeID != nil {
		svc.TargetNodeID = *body.TargetNodeID
	}
	if err := s.store.SaveService(svc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if body.Redeploy {
		_, _ = s.DeployService(svc, "config_update")
	}
	latest, _ := s.store.GetService(id)
	writeJSON(w, http.StatusOK, latest)
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	_ = s.StopService(svc)
	if err := s.store.DeleteService(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleDeployService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	dep, err := s.DeployService(svc, "manual")
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	latest, _ := s.store.GetService(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"service":    latest,
		"deployment": dep,
	})
}

func (s *Server) handleStopService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err := s.StopService(svc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	latest, _ := s.store.GetService(id)
	writeJSON(w, http.StatusOK, latest)
}

func (s *Server) handleScaleService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	svc, ok := s.store.GetService(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	var body struct {
		Replicas int `json:"replicas"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	updated, err := s.ScaleService(svc, body.Replicas)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// --- Logs & SSE ---

func (s *Server) handleGetServiceLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	writeJSON(w, http.StatusOK, s.store.GetLogs(id, 300))
}

func (s *Server) handleStreamServiceLogs(w http.ResponseWriter, r *http.Request) {
	s.streamLogsSSE(w, r, r.PathValue("id"))
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("service_id")
	writeJSON(w, http.StatusOK, s.store.ListDeployments(serviceID))
}

func (s *Server) handleGetDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	writeJSON(w, http.StatusOK, s.store.GetLogs(id, 500))
}

func (s *Server) handleStreamDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	s.streamLogsSSE(w, r, r.PathValue("id"))
}

func (s *Server) streamLogsSSE(w http.ResponseWriter, r *http.Request, targetID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Send existing backlog first
	for _, entry := range s.store.GetLogs(targetID, 200) {
		b, _ := json.Marshal(entry)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	flusher.Flush()

	ch, cancel := s.store.SubscribeLogs(targetID)
	defer cancel()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(entry)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// --- Built-in VXLAN Overlay Reverse Proxy ---

var proxyRR uint64

func (s *Server) handleOverlayProxy(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/proxy/")
	parts := strings.SplitN(trimmed, "/", 2)
	svcName := parts[0]
	if svcName == "" {
		writeErr(w, http.StatusBadRequest, "service name missing in /proxy/<service>/")
		return
	}

	svc, ok := s.store.GetServiceByName(svcName)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("service %q not found", svcName))
		return
	}
	var healthy []*model.Replica
	for _, inst := range svc.Instances {
		if inst.Status == "running" && inst.OverlayIP != "" {
			healthy = append(healthy, inst)
		}
	}
	if len(healthy) == 0 {
		writeErr(w, http.StatusServiceUnavailable, fmt.Sprintf("service %q has no running replicas", svcName))
		return
	}

	idx := atomic.AddUint64(&proxyRR, 1) % uint64(len(healthy))
	target := healthy[idx]
	port := int32(80)
	if len(svc.Ports) > 0 {
		port = svc.Ports[0].ContainerPort
	}
	targetURL, _ := url.Parse(fmt.Sprintf("http://%s:%d", target.OverlayIP, port))
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		writeJSON(rw, http.StatusBadGateway, map[string]any{
			"error":      "overlay upstream unreachable (expected in simulated VXLAN mode)",
			"service":    svc.Name,
			"replica":    target.ID,
			"node":       target.NodeID,
			"overlay_ip": target.OverlayIP,
			"port":       port,
			"detail":     err.Error(),
		})
	}

	if len(parts) == 2 {
		r.URL.Path = "/" + parts[1]
	} else {
		r.URL.Path = "/"
	}
	proxy.ServeHTTP(w, r)
}

// --- Helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
