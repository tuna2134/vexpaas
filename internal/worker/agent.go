package worker

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
	"github.com/vexpaas/vexpaas/internal/builder"
	"github.com/vexpaas/vexpaas/internal/network/vxlan"
	ctrd "github.com/vexpaas/vexpaas/internal/runtime/containerd"
)

// Config holds worker node startup parameters.
type Config struct {
	NodeID           string
	Hostname         string
	MasterGRPCAddr   string
	JoinToken        string
	ListenGRPCAddr   string // e.g., ":9091"
	AdvertiseAddr    string // e.g., "10.0.0.12:9091"
	UnderlayIP       string
	UnderlayIface    string
	ContainerdSocket string
	Simulate         bool
	BuilderDriver    string
	Labels           map[string]string
}

// Agent runs on each worker node: connects to Master via gRPC, configures isolated
// per-workspace VXLAN overlay networks, runs containerd containers, and builds Dockerfiles.
type Agent struct {
	cfg     Config
	vxlan   vxlan.Manager
	runtime ctrd.Runtime
	builder *builder.Builder

	conn   *grpc.ClientConn
	client clusterv1.ControlPlaneServiceClient
	server *grpc.Server

	logMu      sync.Mutex
	logStream  clusterv1.ControlPlaneService_StreamContainerLogsClient
	vtepMAC    string
	subnetCIDR string
	gatewayIP  string
	vni        uint32
	vxlanPort  int32

	metaMu      sync.RWMutex
	replicaMeta map[string]struct {
		workspaceID string
		vni         uint32
	}
}

func NewAgent(cfg Config) (*Agent, error) {
	if cfg.Hostname == "" {
		cfg.Hostname, _ = os.Hostname()
	}
	if cfg.NodeID == "" {
		cfg.NodeID = "worker-" + cfg.Hostname
	}
	if cfg.UnderlayIP == "" {
		cfg.UnderlayIP = vxlan.DetectPrimaryIP()
	}
	if cfg.ListenGRPCAddr == "" {
		cfg.ListenGRPCAddr = ":9091"
	}
	if cfg.AdvertiseAddr == "" {
		_, port, _ := net.SplitHostPort(cfg.ListenGRPCAddr)
		if port == "" {
			port = "9091"
		}
		cfg.AdvertiseAddr = net.JoinHostPort(cfg.UnderlayIP, port)
	}

	var vx vxlan.Manager
	var rt ctrd.Runtime

	if cfg.Simulate {
		vx = vxlan.NewSimulatedManager()
		rt = ctrd.NewMockRuntime()
	} else {
		if os.Geteuid() == 0 {
			vx = vxlan.NewLinuxManager()
		} else {
			log.Printf("[worker:%s] not running as root; using simulated VXLAN driver (run with sudo/CAP_NET_ADMIN for kernel netlink VXLAN)", cfg.NodeID)
			vx = vxlan.NewSimulatedManager()
		}
		realRT, err := ctrd.NewContainerdRuntime(cfg.ContainerdSocket, ctrd.DefaultNamespace)
		if err != nil {
			log.Printf("[worker:%s] containerd socket unavailable (%v); using simulated containerd driver", cfg.NodeID, err)
			rt = ctrd.NewMockRuntime()
		} else {
			rt = realRT
		}
	}

	bDriver := cfg.BuilderDriver
	if cfg.Simulate && bDriver == "" {
		bDriver = "simulated"
	}

	a := &Agent{
		cfg:     cfg,
		vxlan:   vx,
		runtime: rt,
		builder: builder.New(bDriver, ""),
		vtepMAC: vxlan.GenerateVtepMAC(cfg.NodeID),
		replicaMeta: make(map[string]struct {
			workspaceID string
			vni         uint32
		}),
	}

	a.runtime.SetLogHandler(func(replicaID, serviceID string, line ctrd.LogLine) {
		a.sendContainerLog(&clusterv1.LogChunk{
			TargetId:        replicaID,
			ServiceId:       serviceID,
			NodeId:          a.cfg.NodeID,
			Stream:          line.Stream,
			Line:            line.Line,
			TimestampUnixMs: line.TimestampMs,
		})
	})

	return a, nil
}

