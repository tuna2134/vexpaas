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
	"github.com/vexpaas/vexpaas/internal/network/vxlan"
	"github.com/vexpaas/vexpaas/internal/store"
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

// buildWorkspaceNetworksProto computes every workspace's isolated VXLAN spec and remote peer table for targetNodeID.
func (s *Server) buildWorkspaceNetworksProto(targetNodeID string) []*clusterv1.WorkspaceNetwork {
	cfg := s.store.GetClusterConfig()
	targetNode, ok := s.store.GetNode(targetNodeID)
	if !ok {
		return nil
	}
	workspaces := s.store.ListProjects()
	nodes := s.store.ListNodes()

	out := make([]*clusterv1.WorkspaceNetwork, 0, len(workspaces))
	for _, ws := range workspaces {
		nodeSub, nodeGW, err := store.ComputeNodeWorkspaceSubnet(ws, targetNode.SubnetOctet)
		if err != nil {
			continue
		}
		peers := make([]*clusterv1.VXLANPeer, 0, len(nodes))
		for _, n := range nodes {
			if n.ID == targetNodeID {
				continue
			}
			peerSub, peerGW, err := store.ComputeNodeWorkspaceSubnet(ws, n.SubnetOctet)
			if err != nil {
				continue
			}
			peers = append(peers, &clusterv1.VXLANPeer{
				NodeId:     n.ID,
				Hostname:   n.Hostname,
				UnderlayIp: n.UnderlayIP,
				VtepMac:    vxlan.GenerateWorkspaceVtepMAC(n.ID, ws.VNI),
				SubnetCidr: peerSub,
				GatewayIp:  peerGW,
				Vni:        ws.VNI,
				VxlanPort:  cfg.VXLANPort,
			})
		}

		out = append(out, &clusterv1.WorkspaceNetwork{
			WorkspaceId:    ws.ID,
			WorkspaceName:  ws.Name,
			Vni:            ws.VNI,
			VxlanPort:      cfg.VXLANPort,
			NetworkCidr:    ws.NetworkCIDR,
			NodeSubnetCidr: nodeSub,
			NodeGatewayIp:  nodeGW,
			BridgeName:     ws.BridgeName,
			VtepMac:        vxlan.GenerateWorkspaceVtepMAC(targetNodeID, ws.VNI),
			Peers:          peers,
		})
	}
	return out
}

// BroadcastVXLANPeers pushes all isolated workspace VXLAN networks & peer tables to every connected worker.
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
					Vni:        cfg.VNI,
					VxlanPort:  cfg.VXLANPort,
					Peers:      s.buildVXLANPeersProto(id),
					Workspaces: s.buildWorkspaceNetworksProto(id),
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

// DeployService schedules either a container image deployment or a Dockerfile build+deploy inside its workspace's VXLAN.
func (s *Server) DeployService(svc *model.Service, trigger string) (*model.Deployment, error) {
	if svc.Replicas <= 0 {
		svc.Replicas = 1
	}
	if svc.ProjectID == "" {
		svc.ProjectID = "proj-default"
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
					WorkspaceId: svc.ProjectID,
					Vni:         old.VNI,
				},
			},
		})
		s.store.ReleaseOverlayIP(svc.ProjectID, old.OverlayIP)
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
	svc, _ = s.store.GetService(svc.ID)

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
		Line:      fmt.Sprintf("[scheduler] deployment %s initiated for %s (workspace=%s VNI=%d, %s, replicas=%d)", deployID, svc.Name, svc.ProjectID, svc.WorkspaceVNI, svc.SourceType, svc.Replicas),
	})

	if svc.SourceType == model.SourceDockerfile {
		if svc.BuildConfig == nil {
			return nil, fmt.Errorf("build_config is required for dockerfile source")
		}
		builderNode := targetNodes[0]
		firstReplicaID := fmt.Sprintf("%s-%s", svc.Name, uuid.NewString()[:6])
		overlayIP, subnet, gw, vni, err := s.store.AllocateOverlayIP(svc.ProjectID, builderNode.ID, firstReplicaID)
		if err != nil {
			return nil, err
		}

		s.store.UpdateServiceReplica(svc.ID, &model.Replica{
			ID:          firstReplicaID,
			ServiceID:   svc.ID,
			WorkspaceID: svc.ProjectID,
			VNI:         vni,
			NodeID:      builderNode.ID,
			NodeHost:    builderNode.Hostname,
			Image:       imageRef,
			OverlayIP:   overlayIP,
			Status:      "building",
			UpdatedAt:   time.Now().UTC(),
		})

		s.store.AppendLog(model.LogEntry{
			TargetID:  deployID,
			ServiceID: svc.ID,
			NodeID:    "master",
			Stream:    "build",
			Line:      fmt.Sprintf("[scheduler] dispatched Dockerfile build to %s (workspace=%s VNI=%d overlay=%s in %s)", builderNode.ID, svc.ProjectID, vni, overlayIP, subnet),
		})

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
					DeployAfterBuild: buildDeployProto(svc, firstReplicaID, imageRef, overlayIP, subnet, gw, vni),
				},
			},
		}
		if err := s.sendCommand(builderNode.ID, cmd); err != nil {
			return nil, err
		}
		return dep, nil
	}

	for _, node := range targetNodes {
		if err := s.scheduleSingleReplica(svc, dep.ID, node, imageRef); err != nil {
			log.Printf("[master] schedule replica on %s failed: %v", node.ID, err)
		}
	}
	return dep, nil
}

