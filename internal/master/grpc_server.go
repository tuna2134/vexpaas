package master

import (
	"context"
	"fmt"
	"io"
	"log"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
	"github.com/vexpaas/vexpaas/internal/model"
)

type controlPlaneServer struct {
	clusterv1.UnimplementedControlPlaneServiceServer
	master *Server
}

func (s *controlPlaneServer) RegisterNode(ctx context.Context, req *clusterv1.RegisterNodeRequest) (*clusterv1.RegisterNodeResponse, error) {
	cfg := s.master.store.GetClusterConfig()
	if cfg.JoinToken != "" && req.JoinToken != cfg.JoinToken {
		return nil, status.Errorf(codes.Unauthenticated, "invalid cluster join token")
	}
	if req.NodeId == "" {
		return nil, status.Errorf(codes.InvalidArgument, "node_id is required")
	}

	var res model.NodeResources
	if req.Resources != nil {
		res = model.NodeResources{
			CPUCores:        req.Resources.CpuCores,
			MemoryTotalMB:   req.Resources.MemoryTotalMb,
			MemoryUsedMB:    req.Resources.MemoryUsedMb,
			CPUUsagePercent: req.Resources.CpuUsagePercent,
			DiskTotalGB:     req.Resources.DiskTotalGb,
			DiskUsedGB:      req.Resources.DiskUsedGb,
		}
	}

	node, err := s.master.store.RegisterNode(&model.Node{
		ID:             req.NodeId,
		Hostname:       req.Hostname,
		Role:           "worker",
		UnderlayIP:     req.UnderlayIp,
		WorkerGRPCAddr: req.WorkerGrpcAddr,
		VtepMAC:        req.VtepMac,
		RuntimeDriver:  req.RuntimeDriver,
		VXLANDriver:    req.VxlanDriver,
		BuilderDriver:  req.BuilderDriver,
		Resources:      res,
		Labels:         req.Labels,
	})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "register node: %v", err)
	}

	log.Printf("[master] node %s (%s) joined cluster -> VXLAN subnet=%s gw=%s vtep=%s",
		node.ID, node.UnderlayIP, node.SubnetCIDR, node.GatewayIP, node.VtepMAC)

	peers := s.master.buildVXLANPeersProto(node.ID)
	workspaces := s.master.buildWorkspaceNetworksProto(node.ID)

	// Fan out updated per-workspace VXLAN peer tables to all connected workers asynchronously
	go s.master.BroadcastVXLANPeers()

	return &clusterv1.RegisterNodeResponse{
		NodeId:          node.ID,
		ClusterCidr:     cfg.ClusterCIDR,
		AllocatedSubnet: node.SubnetCIDR,
		GatewayIp:       node.GatewayIP,
		Vni:             cfg.VNI,
		VxlanPort:       cfg.VXLANPort,
		Peers:           peers,
		VtepMac:         node.VtepMAC,
		Workspaces:      workspaces,
	}, nil
}

