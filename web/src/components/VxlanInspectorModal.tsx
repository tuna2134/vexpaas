"use client";

import { useEffect, useState } from "react";
import {
  Box,
  Button,
  Code,
  Flex,
  Heading,
  HStack,
  Spinner,
  Text,
  VStack,
} from "@chakra-ui/react";
import { Network, RefreshCw, X } from "lucide-react";
import { api } from "@/lib/api";
import type { VXLANInspection, WorkspaceVXLANState } from "@/lib/types";

interface VxlanInspectorModalProps {
  nodeId: string | null;
  onClose: () => void;
}

export function VxlanInspectorModal({ nodeId, onClose }: VxlanInspectorModalProps) {
  const [data, setData] = useState<VXLANInspection | null>(null);
  const [selectedWsId, setSelectedWsId] = useState<string>("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = async (id: string) => {
    setLoading(true);
    setError(null);
    try {
      const insp = await api.inspectVXLAN(id);
      setData(insp);
      if (insp.workspaces && insp.workspaces.length > 0) {
        setSelectedWsId((prev) =>
          insp.workspaces?.some((w) => w.workspace_id === prev)
            ? prev
            : insp.workspaces![0].workspace_id
        );
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to inspect VXLAN");
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (nodeId) {
      load(nodeId);
    } else {
      setData(null);
      setSelectedWsId("");
    }
  }, [nodeId]);

  if (!nodeId) return null;

  const workspaces: WorkspaceVXLANState[] = data?.workspaces || [];
  const activeWs =
    workspaces.find((w) => w.workspace_id === selectedWsId) || workspaces[0] || null;

  const bridgeName = activeWs ? activeWs.bridge_name : data?.bridge_name || "";
  const vxlanIface = activeWs ? activeWs.vxlan_interface : data?.vxlan_interface || "";
  const vni = activeWs ? activeWs.vni : data?.vni || 4200;
  const udpPort = activeWs ? activeWs.udp_port : data?.udp_port || 4789;
  const vtepMac = activeWs ? activeWs.vtep_mac : data?.vtep_mac || "";
  const subnetCidr = activeWs ? activeWs.subnet_cidr : data?.subnet_cidr || "";
  const gatewayIp = activeWs ? activeWs.gateway_ip : data?.gateway_ip || "";
  const mtu = activeWs ? activeWs.mtu : data?.mtu || 1450;
  const fdbEntries = activeWs ? activeWs.fdb_entries : data?.fdb_entries || [];
  const routes = activeWs ? activeWs.routes : data?.routes || [];
  const vethPairs = activeWs ? activeWs.veth_pairs : data?.veth_pairs || [];

  return (
    <Flex
      position="fixed"
      inset={0}
      zIndex={1000}
      bg="rgba(4, 7, 12, 0.78)"
      backdropFilter="blur(4px)"
      align="center"
      justify="center"
      p={4}
      onClick={onClose}
    >
      <Box
        w="full"
        maxW="920px"
        maxH="88vh"
        overflowY="auto"
        bg="#111622"
        border="1px solid #2A3852"
        borderRadius="xl"
        p={6}
        boxShadow="0 24px 64px rgba(0,0,0,0.65)"
        onClick={(e) => e.stopPropagation()}
      >
        <Flex justify="space-between" align="center" mb={4}>
          <HStack gap={2.5}>
            <Network size={20} color="#38BDF8" />
            <Box>
              <Heading as="h3" size="md" color="#F8FAFC">
                VXLAN Data Plane Inspector — {nodeId}
              </Heading>
              <Text fontSize="xs" color="#94A3B8">
                Live per-workspace state fetched via gRPC <Code fontSize="11px" bg="#0B0E14" color="#38BDF8">WorkerService.InspectVXLAN</Code>
              </Text>
            </Box>
          </HStack>
          <HStack gap={2}>
            <Button
              size="xs"
              variant="outline"
              borderColor="#2B3B59"
              color="#CBD5E1"
              onClick={() => load(nodeId)}
            >
              <RefreshCw size={13} />
              Refresh
            </Button>
            <Button size="xs" variant="ghost" color="#94A3B8" onClick={onClose}>
              <X size={16} />
            </Button>
          </HStack>
        </Flex>

        {/* Workspace VNI Switcher */}
        {workspaces.length > 0 && (
          <HStack gap={1.5} mb={4} wrap="wrap">
            {workspaces.map((ws) => {
              const active = activeWs?.workspace_id === ws.workspace_id;
              return (
                <Button
                  key={ws.workspace_id}
                  size="xs"
                  bg={active ? "#172338" : "#0B0E14"}
                  color={active ? "#38BDF8" : "#94A3B8"}
                  border="1px solid"
                  borderColor={active ? "#38BDF8" : "#1E283B"}
                  _hover={{ color: "#F8FAFC" }}
                  onClick={() => setSelectedWsId(ws.workspace_id)}
                >
                  {ws.workspace_name} · VNI {ws.vni} ({ws.network_cidr})
                </Button>
              );
            })}
          </HStack>
        )}

        {loading && !data ? (
          <Flex py={12} justify="center" align="center" gap={3}>
            <Spinner color="#38BDF8" size="sm" />
            <Text fontSize="sm" color="#94A3B8">Querying worker VXLAN kernel / netlink state via gRPC...</Text>
          </Flex>
        ) : error ? (
          <Box p={4} bg="rgba(244, 63, 94, 0.1)" border="1px solid rgba(244, 63, 94, 0.35)" borderRadius="md" color="#FB7185" fontSize="sm">
            {error}
          </Box>
        ) : data ? (
          <VStack align="stretch" gap={5}>
            {/* Flat Interface Definition Strip */}
            <Flex
              wrap="wrap"
              gap={5}
              py={3}
              borderTop="1px solid #1E283B"
              borderBottom="1px solid #1E283B"
              fontSize="xs"
              fontFamily="var(--font-mono)"
            >
              <MetaPair label="Driver" value={data.driver} />
              <MetaPair label="VXLAN" value={`${vxlanIface} (VNI ${vni}, UDP :${udpPort})`} />
              <MetaPair label="Bridge" value={`${bridgeName} · MTU ${mtu}`} />
              <MetaPair label="Underlay" value={data.underlay_ip} />
              <MetaPair label="VTEP MAC" value={vtepMac} />
              <MetaPair label="Subnet / GW" value={`${subnetCidr} (${gatewayIp})`} accent />
            </Flex>

            {/* L2 FDB Table */}
            <Box>
              <Text fontSize="xs" fontWeight="700" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={2}>
                L2 Forwarding Database (FDB) — {fdbEntries.length} Remote Peers (VNI {vni})
              </Text>
              <Box bg="#0B0E14" border="1px solid #1E283B" borderRadius="md" overflowX="auto">
                <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)">
                  <Box as="thead" bg="#141B29" color="#94A3B8" textAlign="left">
                    <Box as="tr">
                      <Box as="th" p={2.5}>Peer Node</Box>
                      <Box as="th" p={2.5}>Remote VTEP MAC</Box>
                      <Box as="th" p={2.5}>Dst Underlay IP</Box>
                      <Box as="th" p={2.5}>Remote Workspace Subnet</Box>
                    </Box>
                  </Box>
                  <Box as="tbody" color="#E2E8F0">
                    {fdbEntries.length === 0 ? (
                      <tr><td colSpan={4} style={{ padding: "12px", color: "#64748B" }}>No remote VTEP peers</td></tr>
                    ) : (
                      fdbEntries.map((f, i) => (
                        <Box as="tr" key={i} borderTop="1px solid #192233">
                          <Box as="td" p={2.5} fontWeight="600">{f.peer_node_id}</Box>
                          <Box as="td" p={2.5} color="#CBD5E1">{f.mac_address}</Box>
                          <Box as="td" p={2.5} color="#34D399">{f.dst_underlay_ip}</Box>
                          <Box as="td" p={2.5} color="#38BDF8">{f.peer_subnet}</Box>
                        </Box>
                      ))
                    )}
                  </Box>
                </Box>
              </Box>
            </Box>

            {/* L3 Overlay Routes */}
            <Box>
              <Text fontSize="xs" fontWeight="700" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={2}>
                L3 Overlay Routing Table ({routes.length})
              </Text>
              <Box bg="#0B0E14" border="1px solid #1E283B" borderRadius="md" overflowX="auto">
                <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)">
                  <Box as="thead" bg="#141B29" color="#94A3B8" textAlign="left">
                    <Box as="tr">
                      <Box as="th" p={2.5}>Destination CIDR</Box>
                      <Box as="th" p={2.5}>Gateway</Box>
                      <Box as="th" p={2.5}>Interface</Box>
                      <Box as="th" p={2.5}>Protocol</Box>
                    </Box>
                  </Box>
                  <Box as="tbody" color="#E2E8F0">
                    {routes.map((r, i) => (
                      <Box as="tr" key={i} borderTop="1px solid #192233">
                        <Box as="td" p={2.5} color="#38BDF8">{r.destination_cidr}</Box>
                        <Box as="td" p={2.5}>{r.gateway}</Box>
                        <Box as="td" p={2.5} color="#FBBF24">{r.interface_name}</Box>
                        <Box as="td" p={2.5} color="#94A3B8">{r.protocol}</Box>
                      </Box>
                    ))}
                  </Box>
                </Box>
              </Box>
            </Box>

            {/* Container Veth & Network Namespaces */}
            <Box>
              <Text fontSize="xs" fontWeight="700" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={2}>
                Container veth Pairs on {bridgeName} ({vethPairs.length})
              </Text>
              <Box bg="#0B0E14" border="1px solid #1E283B" borderRadius="md" overflowX="auto">
                <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)">
                  <Box as="thead" bg="#141B29" color="#94A3B8" textAlign="left">
                    <Box as="tr">
                      <Box as="th" p={2.5}>Replica</Box>
                      <Box as="th" p={2.5}>Host ↔ Container</Box>
                      <Box as="th" p={2.5}>Overlay IP</Box>
                      <Box as="th" p={2.5}>MAC</Box>
                      <Box as="th" p={2.5}>Netns Path</Box>
                    </Box>
                  </Box>
                  <Box as="tbody" color="#E2E8F0">
                    {vethPairs.length === 0 ? (
                      <tr><td colSpan={5} style={{ padding: "12px", color: "#64748B" }}>No containers attached in this workspace on this node</td></tr>
                    ) : (
                      vethPairs.map((v, i) => (
                        <Box as="tr" key={i} borderTop="1px solid #192233">
                          <Box as="td" p={2.5} fontWeight="600">{v.replica_id}</Box>
                          <Box as="td" p={2.5}>{v.host_veth} ↔ {v.container_veth}</Box>
                          <Box as="td" p={2.5} color="#34D399">{v.overlay_ip}</Box>
                          <Box as="td" p={2.5} color="#94A3B8">{v.mac_address}</Box>
                          <Box as="td" p={2.5} color="#94A3B8">{v.netns_path}</Box>
                        </Box>
                      ))
                    )}
                  </Box>
                </Box>
              </Box>
            </Box>
          </VStack>
        ) : null}
      </Box>
    </Flex>
  );
}

function MetaPair({ label, value, accent }: { label: string; value: string; accent?: boolean }) {
  return (
    <Box>
      <Text fontSize="10px" color="#64748B" textTransform="uppercase" letterSpacing="0.06em">
        {label}
      </Text>
      <Text fontSize="xs" fontWeight="600" color={accent ? "#38BDF8" : "#E2E8F0"} mt={0.5}>
        {value}
      </Text>
    </Box>
  );
}
