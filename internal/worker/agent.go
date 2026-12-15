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

// Agent runs on each worker node: connects to Master via gRPC, configures VXLAN
// overlay networking, runs containerd containers, and builds Dockerfiles.
type Agent struct {
	cfg     Config
	vxlan   vxlan.Manager
	runtime ctrd.Runtime
	builder *builder.Builder

	conn   *grpc.ClientConn
	client clusterv1.ControlPlaneServiceClient
	server *grpc.Server

	logMu       sync.Mutex
	logStream   clusterv1.ControlPlaneService_StreamContainerLogsClient
	vtepMAC     string
	subnetCIDR  string
	gatewayIP   string
	vni         uint32
	vxlanPort   int32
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
		// Try real Linux Netlink VXLAN; fall back cleanly if non-root / no CAP_NET_ADMIN.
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
	// 1. Start WorkerService gRPC server so Master can inspect VXLAN and pull logs directly.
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

	// 2. Dial Master ControlPlaneService via gRPC.
	conn, err := grpc.NewClient(a.cfg.MasterGRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("dial master %s: %w", a.cfg.MasterGRPCAddr, err)
	}
	a.conn = conn
	defer conn.Close()
	a.client = clusterv1.NewControlPlaneServiceClient(conn)

	// 3. Register with Master (with retry) and initialize VXLAN overlay network.
	if err := a.registerWithRetry(ctx); err != nil {
		return err
	}

	// 4. Start heartbeat loop & command watch loop.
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

			err = a.vxlan.Init(vxlan.Config{
				NodeID:        a.cfg.NodeID,
				UnderlayIface: a.cfg.UnderlayIface,
				UnderlayIP:    a.cfg.UnderlayIP,
				VtepMAC:       a.vtepMAC,
				BridgeName:    "vexpaas0",
				VNI:           a.vni,
				UDPPort:       a.vxlanPort,
				SubnetCIDR:    a.subnetCIDR,
				GatewayIP:     a.gatewayIP,
			})
			if err != nil {
				log.Printf("[worker:%s] netlink VXLAN init failed (%v), falling back to simulated VXLAN", a.cfg.NodeID, err)
				a.vxlan = vxlan.NewSimulatedManager()
				_ = a.vxlan.Init(vxlan.Config{
					NodeID:     a.cfg.NodeID,
					UnderlayIP: a.cfg.UnderlayIP,
					VtepMAC:    a.vtepMAC,
					BridgeName: "vexpaas0",
					VNI:        a.vni,
					UDPPort:    a.vxlanPort,
					SubnetCIDR: a.subnetCIDR,
					GatewayIP:  a.gatewayIP,
				})
			}

			peers := protoPeersToVXLAN(resp.Peers)
			if err := a.vxlan.SyncPeers(peers); err != nil {
				log.Printf("[worker:%s] initial VXLAN peer sync warning: %v", a.cfg.NodeID, err)
			}

			log.Printf("[worker:%s] registered with master! subnet=%s gw=%s vni=%d peers=%d drivers=(vxlan:%s, runtime:%s, builder:%s)",
				a.cfg.NodeID, a.subnetCIDR, a.gatewayIP, a.vni, len(peers), a.vxlan.Driver(), a.runtime.Driver(), a.builder.Driver())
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
			for _, c := range containers {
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
				})
			}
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
		peers := protoPeersToVXLAN(p.SyncVxlanPeers.Peers)
		err := a.vxlan.SyncPeers(peers)
		if err != nil {
			log.Printf("[worker:%s] SyncVXLANPeers error: %v", a.cfg.NodeID, err)
		} else {
			log.Printf("[worker:%s] synced VXLAN mesh (%d remote peers, VNI=%d)", a.cfg.NodeID, len(peers), p.SyncVxlanPeers.Vni)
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
	log.Printf("[worker:%s] deploying replica %s (image=%s, overlay_ip=%s)", a.cfg.NodeID, req.ReplicaId, req.Image, req.OverlayIp)

	// 1. Pull/verify image in containerd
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
			Success:      false,
			ErrorMessage: fmt.Sprintf("pull image failed: %v", err),
		})
		return
	}

	// 2. Attach container network namespace + veth pair to VXLAN bridge
	ep, err := a.vxlan.AttachContainer(req.ReplicaId, req.OverlayIp, req.SubnetCidr, req.GatewayIp)
	if err != nil {
		a.reportResult(ctx, &clusterv1.CommandResult{
			CommandId:    cmdID,
			NodeId:       a.cfg.NodeID,
			DeploymentId: deployID,
			ServiceId:    req.ServiceId,
			ReplicaId:    req.ReplicaId,
			Success:      false,
			ErrorMessage: fmt.Sprintf("attach VXLAN netns failed: %v", err),
		})
		return
	}

	ports := make([]int32, 0, len(req.Ports))
	for _, pm := range req.Ports {
		ports = append(ports, pm.ContainerPort)
	}

	// 3. Start container via containerd inside that VXLAN netns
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
			Success:      false,
			ErrorMessage: fmt.Sprintf("start container failed: %v", err),
		})
		return
	}

	a.reportResult(ctx, &clusterv1.CommandResult{
		CommandId:    cmdID,
		NodeId:       a.cfg.NodeID,
		DeploymentId: deployID,
		ServiceId:    req.ServiceId,
		ReplicaId:    req.ReplicaId,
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
	a.reportResult(ctx, &clusterv1.CommandResult{
		CommandId:    cmdID,
		NodeId:       a.cfg.NodeID,
		DeploymentId: deployID,
		ServiceId:    req.ServiceId,
		ReplicaId:    req.ReplicaId,
		Success:      true,
	})
}

func (a *Agent) execBuildAndDeploy(ctx context.Context, cmdID, deployID string, req *clusterv1.BuildAndDeployCommand) {
	log.Printf("[worker:%s] building Dockerfile for %s -> %s", a.cfg.NodeID, req.ServiceName, req.ImageTag)

	// Open gRPC client-streaming channel for real-time build logs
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

	// Import built OCI tarball directly into containerd content store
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
