package master

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
	"github.com/vexpaas/vexpaas/internal/model"
)

func (s *Server) buildVXLANPeersProto(excludeNodeID string) []*clusterv1.VXLANPeer {
	cfg := s.store.GetClusterConfig()
	nodes := s.store.ListNodes()
	peers := make([]*clusterv1.VXLANPeer, 0, len(nodes))
	for _, n := range nodes {
		if n.ID == excludeNodeID || n.SubnetCIDR == "" {
			continue
		}
		peers = append(peers, &clusterv1.VXLANPeer{
			NodeId:     n.ID,
			Hostname:   n.Hostname,
			UnderlayIp: n.UnderlayIP,
			VtepMac:    n.VtepMAC,
			SubnetCidr: n.SubnetCIDR,
			GatewayIp:  n.GatewayIP,
			Vni:        cfg.VNI,
			VxlanPort:  cfg.VXLANPort,
		})
	}
	return peers
}

// BroadcastVXLANPeers pushes the latest VXLAN VTEP mesh peer table to all connected workers.
func (s *Server) BroadcastVXLANPeers() {
	cfg := s.store.GetClusterConfig()
	s.streamsMu.RLock()
	nodeIDs := make([]string, 0, len(s.workerStreams))
	for id := range s.workerStreams {
		nodeIDs = append(nodeIDs, id)
	}
	s.streamsMu.RUnlock()

	for _, id := range nodeIDs {
		cmd := &clusterv1.NodeCommand{
			CommandId: fmt.Sprintf("vxlan-sync-%d", time.Now().UnixNano()),
			Payload: &clusterv1.NodeCommand_SyncVxlanPeers{
				SyncVxlanPeers: &clusterv1.SyncVXLANPeersCommand{
					Vni:       cfg.VNI,
					VxlanPort: cfg.VXLANPort,
					Peers:     s.buildVXLANPeersProto(id),
				},
			},
		}
		_ = s.sendCommand(id, cmd)
	}
}

func (s *Server) healthyWorkerNodes() []*model.Node {
	nodes := s.store.ListNodes()
	s.streamsMu.RLock()
	defer s.streamsMu.RUnlock()

	out := make([]*model.Node, 0)
	for _, n := range nodes {
		if n.Role == "worker" && n.Status == model.NodeOnline {
			if _, connected := s.workerStreams[n.ID]; connected {
				out = append(out, n)
			}
		}
	}
	// Balance by existing container count (VXLAN veth count), then CPU usage
	sort.Slice(out, func(i, j int) bool {
		if out[i].VXLANVethCount != out[j].VXLANVethCount {
			return out[i].VXLANVethCount < out[j].VXLANVethCount
		}
		return out[i].Resources.CPUUsagePercent < out[j].Resources.CPUUsagePercent
	})
	return out
}

func (s *Server) pickNodesForReplicas(count int, pinnedNodeID string) ([]*model.Node, error) {
	workers := s.healthyWorkerNodes()
	if len(workers) == 0 {
		return nil, fmt.Errorf("no online worker nodes connected to the cluster")
	}
	if pinnedNodeID != "" {
		for _, w := range workers {
			if w.ID == pinnedNodeID {
				res := make([]*model.Node, count)
				for i := 0; i < count; i++ {
					res[i] = w
				}
				return res, nil
			}
		}
		return nil, fmt.Errorf("pinned worker node %q is not online", pinnedNodeID)
	}
	res := make([]*model.Node, count)
	for i := 0; i < count; i++ {
		res[i] = workers[i%len(workers)]
	}
	return res, nil
}