func (s *Server) scheduleSingleReplica(svc *model.Service, deployID string, node *model.Node, imageRef string) error {
	replicaID := fmt.Sprintf("%s-%s", svc.Name, uuid.NewString()[:6])
	overlayIP, subnet, gw, vni, err := s.store.AllocateOverlayIP(svc.ProjectID, node.ID, replicaID)
	if err != nil {
		return err
	}

	s.store.UpdateServiceReplica(svc.ID, &model.Replica{
		ID:          replicaID,
		ServiceID:   svc.ID,
		WorkspaceID: svc.ProjectID,
		VNI:         vni,
		NodeID:      node.ID,
		NodeHost:    node.Hostname,
		Image:       imageRef,
		OverlayIP:   overlayIP,
		Status:      "pulling",
		UpdatedAt:   time.Now().UTC(),
	})

	s.store.AppendLog(model.LogEntry{
		TargetID:  deployID,
		ServiceID: svc.ID,
		NodeID:    "master",
		Stream:    "system",
		Line:      fmt.Sprintf("[scheduler] scheduled replica %s -> node=%s workspace=%s VNI=%d overlay_ip=%s subnet=%s", replicaID, node.ID, svc.ProjectID, vni, overlayIP, subnet),
	})

	return s.sendCommand(node.ID, &clusterv1.NodeCommand{
		CommandId:    "deploy-" + uuid.NewString()[:8],
		DeploymentId: deployID,
		Payload: &clusterv1.NodeCommand_DeployContainer{
			DeployContainer: buildDeployProto(svc, replicaID, imageRef, overlayIP, subnet, gw, vni),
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
					WorkspaceId: svc.ProjectID,
					Vni:         inst.VNI,
				},
			},
		})
		s.store.ReleaseOverlayIP(svc.ProjectID, inst.OverlayIP)
	}
	svc.Instances = nil
	svc.Status = model.StatusStopped
	err := s.store.SaveService(svc)
	go s.ReconcileIngress()
	return err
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
						WorkspaceId: svc.ProjectID,
						Vni:         inst.VNI,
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
				WorkspaceID: res.WorkspaceId,
				VNI:         res.Vni,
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
				Line:      fmt.Sprintf("[master] replica %s running on %s (VNI=%d overlay_ip=%s pid=%d)", res.ReplicaId, res.NodeId, res.Vni, res.OverlayIp, res.Pid),
			})
		}
		go s.ReconcileIngress()
		return
	}

	if res.ReplicaId != "" {
		s.store.UpdateServiceReplica(res.ServiceId, &model.Replica{
			ID:          res.ReplicaId,
			ServiceID:   res.ServiceId,
			WorkspaceID: res.WorkspaceId,
			VNI:         res.Vni,
			NodeID:      res.NodeId,
			NodeHost:    nodeHost,
			OverlayIP:   res.OverlayIp,
			Status:      "failed",
			Message:     res.ErrorMessage,
			UpdatedAt:   now,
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

// InspectNodeVXLAN dials the target worker's WorkerService via gRPC and returns per-workspace VXLAN state.
func (s *Server) InspectNodeVXLAN(ctx context.Context, nodeID string) (*model.VXLANInspection, error) {
	node, ok := s.store.GetNode(nodeID)
	if !ok {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	if node.Role == "master" {
		cfg := s.store.GetClusterConfig()
		wsList := s.store.ListProjects()
		nodes := s.store.ListNodes()

		insp := &model.VXLANInspection{
			NodeID:     node.ID,
			Driver:     "control-plane",
			UnderlayIP: node.UnderlayIP,
			MTU:        1450,
			FDBEntries: []model.VXLANFDBEntry{},
			Routes:     []model.VXLANRouteEntry{},
			VethPairs:  []model.VXLANVethEntry{},
			Workspaces: make([]model.WorkspaceVXLANState, 0, len(wsList)),
		}
		for idx, ws := range wsList {
			sub, gw, err := store.ComputeNodeWorkspaceSubnet(ws, node.SubnetOctet)
			if err != nil {
				continue
			}
			vxName := fmt.Sprintf("vxlan.%d", ws.VNI)
			vtepMAC := vxlan.GenerateWorkspaceVtepMAC(node.ID, ws.VNI)
			wsState := model.WorkspaceVXLANState{
				WorkspaceID:    ws.ID,
				WorkspaceName:  ws.Name,
				BridgeName:     ws.BridgeName,
				VXLANInterface: vxName,
				VNI:            ws.VNI,
				UDPPort:        cfg.VXLANPort,
				VtepMAC:        vtepMAC,
				NetworkCIDR:    ws.NetworkCIDR,
				SubnetCIDR:     sub,
				GatewayIP:      gw,
				MTU:            1450,
				FDBEntries:     []model.VXLANFDBEntry{},
				Routes: []model.VXLANRouteEntry{{
					DestinationCIDR: sub,
					Gateway:         "direct",
					InterfaceName:   ws.BridgeName,
					Protocol:        "kernel",
				}},
				VethPairs: []model.VXLANVethEntry{},
			}
			for _, p := range nodes {
				if p.ID == node.ID {
					continue
				}
				pSub, pGW, err := store.ComputeNodeWorkspaceSubnet(ws, p.SubnetOctet)
				if err != nil {
					continue
				}
				fdb := model.VXLANFDBEntry{
					MACAddress:    vxlan.GenerateWorkspaceVtepMAC(p.ID, ws.VNI),
					DstUnderlayIP: p.UnderlayIP,
					PeerNodeID:    p.ID,
					PeerSubnet:    pSub,
				}
				rt := model.VXLANRouteEntry{
					DestinationCIDR: pSub,
					Gateway:         pGW,
					InterfaceName:   vxName,
					Protocol:        "vxlan-static",
				}
				wsState.FDBEntries = append(wsState.FDBEntries, fdb)
				wsState.Routes = append(wsState.Routes, rt)
				insp.FDBEntries = append(insp.FDBEntries, fdb)
				insp.Routes = append(insp.Routes, rt)
			}
			if idx == 0 {
				insp.BridgeName = wsState.BridgeName
				insp.VXLANInterface = wsState.VXLANInterface
				insp.VNI = wsState.VNI
				insp.UDPPort = wsState.UDPPort
				insp.VtepMAC = wsState.VtepMAC
				insp.SubnetCIDR = wsState.SubnetCIDR
				insp.GatewayIP = wsState.GatewayIP
			}
			insp.Workspaces = append(insp.Workspaces, wsState)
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
		FDBEntries:     protoFDBToModel(resp.FdbEntries),
		Routes:         protoRoutesToModel(resp.Routes),
		VethPairs:      protoVethsToModel(resp.VethPairs),
		Workspaces:     make([]model.WorkspaceVXLANState, 0, len(resp.Workspaces)),
	}
	for _, w := range resp.Workspaces {
		insp.Workspaces = append(insp.Workspaces, model.WorkspaceVXLANState{
			WorkspaceID:    w.WorkspaceId,
			WorkspaceName:  w.WorkspaceName,
			BridgeName:     w.BridgeName,
			VXLANInterface: w.VxlanInterface,
			VNI:            w.Vni,
			UDPPort:        w.UdpPort,
			VtepMAC:        w.VtepMac,
			NetworkCIDR:    w.NetworkCidr,
			SubnetCIDR:     w.SubnetCidr,
			GatewayIP:      w.GatewayIp,
			MTU:            w.Mtu,
			FDBEntries:     protoFDBToModel(w.FdbEntries),
			Routes:         protoRoutesToModel(w.Routes),
			VethPairs:      protoVethsToModel(w.VethPairs),
		})
	}
	return insp, nil
}

func protoFDBToModel(in []*clusterv1.FDBEntry) []model.VXLANFDBEntry {
	out := make([]model.VXLANFDBEntry, 0, len(in))
	for _, f := range in {
		out = append(out, model.VXLANFDBEntry{
			MACAddress:    f.MacAddress,
			DstUnderlayIP: f.DstUnderlayIp,
			PeerNodeID:    f.PeerNodeId,
			PeerSubnet:    f.PeerSubnet,
		})
	}
	return out
}

func protoRoutesToModel(in []*clusterv1.RouteEntry) []model.VXLANRouteEntry {
	out := make([]model.VXLANRouteEntry, 0, len(in))
	for _, r := range in {
		out = append(out, model.VXLANRouteEntry{
			DestinationCIDR: r.DestinationCidr,
			Gateway:         r.Gateway,
			InterfaceName:   r.InterfaceName,
			Protocol:        r.Protocol,
		})
	}
	return out
}

func protoVethsToModel(in []*clusterv1.VethEntry) []model.VXLANVethEntry {
	out := make([]model.VXLANVethEntry, 0, len(in))
	for _, v := range in {
		out = append(out, model.VXLANVethEntry{
			HostVeth:      v.HostVeth,
			ContainerVeth: v.ContainerVeth,
			ReplicaID:     v.ReplicaId,
			OverlayIP:     v.OverlayIp,
			MACAddress:    v.MacAddress,
			NetnsPath:     v.NetnsPath,
			WorkspaceID:   v.WorkspaceId,
			VNI:           v.Vni,
		})
	}
	return out
}

func buildDeployProto(svc *model.Service, replicaID, imageRef, overlayIP, subnet, gw string, vni uint32) *clusterv1.DeployContainerCommand {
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
		WorkspaceId:   svc.ProjectID,
		Vni:           vni,
	}
}