func (s *controlPlaneServer) Heartbeat(ctx context.Context, req *clusterv1.HeartbeatRequest) (*clusterv1.HeartbeatResponse, error) {
	var res model.NodeResources
	if req.Resources != nil {
		res = model.NodeResources{
			CPUCores:        req.Resources.CpuCores,
			MemoryTotalMB:   req.Resources.MemoryTotalMb,
			MemoryUsedMB:    req.Resources.MemoryUsedMb,
			CPUUsagePercent: req.Resources.CpuUsagePercent,
			DiskTotalGB:     req.Resources.DiskTotalGb,
			DiskUsedGB:      req.Resources.DiskUsedGb,
		}
	}
	if err := s.master.store.UpdateHeartbeat(req.NodeId, res, req.VxlanFdbEntries, req.VxlanVethCount); err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}

	node, _ := s.master.store.GetNode(req.NodeId)
	nodeHost := req.NodeId
	if node != nil && node.Hostname != "" {
		nodeHost = node.Hostname
	}

	for _, c := range req.Containers {
		s.master.store.UpdateServiceReplica(c.ServiceId, &model.Replica{
			ID:          c.ReplicaId,
			ServiceID:   c.ServiceId,
			WorkspaceID: c.WorkspaceId,
			VNI:         c.Vni,
			NodeID:      req.NodeId,
			NodeHost:    nodeHost,
			ContainerID: c.ContainerId,
			Image:       c.Image,
			OverlayIP:   c.OverlayIp,
			Status:      c.Status,
			PID:         c.Pid,
			CPUPercent:  c.CpuPercent,
			MemoryMB:    c.MemoryMb,
			Message:     c.Message,
			UpdatedAt:   time.Now().UTC(),
		})
	}

	return &clusterv1.HeartbeatResponse{
		Ok:             true,
		ServerTimeUnix: time.Now().Unix(),
	}, nil
}

func (s *controlPlaneServer) WatchCommands(req *clusterv1.WatchCommandsRequest, stream clusterv1.ControlPlaneService_WatchCommandsServer) error {
	nodeID := req.NodeId
	if nodeID == "" {
		return status.Error(codes.InvalidArgument, "node_id is required")
	}

	ch := s.master.registerWorkerStream(nodeID)
	defer s.master.unregisterWorkerStream(nodeID, ch)

	log.Printf("[master] WatchCommands stream opened for node %s", nodeID)

	// Immediately sync all per-workspace VXLAN networks when stream connects
	cfg := s.master.store.GetClusterConfig()
	_ = stream.Send(&clusterv1.NodeCommand{
		CommandId: fmt.Sprintf("vxlan-init-%d", time.Now().UnixNano()),
		Payload: &clusterv1.NodeCommand_SyncVxlanPeers{
			SyncVxlanPeers: &clusterv1.SyncVXLANPeersCommand{
				Vni:        cfg.VNI,
				VxlanPort:  cfg.VXLANPort,
				Peers:      s.master.buildVXLANPeersProto(nodeID),
				Workspaces: s.master.buildWorkspaceNetworksProto(nodeID),
			},
		},
	})

	for {
		select {
		case <-stream.Context().Done():
			log.Printf("[master] WatchCommands stream closed for node %s", nodeID)
			return stream.Context().Err()
		case cmd, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(cmd); err != nil {
				return err
			}
		}
	}
}

func (s *controlPlaneServer) ReportCommandResult(ctx context.Context, res *clusterv1.CommandResult) (*clusterv1.Ack, error) {
	s.master.handleCommandResult(res)
	return &clusterv1.Ack{Ok: true}, nil
}

func (s *controlPlaneServer) StreamBuildLogs(stream clusterv1.ControlPlaneService_StreamBuildLogsServer) error {
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return stream.SendAndClose(&clusterv1.Ack{Ok: true})
		}
		if err != nil {
			return err
		}
		s.master.store.AppendLog(model.LogEntry{
			TargetID:    chunk.TargetId,
			ServiceID:   chunk.ServiceId,
			NodeID:      chunk.NodeId,
			Stream:      chunk.Stream,
			Line:        chunk.Line,
			TimestampMs: chunk.TimestampUnixMs,
		})
	}
}

func (s *controlPlaneServer) StreamContainerLogs(stream clusterv1.ControlPlaneService_StreamContainerLogsServer) error {
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return stream.SendAndClose(&clusterv1.Ack{Ok: true})
		}
		if err != nil {
			return err
		}
		s.master.store.AppendLog(model.LogEntry{
			TargetID:    chunk.TargetId,
			ServiceID:   chunk.ServiceId,
			NodeID:      chunk.NodeId,
			Stream:      chunk.Stream,
			Line:        chunk.Line,
			TimestampMs: chunk.TimestampUnixMs,
		})
	}
}