// DeployService schedules either a container image deployment or a Dockerfile build+deploy across workers.
func (s *Server) DeployService(svc *model.Service, trigger string) (*model.Deployment, error) {
	if svc.Replicas <= 0 {
		svc.Replicas = 1
	}

	targetNodes, err := s.pickNodesForReplicas(svc.Replicas, svc.TargetNodeID)
	if err != nil {
		return nil, err
	}

	// Stop existing replicas before rolling out new deployment
	for _, old := range svc.Instances {
		_ = s.sendCommand(old.NodeID, &clusterv1.NodeCommand{
			CommandId: "stop-" + uuid.NewString()[:8],
			Payload: &clusterv1.NodeCommand_StopContainer{
				StopContainer: &clusterv1.StopContainerCommand{
					ServiceId:   svc.ID,
					ReplicaId:   old.ID,
					ContainerId: old.ContainerID,
					OverlayIp:   old.OverlayIP,
				},
			},
		})
		s.store.ReleaseOverlayIP(old.OverlayIP)
	}
	svc.Instances = nil

	deployID := "dep-" + uuid.NewString()[:8]
	imageRef := svc.Image
	if svc.SourceType == model.SourceDockerfile {
		imageRef = fmt.Sprintf("vexpaas.local/%s:%s", svc.Name, deployID)
		svc.Image = imageRef
		svc.Status = model.StatusBuilding
	} else {
		svc.Status = model.StatusDeploying
	}
	if err := s.store.SaveService(svc); err != nil {
		return nil, err
	}

	dep := &model.Deployment{
		ID:          deployID,
		ServiceID:   svc.ID,
		ServiceName: svc.Name,
		SourceType:  svc.SourceType,
		Image:       imageRef,
		BuilderNode: targetNodes[0].ID,
		Status:      "deploying",
		Trigger:     trigger,
		StartedAt:   time.Now().UTC(),
	}
	if svc.SourceType == model.SourceDockerfile {
		dep.Status = "building"
	}
	_ = s.store.AddDeployment(dep)

	s.store.AppendLog(model.LogEntry{
		TargetID:  deployID,
		ServiceID: svc.ID,
		NodeID:    "master",
		Stream:    "system",
		Line:      fmt.Sprintf("[scheduler] deployment %s initiated for %s (%s, replicas=%d)", deployID, svc.Name, svc.SourceType, svc.Replicas),
	})

	if svc.SourceType == model.SourceDockerfile {
		if svc.BuildConfig == nil {
			return nil, fmt.Errorf("build_config is required for dockerfile source")
		}
		builderNode := targetNodes[0]
		firstReplicaID := fmt.Sprintf("%s-%s", svc.Name, uuid.NewString()[:6])
		overlayIP, subnet, gw, err := s.store.AllocateOverlayIP(builderNode.ID, firstReplicaID)
		if err != nil {
			return nil, err
		}

		s.store.UpdateServiceReplica(svc.ID, &model.Replica{
			ID:        firstReplicaID,
			ServiceID: svc.ID,
			NodeID:    builderNode.ID,
			NodeHost:  builderNode.Hostname,
			Image:     imageRef,
			OverlayIP: overlayIP,
			Status:    "building",
			UpdatedAt: time.Now().UTC(),
		})

		s.store.AppendLog(model.LogEntry{
			TargetID:  deployID,
			ServiceID: svc.ID,
			NodeID:    "master",
			Stream:    "build",
			Line:      fmt.Sprintf("[scheduler] dispatched Dockerfile build to %s (overlay IP %s in %s)", builderNode.ID, overlayIP, subnet),
		})

		// Track extra replicas to launch once build succeeds
		if len(targetNodes) > 1 {
			s.pendingMu.Lock()
			s.pendingExtraNodes[deployID] = targetNodes[1:]
			s.pendingMu.Unlock()
		}

		cmd := &clusterv1.NodeCommand{
			CommandId:    "build-" + uuid.NewString()[:8],
			DeploymentId: deployID,
			Payload: &clusterv1.NodeCommand_BuildAndDeploy{
				BuildAndDeploy: &clusterv1.BuildAndDeployCommand{
					ServiceId:        svc.ID,
					ServiceName:      svc.Name,
					DeploymentId:     deployID,
					ImageTag:         imageRef,
					GitUrl:           svc.BuildConfig.GitURL,
					GitBranch:        svc.BuildConfig.GitBranch,
					DockerfilePath:   svc.BuildConfig.DockerfilePath,
					ContextDir:       svc.BuildConfig.ContextDir,
					InlineDockerfile: svc.BuildConfig.InlineDockerfile,
					ContextFiles:     svc.BuildConfig.ContextFiles,
					BuildArgs:        svc.BuildConfig.BuildArgs,
					DeployAfterBuild: buildDeployProto(svc, firstReplicaID, imageRef, overlayIP, subnet, gw),
				},
			},
		}
		if err := s.sendCommand(builderNode.ID, cmd); err != nil {
			return nil, err
		}
		return dep, nil
	}

	// Container Image deployment across all selected worker nodes
	for _, node := range targetNodes {
		if err := s.scheduleSingleReplica(svc, dep.ID, node, imageRef); err != nil {
			log.Printf("[master] schedule replica on %s failed: %v", node.ID, err)
		}
	}
	return dep, nil
}