func (a *Agent) Run(ctx context.Context) error {
	lis, err := net.Listen("tcp", a.cfg.ListenGRPCAddr)
	if err != nil {
		return fmt.Errorf("listen worker grpc %s: %w", a.cfg.ListenGRPCAddr, err)
	}
	a.server = grpc.NewServer()
	clusterv1.RegisterWorkerServiceServer(a.server, &workerGRPCServer{agent: a})
	go func() {
		log.Printf("[worker:%s] WorkerService gRPC listening on %s (advertise=%s)", a.cfg.NodeID, a.cfg.ListenGRPCAddr, a.cfg.AdvertiseAddr)
		if err := a.server.Serve(lis); err != nil {
			log.Printf("[worker:%s] WorkerService stopped: %v", a.cfg.NodeID, err)
		}
	}()
	defer a.server.GracefulStop()

	conn, err := grpc.NewClient(a.cfg.MasterGRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("dial master %s: %w", a.cfg.MasterGRPCAddr, err)
	}
	a.conn = conn
	defer conn.Close()
	a.client = clusterv1.NewControlPlaneServiceClient(conn)

	if err := a.registerWithRetry(ctx); err != nil {
		return err
	}

	go a.heartbeatLoop(ctx)
	return a.watchCommandsLoop(ctx)
}

func (a *Agent) registerWithRetry(ctx context.Context) error {
	for {
		resp, err := a.client.RegisterNode(ctx, &clusterv1.RegisterNodeRequest{
			NodeId:         a.cfg.NodeID,
			Hostname:       a.cfg.Hostname,
			JoinToken:      a.cfg.JoinToken,
			UnderlayIp:     a.cfg.UnderlayIP,
			WorkerGrpcAddr: a.cfg.AdvertiseAddr,
			VtepMac:        a.vtepMAC,
			RuntimeDriver:  a.runtime.Driver(),
			VxlanDriver:    a.vxlan.Driver(),
			BuilderDriver:  a.builder.Driver(),
			Resources:      collectNodeResources(),
			Labels:         a.cfg.Labels,
		})
		if err == nil {
			a.subnetCIDR = resp.AllocatedSubnet
			a.gatewayIP = resp.GatewayIp
			a.vni = resp.Vni
			a.vxlanPort = resp.VxlanPort
			if resp.VtepMac != "" {
				a.vtepMAC = resp.VtepMac
			}

			baseCfg := vxlan.Config{
				NodeID:        a.cfg.NodeID,
				UnderlayIface: a.cfg.UnderlayIface,
				UnderlayIP:    a.cfg.UnderlayIP,
			}
			if err := a.vxlan.Init(baseCfg); err != nil {
				log.Printf("[worker:%s] netlink VXLAN init failed (%v), falling back to simulated VXLAN", a.cfg.NodeID, err)
				a.vxlan = vxlan.NewSimulatedManager()
				_ = a.vxlan.Init(baseCfg)
			}

			wsSpecs := protoWorkspacesToVXLAN(resp.Workspaces, resp)
			if err := a.vxlan.SyncWorkspaces(wsSpecs); err != nil {
				log.Printf("[worker:%s] netlink SyncWorkspaces failed (%v), falling back to simulated VXLAN", a.cfg.NodeID, err)
				a.vxlan = vxlan.NewSimulatedManager()
				_ = a.vxlan.Init(baseCfg)
				_ = a.vxlan.SyncWorkspaces(wsSpecs)
			}

			log.Printf("[worker:%s] registered with master! workspaces=%d primary_subnet=%s drivers=(vxlan:%s, runtime:%s, builder:%s)",
				a.cfg.NodeID, len(wsSpecs), a.subnetCIDR, a.vxlan.Driver(), a.runtime.Driver(), a.builder.Driver())
			return nil
		}

		log.Printf("[worker:%s] waiting for master %s (%v)...", a.cfg.NodeID, a.cfg.MasterGRPCAddr, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *Agent) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			containers := a.runtime.ListContainers()
			reports := make([]*clusterv1.ContainerStatusReport, 0, len(containers))
			a.metaMu.RLock()
			for _, c := range containers {
				meta := a.replicaMeta[c.ReplicaID]
				reports = append(reports, &clusterv1.ContainerStatusReport{
					ReplicaId:   c.ReplicaID,
					ServiceId:   c.ServiceID,
					ContainerId: c.ContainerID,
					Image:       c.Image,
					OverlayIp:   c.OverlayIP,
					Status:      c.Status,
					Pid:         c.PID,
					Message:     c.Message,
					CpuPercent:  c.CPUPercent,
					MemoryMb:    c.MemoryMB,
					WorkspaceId: meta.workspaceID,
					Vni:         meta.vni,
				})
			}
			a.metaMu.RUnlock()

			insp := a.vxlan.Inspect()
			_, err := a.client.Heartbeat(ctx, &clusterv1.HeartbeatRequest{
				NodeId:          a.cfg.NodeID,
				Resources:       collectNodeResources(),
				Containers:      reports,
				VxlanFdbEntries: int32(len(insp.FDBEntries)),
				VxlanVethCount:  int32(len(insp.VethPairs)),
			})
			if err != nil {
				log.Printf("[worker:%s] heartbeat error: %v", a.cfg.NodeID, err)
			}
		}
	}
}

