package worker

import (
	"context"

	clusterv1 "github.com/vexpaas/vexpaas/gen/cluster/v1"
)

// workerGRPCServer exposes WorkerService for direct Master -> Worker RPCs
// (VXLAN state inspection, on-demand container log retrieval, health checks).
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
	}
	for _, f := range insp.FDBEntries {
		resp.FdbEntries = append(resp.FdbEntries, &clusterv1.FDBEntry{
			MacAddress:    f.MACAddress,
			DstUnderlayIp: f.DstUnderlayIP,
			PeerNodeId:    f.PeerNodeID,
			PeerSubnet:    f.PeerSubnet,
		})
	}
	for _, r := range insp.Routes {
		resp.Routes = append(resp.Routes, &clusterv1.RouteEntry{
			DestinationCidr: r.DestinationCIDR,
			Gateway:         r.Gateway,
			InterfaceName:   r.InterfaceName,
			Protocol:        r.Protocol,
		})
	}
	for _, v := range insp.VethPairs {
		resp.VethPairs = append(resp.VethPairs, &clusterv1.VethEntry{
			HostVeth:      v.HostVeth,
			ContainerVeth: v.ContainerVeth,
			ReplicaId:     v.ReplicaID,
			OverlayIp:     v.OverlayIP,
			MacAddress:    v.MACAddress,
			NetnsPath:     v.NetnsPath,
		})
	}
	return resp, nil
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