func (s *Server) scheduleSingleReplica(svc *model.Service, deployID string, node *model.Node, imageRef string) error {
	replicaID := fmt.Sprintf("%s-%s", svc.Name, uuid.NewString()[:6])
	overlayIP, subnet, gw, err := s.store.AllocateOverlayIP(node.ID, replicaID)
	if err != nil {
		return err
	}

	s.store.UpdateServiceReplica(svc.ID, &model.Replica{
		ID:        replicaID,
		ServiceID: svc.ID,
		NodeID:    node.ID,
		NodeHost:  node.Hostname,
		Image:     imageRef,
		OverlayIP: overlayIP,
		Status:    "pulling",
		UpdatedAt: time.Now().UTC(),
	})

	s.store.AppendLog(model.LogEntry{
		TargetID:  deployID,
		ServiceID: svc.ID,
		NodeID:    "master",
		Stream:    "system",
		Line:      fmt.Sprintf("[scheduler] scheduled replica %s -> node=%s overlay_ip=%s subnet=%s", replicaID, node.ID, overlayIP, subnet),
	})

	return s.sendCommand(node.ID, &clusterv1.NodeCommand{
		CommandId:    "deploy-" + uuid.NewString()[:8],
		DeploymentId: deployID,
		Payload: &clusterv1.NodeCommand_DeployContainer{
			DeployContainer: buildDeployProto(svc, replicaID, imageRef, overlayIP, subnet, gw),
		},
	})
}

func (s *Server) StopService(svc *model.Service) error {
	for _, inst := range svc.Instances {
		_ = s.sendCommand(inst.NodeID, &clusterv1.NodeCommand{
			CommandId: "stop-" + uuid.NewString()[:8],
			Payload: &clusterv1.NodeCommand_StopContainer{
				StopContainer: &clusterv1.StopContainerCommand{
					ServiceId:   svc.ID,
					ReplicaId:   inst.ID,
					ContainerId: inst.ContainerID,
					OverlayIp:   inst.OverlayIP,
				},
			},
		})
		s.store.ReleaseOverlayIP(inst.OverlayIP)
	}
	svc.Instances = nil
	svc.Status = model.StatusStopped
	return s.store.SaveService(svc)
}

func (s *Server) ScaleService(svc *model.Service, desired int) (*model.Service, error) {
	if desired < 0 {
		desired = 0
	}
	svc.Replicas = desired
	if desired == 0 {
		if err := s.StopService(svc); err != nil {
			return nil, err
		}
		return svc, nil
	}

	current := len(svc.Instances)
	if desired > current {
		delta := desired - current
		nodes, err := s.pickNodesForReplicas(delta, svc.TargetNodeID)
		if err != nil {
			return nil, err
		}
		_ = s.store.SaveService(svc)
		depID := "scale-" + uuid.NewString()[:8]
		for _, n := range nodes {
			_ = s.scheduleSingleReplica(svc, depID, n, svc.Image)
		}
	} else if desired < current {
		toRemove := svc.Instances[desired:]
		for _, inst := range toRemove {
			_ = s.sendCommand(inst.NodeID, &clusterv1.NodeCommand{
				CommandId: "stop-" + uuid.NewString()[:8],
				Payload: &clusterv1.NodeCommand_StopContainer{
					StopContainer: &clusterv1.StopContainerCommand{
						ServiceId:   svc.ID,
						ReplicaId:   inst.ID,
						ContainerId: inst.ContainerID,
						OverlayIp:   inst.OverlayIP,
					},
				},
			})
			s.store.RemoveServiceReplica(svc.ID, inst.ID)
		}
		updated, _ := s.store.GetService(svc.ID)
		updated.Replicas = desired
		_ = s.store.SaveService(updated)
		return updated, nil
	}

	updated, _ := s.store.GetService(svc.ID)
	return updated, nil
}