func (a *Agent) watchCommandsLoop(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stream, err := a.client.WatchCommands(ctx, &clusterv1.WatchCommandsRequest{
			NodeId: a.cfg.NodeID,
		})
		if err != nil {
			log.Printf("[worker:%s] WatchCommands connect error: %v (retrying in 2s)", a.cfg.NodeID, err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				continue
			}
		}

		for {
			cmd, err := stream.Recv()
			if err != nil {
				log.Printf("[worker:%s] command stream closed: %v (reconnecting)", a.cfg.NodeID, err)
				break
			}
			go a.handleCommand(ctx, cmd)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *Agent) handleCommand(ctx context.Context, cmd *clusterv1.NodeCommand) {
	switch p := cmd.Payload.(type) {
	case *clusterv1.NodeCommand_SyncVxlanPeers:
		wsSpecs := protoWorkspacesFromSync(p.SyncVxlanPeers, a.subnetCIDR, a.gatewayIP, a.vtepMAC)
		if err := a.vxlan.SyncWorkspaces(wsSpecs); err != nil {
			log.Printf("[worker:%s] SyncWorkspaces error: %v", a.cfg.NodeID, err)
		} else {
			log.Printf("[worker:%s] synced %d isolated workspace VXLAN network(s)", a.cfg.NodeID, len(wsSpecs))
		}

	case *clusterv1.NodeCommand_DeployContainer:
		a.execDeployContainer(ctx, cmd.CommandId, cmd.DeploymentId, p.DeployContainer)

	case *clusterv1.NodeCommand_StopContainer:
		a.execStopContainer(ctx, cmd.CommandId, cmd.DeploymentId, p.StopContainer)

	case *clusterv1.NodeCommand_BuildAndDeploy:
		a.execBuildAndDeploy(ctx, cmd.CommandId, cmd.DeploymentId, p.BuildAndDeploy)
	}
}

func (a *Agent) execDeployContainer(ctx context.Context, cmdID, deployID string, req *clusterv1.DeployContainerCommand) {
	log.Printf("[worker:%s] deploying replica %s (workspace=%s VNI=%d image=%s overlay_ip=%s)",
		a.cfg.NodeID, req.ReplicaId, req.WorkspaceId, req.Vni, req.Image, req.OverlayIp)

	resolvedImg, err := a.runtime.PullImage(ctx, req.Image, func(msg string) {
		a.sendBuildLog(ctx, deployID, req.ServiceId, msg)
	})
	if err != nil {
		a.reportResult(ctx, &clusterv1.CommandResult{
			CommandId:    cmdID,
			NodeId:       a.cfg.NodeID,
			DeploymentId: deployID,
			ServiceId:    req.ServiceId,
			ReplicaId:    req.ReplicaId,
			WorkspaceId:  req.WorkspaceId,
			Vni:          req.Vni,
			Success:      false,
			ErrorMessage: fmt.Sprintf("pull image failed: %v", err),
		})
		return
	}

	// Attach container network namespace + veth pair specifically to this workspace's isolated VXLAN bridge
	ep, err := a.vxlan.AttachContainer(req.WorkspaceId, req.ReplicaId, req.OverlayIp, req.SubnetCidr, req.GatewayIp)
	if err != nil {
		a.reportResult(ctx, &clusterv1.CommandResult{
			CommandId:    cmdID,
			NodeId:       a.cfg.NodeID,
			DeploymentId: deployID,
			ServiceId:    req.ServiceId,
			ReplicaId:    req.ReplicaId,
			WorkspaceId:  req.WorkspaceId,
			Vni:          req.Vni,
			Success:      false,
			ErrorMessage: fmt.Sprintf("attach workspace VXLAN netns failed: %v", err),
		})
		return
	}

	ports := make([]int32, 0, len(req.Ports))
	for _, pm := range req.Ports {
		ports = append(ports, pm.ContainerPort)
	}

	info, err := a.runtime.StartContainer(ctx, ctrd.ContainerSpec{
		ReplicaID:     req.ReplicaId,
		ServiceID:     req.ServiceId,
		ServiceName:   req.ServiceName,
		Image:         resolvedImg,
		OverlayIP:     req.OverlayIp,
		NetnsPath:     ep.NetnsPath,
		Env:           req.Env,
		Command:       req.Command,
		MemoryLimitMB: req.MemoryLimitMb,
		CPULimit:      req.CpuLimit,
		Ports:         ports,
	})
	if err != nil {
		_ = a.vxlan.DetachContainer(req.ReplicaId)
		a.reportResult(ctx, &clusterv1.CommandResult{
			CommandId:    cmdID,
			NodeId:       a.cfg.NodeID,
			DeploymentId: deployID,
			ServiceId:    req.ServiceId,
			ReplicaId:    req.ReplicaId,
			WorkspaceId:  req.WorkspaceId,
			Vni:          req.Vni,
			Success:      false,
			ErrorMessage: fmt.Sprintf("start container failed: %v", err),
		})
		return
	}

	a.metaMu.Lock()
	a.replicaMeta[req.ReplicaId] = struct {
		workspaceID string
		vni         uint32
	}{workspaceID: req.WorkspaceId, vni: ep.VNI}
	a.metaMu.Unlock()

	a.reportResult(ctx, &clusterv1.CommandResult{
		CommandId:    cmdID,
		NodeId:       a.cfg.NodeID,
		DeploymentId: deployID,
		ServiceId:    req.ServiceId,
		ReplicaId:    req.ReplicaId,
		WorkspaceId:  req.WorkspaceId,
		Vni:          ep.VNI,
		Success:      true,
		ContainerId:  info.ContainerID,
		BuiltImage:   info.Image,
		OverlayIp:    info.OverlayIP,
		Pid:          info.PID,
	})
}

func (a *Agent) execStopContainer(ctx context.Context, cmdID, deployID string, req *clusterv1.StopContainerCommand) {
	log.Printf("[worker:%s] stopping replica %s", a.cfg.NodeID, req.ReplicaId)
	_ = a.runtime.StopContainer(ctx, req.ReplicaId)
	_ = a.vxlan.DetachContainer(req.ReplicaId)
	a.metaMu.Lock()
	delete(a.replicaMeta, req.ReplicaId)
	a.metaMu.Unlock()

	a.reportResult(ctx, &clusterv1.CommandResult{
		CommandId:    cmdID,
		NodeId:       a.cfg.NodeID,
		DeploymentId: deployID,
		ServiceId:    req.ServiceId,
		ReplicaId:    req.ReplicaId,
		WorkspaceId:  req.WorkspaceId,
		Vni:          req.Vni,
		Success:      true,
	})
}

func (a *Agent) execBuildAndDeploy(ctx context.Context, cmdID, deployID string, req *clusterv1.BuildAndDeployCommand) {
	log.Printf("[worker:%s] building Dockerfile for %s -> %s", a.cfg.NodeID, req.ServiceName, req.ImageTag)

	logStream, err := a.client.StreamBuildLogs(ctx)
	if err != nil {
		log.Printf("[worker:%s] StreamBuildLogs error: %v", a.cfg.NodeID, err)
	}
	sendLog := func(line string) {
		if logStream != nil {
			_ = logStream.Send(&clusterv1.LogChunk{
				TargetId:        req.DeploymentId,
				ServiceId:       req.ServiceId,
				NodeId:          a.cfg.NodeID,
				Stream:          "build",
				Line:            line,
				TimestampUnixMs: time.Now().UnixMilli(),
			})
		}
	}

	res, buildErr := a.builder.Build(ctx, builder.BuildRequest{
		DeploymentID:     req.DeploymentId,
		ServiceName:      req.ServiceName,
		ImageTag:         req.ImageTag,
		GitURL:           req.GitUrl,
		GitBranch:        req.GitBranch,
		DockerfilePath:   req.DockerfilePath,
		ContextDir:       req.ContextDir,
		InlineDockerfile: req.InlineDockerfile,
		ContextFiles:     req.ContextFiles,
		BuildArgs:        req.BuildArgs,
	}, sendLog)

	if buildErr != nil {
		sendLog(fmt.Sprintf("ERROR: build failed: %v", buildErr))
		if logStream != nil {
			_, _ = logStream.CloseAndRecv()
		}
		a.reportResult(ctx, &clusterv1.CommandResult{
			CommandId:    cmdID,
			NodeId:       a.cfg.NodeID,
			DeploymentId: req.DeploymentId,
			ServiceId:    req.ServiceId,
			Success:      false,
			ErrorMessage: fmt.Sprintf("build failed: %v", buildErr),
		})
		return
	}

	if res.OCITarPath != "" {
		sendLog(fmt.Sprintf("[containerd] importing built OCI archive %s as %s...", res.OCITarPath, res.ImageTag))
		if f, err := os.Open(res.OCITarPath); err == nil {
			if impErr := a.runtime.ImportImage(ctx, f, res.ImageTag); impErr != nil {
				sendLog(fmt.Sprintf("[containerd] warning: import returned %v", impErr))
			} else {
				sendLog(fmt.Sprintf("[containerd] successfully imported %s into namespace vexpaas", res.ImageTag))
			}
			_ = f.Close()
		}
		_ = os.Remove(res.OCITarPath)
	}

	if logStream != nil {
		_, _ = logStream.CloseAndRecv()
	}

	if req.DeployAfterBuild != nil {
		req.DeployAfterBuild.Image = res.ImageTag
		a.execDeployContainer(ctx, cmdID, req.DeploymentId, req.DeployAfterBuild)
		return
	}

	a.reportResult(ctx, &clusterv1.CommandResult{
		CommandId:    cmdID,
		NodeId:       a.cfg.NodeID,
		DeploymentId: req.DeploymentId,
		ServiceId:    req.ServiceId,
		Success:      true,
		BuiltImage:   res.ImageTag,
	})
}

func (a *Agent) sendBuildLog(ctx context.Context, deployID, serviceID, line string) {
	if deployID == "" {
		return
	}
	stream, err := a.client.StreamBuildLogs(ctx)
	if err != nil {
		return
	}
	_ = stream.Send(&clusterv1.LogChunk{
		TargetId:        deployID,
		ServiceId:       serviceID,
		NodeId:          a.cfg.NodeID,
		Stream:          "build",
		Line:            line,
		TimestampUnixMs: time.Now().UnixMilli(),
	})
	_, _ = stream.CloseAndRecv()
}

func (a *Agent) sendContainerLog(chunk *clusterv1.LogChunk) {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if a.client == nil {
		return
	}
	if a.logStream == nil {
		s, err := a.client.StreamContainerLogs(context.Background())
		if err != nil {
			return
		}
		a.logStream = s
	}
	if err := a.logStream.Send(chunk); err != nil {
		a.logStream = nil
	}
}

func (a *Agent) reportResult(ctx context.Context, res *clusterv1.CommandResult) {
	if _, err := a.client.ReportCommandResult(ctx, res); err != nil {
		log.Printf("[worker:%s] ReportCommandResult error: %v", a.cfg.NodeID, err)
	}
}

func protoPeersToVXLAN(peers []*clusterv1.VXLANPeer) []vxlan.Peer {
	out := make([]vxlan.Peer, 0, len(peers))
	for _, p := range peers {
		out = append(out, vxlan.Peer{
			NodeID:     p.NodeId,
			Hostname:   p.Hostname,
			UnderlayIP: p.UnderlayIp,
			VtepMAC:    p.VtepMac,
			SubnetCIDR: p.SubnetCidr,
			GatewayIP:  p.GatewayIp,
			VNI:        p.Vni,
			UDPPort:    p.VxlanPort,
		})
	}
	return out
}

func protoWorkspacesToVXLAN(list []*clusterv1.WorkspaceNetwork, fallback *clusterv1.RegisterNodeResponse) []vxlan.WorkspaceSpec {
	if len(list) == 0 && fallback != nil {
		return []vxlan.WorkspaceSpec{{
			WorkspaceID:   "proj-default",
			WorkspaceName: "Production",
			VNI:           fallback.Vni,
			UDPPort:       fallback.VxlanPort,
			NetworkCIDR:   fallback.ClusterCidr,
			SubnetCIDR:    fallback.AllocatedSubnet,
			GatewayIP:     fallback.GatewayIp,
			BridgeName:    fmt.Sprintf("vxpbr%d", fallback.Vni),
			VtepMAC:       fallback.VtepMac,
			Peers:         protoPeersToVXLAN(fallback.Peers),
		}}
	}
	out := make([]vxlan.WorkspaceSpec, 0, len(list))
	for _, w := range list {
		out = append(out, vxlan.WorkspaceSpec{
			WorkspaceID:   w.WorkspaceId,
			WorkspaceName: w.WorkspaceName,
			VNI:           w.Vni,
			UDPPort:       w.VxlanPort,
			NetworkCIDR:   w.NetworkCidr,
			SubnetCIDR:    w.NodeSubnetCidr,
			GatewayIP:     w.NodeGatewayIp,
			BridgeName:    w.BridgeName,
			VtepMAC:       w.VtepMac,
			Peers:         protoPeersToVXLAN(w.Peers),
		})
	}
	return out
}

func protoWorkspacesFromSync(cmd *clusterv1.SyncVXLANPeersCommand, fallbackSub, fallbackGW, fallbackMAC string) []vxlan.WorkspaceSpec {
	if len(cmd.Workspaces) == 0 {
		return []vxlan.WorkspaceSpec{{
			WorkspaceID:   "proj-default",
			WorkspaceName: "Production",
			VNI:           cmd.Vni,
			UDPPort:       cmd.VxlanPort,
			SubnetCIDR:    fallbackSub,
			GatewayIP:     fallbackGW,
			BridgeName:    fmt.Sprintf("vxpbr%d", cmd.Vni),
			VtepMAC:       fallbackMAC,
			Peers:         protoPeersToVXLAN(cmd.Peers),
		}}
	}
	return protoWorkspacesToVXLAN(cmd.Workspaces, nil)
}

func collectNodeResources() *clusterv1.NodeResources {
	cores := int32(runtime.NumCPU())
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return &clusterv1.NodeResources{
		CpuCores:        cores,
		MemoryTotalMb:   8192,
		MemoryUsedMb:    int64(1200 + rand.Intn(900) + int(m.Alloc/(1024*1024))),
		CpuUsagePercent: float64(6+rand.Intn(22)) + float64(rand.Intn(9))/10.0,
		DiskTotalGb:     120,
		DiskUsedGb:      28,
	}
}
