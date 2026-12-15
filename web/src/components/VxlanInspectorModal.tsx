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
import type { VXLANInspection } from "@/lib/types";

interface VxlanInspectorModalProps {
  nodeId: string | null;
  onClose: () => void;
}

export function VxlanInspectorModal({ nodeId, onClose }: VxlanInspectorModalProps) {
  const [data, setData] = useState<VXLANInspection | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = async (id: string) => {
    setLoading(true);
    setError(null);
    try {
      const insp = await api.inspectVXLAN(id);
      setData(insp);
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
    }
  }, [nodeId]);

  if (!nodeId) return null;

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
        maxW="900px"
        maxH="88vh"
        overflowY="auto"
        bg="#111622"
        border="1px solid #2A3852"
        borderRadius="xl"
        p={6}
        boxShadow="0 24px 64px rgba(0,0,0,0.65)"
        onClick={(e) => e.stopPropagation()}
      >
        <Flex justify="space-between" align="center" mb={5}>
          <HStack gap={2.5}>
            <Network size={20} color="#38BDF8" />
            <Box>
              <Heading as="h3" size="md" color="#F8FAFC">
                VXLAN Data Plane Inspector — {nodeId}
              </Heading>
              <Text fontSize="xs" color="#94A3B8">
                Live state fetched via gRPC <Code fontSize="11px" bg="#0B0E14" color="#38BDF8">WorkerService.InspectVXLAN</Code>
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
              <MetaPair label="VXLAN" value={`${data.vxlan_interface} (VNI ${data.vni}, UDP :${data.udp_port})`} />
              <MetaPair label="Bridge" value={`${data.bridge_name} · MTU ${data.mtu}`} />
              <MetaPair label="Underlay" value={data.underlay_ip} />
              <MetaPair label="VTEP MAC" value={data.vtep_mac} />
              <MetaPair label="Subnet / GW" value={`${data.subnet_cidr} (${data.gateway_ip})`} accent />
            </Flex>

            {/* L2 FDB Table */}
            <Box>
              <Text fontSize="xs" fontWeight="700" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={2}>
                L2 Forwarding Database (FDB) — {data.fdb_entries.length} Remote Peers
              </Text>
              <Box bg="#0B0E14" border="1px solid #1E283B" borderRadius="md" overflowX="auto">
                <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)">
                  <Box as="thead" bg="#141B29" color="#94A3B8" textAlign="left">
                    <Box as="tr">
                      <Box as="th" p={2.5}>Peer Node</Box>
                      <Box as="th" p={2.5}>Remote VTEP MAC</Box>
                      <Box as="th" p={2.5}>Dst Underlay IP</Box>
                      <Box as="th" p={2.5}>Remote Subnet</Box>
                    </Box>
                  </Box>
                  <Box as="tbody" color="#E2E8F0">
                    {data.fdb_entries.length === 0 ? (
                      <tr><td colSpan={4} style={{ padding: "12px", color: "#64748B" }}>No remote VTEP peers</td></tr>
                    ) : (
                      data.fdb_entries.map((f, i) => (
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
                L3 Overlay Routing Table ({data.routes.length})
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
                    {data.routes.map((r, i) => (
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
                Container veth Pairs &amp; Network Namespaces ({data.veth_pairs.length})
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
                    {data.veth_pairs.length === 0 ? (
                      <tr><td colSpan={5} style={{ padding: "12px", color: "#64748B" }}>No containers attached on this node</td></tr>
                    ) : (
                      data.veth_pairs.map((v, i) => (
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
