package worker

import (
	"context"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
	"github.com/vexpaas/vexpaas/internal/model"
)

// workerGRPCServer exposes WorkerService for direct Master -> Worker RPCs
// (per-workspace VXLAN state inspection, on-demand container log retrieval, health checks).
type workerGRPCServer struct {
	clusterv1.UnimplementedWorkerServiceServer
	agent *Agent
}

func (s *workerGRPCServer) InspectVXLAN(ctx context.Context, req *clusterv1.InspectVXLANRequest) (*clusterv1.InspectVXLANResponse, error) {
	insp := s.agent.vxlan.Inspect()
	resp := &clusterv1.InspectVXLANResponse{
		NodeId:         insp.NodeID,
		Driver:         insp.Driver,
		BridgeName:     insp.BridgeName,
		VxlanInterface: insp.VXLANInterface,
		Vni:            insp.VNI,
		UdpPort:        insp.UDPPort,
		UnderlayIp:     insp.UnderlayIP,
		VtepMac:        insp.VtepMAC,
		SubnetCidr:     insp.SubnetCIDR,
		GatewayIp:      insp.GatewayIP,
		Mtu:            insp.MTU,
		FdbEntries:     modelFDBToProto(insp.FDBEntries),
		Routes:         modelRoutesToProto(insp.Routes),
		VethPairs:      modelVethsToProto(insp.VethPairs),
		Workspaces:     make([]*clusterv1.WorkspaceVXLANState, 0, len(insp.Workspaces)),
	}
	for _, w := range insp.Workspaces {
		if req.WorkspaceId != "" && w.WorkspaceID != req.WorkspaceId {
			continue
		}
		resp.Workspaces = append(resp.Workspaces, &clusterv1.WorkspaceVXLANState{
			WorkspaceId:    w.WorkspaceID,
			WorkspaceName:  w.WorkspaceName,
			BridgeName:     w.BridgeName,
			VxlanInterface: w.VXLANInterface,
			Vni:            w.VNI,
			UdpPort:        w.UDPPort,
			VtepMac:        w.VtepMAC,
			NetworkCidr:    w.NetworkCIDR,
			SubnetCidr:     w.SubnetCIDR,
			GatewayIp:      w.GatewayIP,
			Mtu:            w.MTU,
			FdbEntries:     modelFDBToProto(w.FDBEntries),
			Routes:         modelRoutesToProto(w.Routes),
			VethPairs:      modelVethsToProto(w.VethPairs),
		})
	}
	return resp, nil
}

func modelFDBToProto(in []model.VXLANFDBEntry) []*clusterv1.FDBEntry {
	out := make([]*clusterv1.FDBEntry, 0, len(in))
	for _, f := range in {
		out = append(out, &clusterv1.FDBEntry{
			MacAddress:    f.MACAddress,
			DstUnderlayIp: f.DstUnderlayIP,
			PeerNodeId:    f.PeerNodeID,
			PeerSubnet:    f.PeerSubnet,
		})
	}
	return out
}

func modelRoutesToProto(in []model.VXLANRouteEntry) []*clusterv1.RouteEntry {
	out := make([]*clusterv1.RouteEntry, 0, len(in))
	for _, r := range in {
		out = append(out, &clusterv1.RouteEntry{
			DestinationCidr: r.DestinationCIDR,
			Gateway:         r.Gateway,
			InterfaceName:   r.InterfaceName,
			Protocol:        r.Protocol,
		})
	}
	return out
}

func modelVethsToProto(in []model.VXLANVethEntry) []*clusterv1.VethEntry {
	out := make([]*clusterv1.VethEntry, 0, len(in))
	for _, v := range in {
		out = append(out, &clusterv1.VethEntry{
			HostVeth:      v.HostVeth,
			ContainerVeth: v.ContainerVeth,
			ReplicaId:     v.ReplicaID,
			OverlayIp:     v.OverlayIP,
			MacAddress:    v.MACAddress,
			NetnsPath:     v.NetnsPath,
			WorkspaceId:   v.WorkspaceID,
			Vni:           v.VNI,
		})
	}
	return out
}

func (s *workerGRPCServer) GetContainerLogs(req *clusterv1.GetContainerLogsRequest, stream clusterv1.WorkerService_GetContainerLogsServer) error {
	tail := int(req.Tail)
	if tail <= 0 {
		tail = 100
	}
	lines := s.agent.runtime.GetLogs(req.ReplicaId, tail)
	for _, l := range lines {
		if err := stream.Send(&clusterv1.LogChunk{
			TargetId:        req.ReplicaId,
			NodeId:          s.agent.cfg.NodeID,
			Stream:          l.Stream,
			Line:            l.Line,
			TimestampUnixMs: l.TimestampMs,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *workerGRPCServer) HealthCheck(ctx context.Context, req *clusterv1.HealthCheckRequest) (*clusterv1.HealthCheckResponse, error) {
	return &clusterv1.HealthCheckResponse{
		NodeId:        s.agent.cfg.NodeID,
		Healthy:       true,
		RuntimeDriver: s.agent.runtime.Driver(),
		VxlanDriver:   s.agent.vxlan.Driver(),
	}, nil
}