func (s *Server) handleCommandResult(res *clusterv1.CommandResult) {
	now := time.Now().UTC()
	node, _ := s.store.GetNode(res.NodeId)
	nodeHost := res.NodeId
	if node != nil && node.Hostname != "" {
		nodeHost = node.Hostname
	}

	if res.Success {
		if res.ReplicaId != "" && res.ContainerId != "" {
			s.store.UpdateServiceReplica(res.ServiceId, &model.Replica{
				ID:          res.ReplicaId,
				ServiceID:   res.ServiceId,
				NodeID:      res.NodeId,
				NodeHost:    nodeHost,
				ContainerID: res.ContainerId,
				Image:       res.BuiltImage,
				OverlayIP:   res.OverlayIp,
				Status:      "running",
				PID:         res.Pid,
				Message:     "running",
				UpdatedAt:   now,
			})
		}
		if svc, ok := s.store.GetService(res.ServiceId); ok && svc.Status == model.StatusBuilding {
			svc.Status = model.StatusRunning
			_ = s.store.SaveService(svc)
		}

		// If this was a Dockerfile build with additional replicas queued, fan them out now!
		s.pendingMu.Lock()
		extraNodes := s.pendingExtraNodes[res.DeploymentId]
		delete(s.pendingExtraNodes, res.DeploymentId)
		s.pendingMu.Unlock()

		if len(extraNodes) > 0 {
			if svc, ok := s.store.GetService(res.ServiceId); ok {
				for _, n := range extraNodes {
					_ = s.scheduleSingleReplica(svc, res.DeploymentId, n, res.BuiltImage)
				}
			}
		}

		if res.DeploymentId != "" {
			s.store.UpdateDeployment(res.DeploymentId, func(d *model.Deployment) {
				d.Status = "succeeded"
				d.FinishedAt = &now
			})
			s.store.AppendLog(model.LogEntry{
				TargetID:  res.DeploymentId,
				ServiceID: res.ServiceId,
				NodeID:    res.NodeId,
				Stream:    "system",
				Line:      fmt.Sprintf("[master] replica %s running on %s (overlay_ip=%s, pid=%d)", res.ReplicaId, res.NodeId, res.OverlayIp, res.Pid),
			})
		}
		return
	}

	// Failure path
	if res.ReplicaId != "" {
		s.store.UpdateServiceReplica(res.ServiceId, &model.Replica{
			ID:        res.ReplicaId,
			ServiceID: res.ServiceId,
			NodeID:    res.NodeId,
			NodeHost:  nodeHost,
			OverlayIP: res.OverlayIp,
			Status:    "failed",
			Message:   res.ErrorMessage,
			UpdatedAt: now,
		})
	}
	if svc, ok := s.store.GetService(res.ServiceId); ok {
		svc.Status = model.StatusFailed
		_ = s.store.SaveService(svc)
	}
	if res.DeploymentId != "" {
		s.store.UpdateDeployment(res.DeploymentId, func(d *model.Deployment) {
			d.Status = "failed"
			d.Error = res.ErrorMessage
			d.FinishedAt = &now
		})
		s.store.AppendLog(model.LogEntry{
			TargetID:  res.DeploymentId,
			ServiceID: res.ServiceId,
			NodeID:    res.NodeId,
			Stream:    "stderr",
			Line:      fmt.Sprintf("[master] deployment failed on %s: %s", res.NodeId, res.ErrorMessage),
		})
	}
}

// InspectNodeVXLAN dials the target worker node's WorkerService via gRPC to inspect live VXLAN state.
func (s *Server) InspectNodeVXLAN(ctx context.Context, nodeID string) (*model.VXLANInspection, error) {
	node, ok := s.store.GetNode(nodeID)
	if !ok {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	if node.Role == "master" {
		cfg := s.store.GetClusterConfig()
		peers := s.store.ListNodes()
		insp := &model.VXLANInspection{
			NodeID:         node.ID,
			Driver:         "control-plane",
			BridgeName:     "vexpaas0",
			VXLANInterface: fmt.Sprintf("vxlan.%d", cfg.VNI),
			VNI:            cfg.VNI,
			UDPPort:        cfg.VXLANPort,
			UnderlayIP:     node.UnderlayIP,
			VtepMAC:        node.VtepMAC,
			SubnetCIDR:     node.SubnetCIDR,
			GatewayIP:      node.GatewayIP,
			MTU:            1450,
			FDBEntries:     []model.VXLANFDBEntry{},
			Routes:         []model.VXLANRouteEntry{},
			VethPairs:      []model.VXLANVethEntry{},
		}
		for _, p := range peers {
			if p.ID == node.ID {
				continue
			}
			insp.FDBEntries = append(insp.FDBEntries, model.VXLANFDBEntry{
				MACAddress:    p.VtepMAC,
				DstUnderlayIP: p.UnderlayIP,
				PeerNodeID:    p.ID,
				PeerSubnet:    p.SubnetCIDR,
			})
			insp.Routes = append(insp.Routes, model.VXLANRouteEntry{
				DestinationCIDR: p.SubnetCIDR,
				Gateway:         p.GatewayIP,
				InterfaceName:   insp.VXLANInterface,
				Protocol:        "vxlan-static",
			})
		}
		return insp, nil
	}

	if node.WorkerGRPCAddr == "" {
		return nil, fmt.Errorf("worker %s has no advertised gRPC address", nodeID)
	}

	conn, err := grpc.NewClient(node.WorkerGRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("dial worker %s: %w", node.WorkerGRPCAddr, err)
	}
	defer conn.Close()

	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client := clusterv1.NewWorkerServiceClient(conn)
	resp, err := client.InspectVXLAN(cctx, &clusterv1.InspectVXLANRequest{NodeId: nodeID})
	if err != nil {
		return nil, fmt.Errorf("WorkerService.InspectVXLAN failed: %w", err)
	}

	insp := &model.VXLANInspection{
		NodeID:         resp.NodeId,
		Driver:         resp.Driver,
		BridgeName:     resp.BridgeName,
		VXLANInterface: resp.VxlanInterface,
		VNI:            resp.Vni,
		UDPPort:        resp.UdpPort,
		UnderlayIP:     resp.UnderlayIp,
		VtepMAC:        resp.VtepMac,
		SubnetCIDR:     resp.SubnetCidr,
		GatewayIP:      resp.GatewayIp,
		MTU:            resp.Mtu,
		FDBEntries:     make([]model.VXLANFDBEntry, 0, len(resp.FdbEntries)),
		Routes:         make([]model.VXLANRouteEntry, 0, len(resp.Routes)),
		VethPairs:      make([]model.VXLANVethEntry, 0, len(resp.VethPairs)),
	}
	for _, f := range resp.FdbEntries {
		insp.FDBEntries = append(insp.FDBEntries, model.VXLANFDBEntry{
			MACAddress:    f.MacAddress,
			DstUnderlayIP: f.DstUnderlayIp,
			PeerNodeID:    f.PeerNodeId,
			PeerSubnet:    f.PeerSubnet,
		})
	}
	for _, r := range resp.Routes {
		insp.Routes = append(insp.Routes, model.VXLANRouteEntry{
			DestinationCIDR: r.DestinationCidr,
			Gateway:         r.Gateway,
			InterfaceName:   r.InterfaceName,
			Protocol:        r.Protocol,
		})
	}
	for _, v := range resp.VethPairs {
		insp.VethPairs = append(insp.VethPairs, model.VXLANVethEntry{
			HostVeth:      v.HostVeth,
			ContainerVeth: v.ContainerVeth,
			ReplicaID:     v.ReplicaId,
			OverlayIP:     v.OverlayIp,
			MACAddress:    v.MacAddress,
			NetnsPath:     v.NetnsPath,
		})
	}
	return insp, nil
}

func buildDeployProto(svc *model.Service, replicaID, imageRef, overlayIP, subnet, gw string) *clusterv1.DeployContainerCommand {
	ports := make([]*clusterv1.PortMapping, 0, len(svc.Ports))
	for _, p := range svc.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		ports = append(ports, &clusterv1.PortMapping{
			ContainerPort: p.ContainerPort,
			HostPort:      p.HostPort,
			Protocol:      proto,
		})
	}
	return &clusterv1.DeployContainerCommand{
		ServiceId:     svc.ID,
		ServiceName:   svc.Name,
		ReplicaId:     replicaID,
		Image:         imageRef,
		OverlayIp:     overlayIP,
		SubnetCidr:    subnet,
		GatewayIp:     gw,
		Env:           svc.Env,
		Ports:         ports,
		Command:       svc.Command,
		MemoryLimitMb: svc.MemoryLimitMB,
		CpuLimit:      svc.CPULimit,
	}
}
