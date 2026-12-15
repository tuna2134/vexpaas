"use client";

import {
  Box,
  Button,
  Code,
  Flex,
  Heading,
  HStack,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  ArrowUpRight,
  Container,
  FileCode2,
  Network,
} from "lucide-react";
import type { ClusterNode, ClusterSummary, Deployment, Project, Service } from "@/lib/types";
import { StatusBadge } from "./StatusBadge";

interface TopologyViewProps {
  cluster: ClusterSummary | null;
  nodes: ClusterNode[];
  projects: Project[];
  services: Service[];
  deployments: Deployment[];
  onInspectVXLAN: (nodeId: string) => void;
  onSelectService: (svc: Service) => void;
  onOpenCreateService: () => void;
}

export function TopologyView({
  cluster,
  nodes,
  projects,
  services,
  deployments,
  onInspectVXLAN,
  onSelectService,
  onOpenCreateService,
}: TopologyViewProps) {
  const replicasByNode = new Map<
    string,
    { service: Service; overlayIp: string; vni?: number; replicaId: string; status: string }[]
  >();
  for (const svc of services) {
    for (const inst of svc.instances || []) {
      const list = replicasByNode.get(inst.node_id) || [];
      list.push({
        service: svc,
        overlayIp: inst.overlay_ip,
        vni: inst.vni || svc.workspace_vni,
        replicaId: inst.id,
        status: inst.status,
      });
      replicasByNode.set(inst.node_id, list);
    }
  }

  return (
    <VStack align="stretch" gap={8}>
      {/* Page Header */}
      <Flex
        justify="space-between"
        align={{ base: "flex-start", md: "flex-end" }}
        direction={{ base: "column", md: "row" }}
        gap={3}
        pb={5}
        borderBottom="1px solid #1A2233"
      >
        <Box>
          <Heading as="h1" size="xl" fontWeight="700" letterSpacing="-0.02em" color="#F8FAFC">
            {cluster?.config.cluster_name || "vexpaas-cluster"}
          </Heading>
          <Text fontSize="sm" color="#7E8FA8" mt={1}>
            gRPC control plane · per-workspace isolated VXLAN overlays · containerd runtime
          </Text>
        </Box>
        <Button
          size="sm"
          bg="#0284C7"
          color="white"
          _hover={{ bg: "#0369A1" }}
          onClick={onOpenCreateService}
        >
          Deploy Application
        </Button>
      </Flex>

      {/* Flat Inline Metrics Strip (No Cards) */}
      <Flex
        wrap="wrap"
        gap={{ base: 6, md: 0 }}
        pb={6}
        borderBottom="1px solid #1A2233"
      >
        <StatItem
          label="Workers Online"
          value={`${cluster?.online_workers ?? 0} / ${cluster?.total_workers ?? 0}`}
          sub="gRPC WatchCommands"
        />
        <StatItem
          label="Workspace VXLANs"
          value={`${projects.length}`}
          sub={projects.map((p) => `VNI ${p.vni}`).join(" · ") || "VNI 4200"}
          withDivider
        />
        <StatItem
          label="Services"
          value={`${cluster?.running_services ?? 0} / ${cluster?.total_services ?? 0}`}
          sub="Running / Total"
          withDivider
        />
        <StatItem
          label="Containers"
          value={`${cluster?.running_replicas ?? 0}`}
          sub={`UDP :${cluster?.config.vxlan_port ?? 4789} · MTU 1450`}
          withDivider
        />
      </Flex>

      {/* VXLAN Mesh & Node Placement Table (Flat Ledger, Zero Nested Cards) */}
      <Box>
        <Flex justify="space-between" align="baseline" mb={3} wrap="wrap" gap={2}>
          <HStack gap={2}>
            <Network size={16} color="#38BDF8" />
            <Heading as="h2" size="md" fontWeight="600" color="#F8FAFC">
              VXLAN Mesh &amp; Placement
            </Heading>
          </HStack>
          <Text fontSize="xs" fontFamily="var(--font-mono)" color="#64748B">
            {projects.length} isolated VXLAN overlay{projects.length === 1 ? "" : "s"} · gRPC {cluster?.master_grpc_addr}
          </Text>
        </Flex>

        <Box overflowX="auto" borderTop="1px solid #1A2233">
          <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
            <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
              <Box as="tr" borderBottom="1px solid #1A2233">
                <Box as="th" py={2.5} pr={4} fontWeight="600">Node</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Status</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Workspace VXLAN Subnets (/24)</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Underlay / Mesh</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Scheduled Containers</Box>
                <Box as="th" py={2.5} pl={3} textAlign="right" fontWeight="600">VXLAN</Box>
              </Box>
            </Box>
            <Box as="tbody">
              {nodes.map((node) => {
                const pods = replicasByNode.get(node.id) || [];
                return (
                  <Box
                    as="tr"
                    key={node.id}
                    borderBottom="1px solid #151C2A"
                    _hover={{ bg: "rgba(255,255,255,0.02)" }}
                    transition="background 0.12s ease"
                  >
                    <Box as="td" py={3.5} pr={4} verticalAlign="top">
                      <HStack gap={2}>
                        <Text fontWeight="600" fontSize="sm" color="#F8FAFC">
                          {node.id}
                        </Text>
                        <Text
                          fontSize="10px"
                          fontFamily="var(--font-mono)"
                          color={node.role === "master" ? "#38BDF8" : "#64748B"}
                          textTransform="uppercase"
                        >
                          {node.role}
                        </Text>
                      </HStack>
                      <Text fontSize="11px" color="#64748B" fontFamily="var(--font-mono)" mt={0.5}>
                        {node.vxlan_driver} · {node.runtime_driver}
                      </Text>
                    </Box>

                    <Box as="td" py={3.5} px={3} verticalAlign="top">
                      <StatusBadge status={node.status} />
                    </Box>

                    <Box as="td" py={3.5} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                      <VStack align="flex-start" gap={1}>
                        {projects.map((ws) => (
                          <HStack key={ws.id} gap={2} fontSize="11px" whiteSpace="nowrap">
                            <Text color="#FBBF24">vxlan.{ws.vni}</Text>
                            <Text color="#38BDF8" fontWeight="600">
                              {node.workspace_subnets?.[ws.id] || node.subnet_cidr}
                            </Text>
                            <Text color="#64748B">({ws.name})</Text>
                          </HStack>
                        ))}
                      </VStack>
                    </Box>

                    <Box as="td" py={3.5} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                      <Text color="#CBD5E1">{node.underlay_ip}</Text>
                      <Text fontSize="11px" color="#64748B" mt={0.5}>
                        {node.role === "master"
                          ? "control-plane"
                          : `${node.vxlan_fdb_entries} FDB · ${node.vxlan_veth_count} veth`}
                      </Text>
                    </Box>

                    <Box as="td" py={3.5} px={3} verticalAlign="top">
                      {node.role === "master" ? (
                        <Text color="#64748B" fontFamily="var(--font-mono)">scheduler / ipam</Text>
                      ) : pods.length === 0 ? (
                        <Text color="#475569">—</Text>
                      ) : (
                        <VStack align="flex-start" gap={1}>
                          {pods.map((p) => (
                            <HStack
                              key={p.replicaId}
                              as="button"
                              gap={2}
                              cursor="pointer"
                              onClick={() => onSelectService(p.service)}
                              _hover={{ color: "#38BDF8" }}
                              color="#E2E8F0"
                              whiteSpace="nowrap"
                            >
                              <Box
                                w="6px"
                                h="6px"
                                borderRadius="full"
                                bg={p.status === "running" ? "#10B981" : p.status === "failed" ? "#F43F5E" : "#F59E0B"}
                              />
                              <Text fontWeight="600" fontSize="xs">{p.service.name}</Text>
                              <Code bg="transparent" color="#38BDF8" fontSize="11px" px={0}>
                                {p.overlayIp}
                              </Code>
                              {p.vni ? (
                                <Text fontSize="10px" fontFamily="var(--font-mono)" color="#64748B">
                                  VNI {p.vni}
                                </Text>
                              ) : null}
                            </HStack>
                          ))}
                        </VStack>
                      )}
                    </Box>

                    <Box as="td" py={3.5} pl={3} textAlign="right" verticalAlign="top">
                      <Button
                        size="2xs"
                        variant="ghost"
                        color="#94A3B8"
                        _hover={{ color: "#38BDF8", bg: "#141C2B" }}
                        onClick={() => onInspectVXLAN(node.id)}
                      >
                        Inspect
                        <ArrowUpRight size={13} />
                      </Button>
                    </Box>
                  </Box>
                );
              })}
            </Box>
          </Box>
        </Box>
      </Box>

      {/* Recent Deployments (Flat Table) */}
      <Box>
        <Flex justify="space-between" align="baseline" mb={3}>
          <Heading as="h2" size="md" fontWeight="600" color="#F8FAFC">
            Recent Deployments
          </Heading>
          <Text fontSize="xs" color="#64748B" fontFamily="var(--font-mono)">
            {deployments.length} total
          </Text>
        </Flex>

        {deployments.length === 0 ? (
          <Box py={6} borderTop="1px solid #1A2233">
            <Text fontSize="sm" color="#64748B">
              No deployments yet. Deploy a container image or build from a Dockerfile to see live activity.
            </Text>
          </Box>
        ) : (
          <Box overflowX="auto" borderTop="1px solid #1A2233">
            <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
              <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
                <Box as="tr" borderBottom="1px solid #1A2233">
                  <Box as="th" py={2} pr={4} fontWeight="600">Service</Box>
                  <Box as="th" py={2} px={3} fontWeight="600">Image / Artifact</Box>
                  <Box as="th" py={2} px={3} fontWeight="600">Builder Node</Box>
                  <Box as="th" py={2} px={3} fontWeight="600">Time</Box>
                  <Box as="th" py={2} pl={3} textAlign="right" fontWeight="600">Status</Box>
                </Box>
              </Box>
              <Box as="tbody">
                {deployments.slice(0, 8).map((dep) => {
                  const svc = services.find((s) => s.id === dep.service_id);
                  return (
                    <Box
                      as="tr"
                      key={dep.id}
                      borderBottom="1px solid #151C2A"
                      cursor={svc ? "pointer" : "default"}
                      _hover={svc ? { bg: "rgba(255,255,255,0.025)" } : undefined}
                      onClick={() => svc && onSelectService(svc)}
                    >
                      <Box as="td" py={2.5} pr={4}>
                        <HStack gap={2}>
                          {dep.source_type === "dockerfile" ? (
                            <FileCode2 size={14} color="#F59E0B" />
                          ) : (
                            <Container size={14} color="#38BDF8" />
                          )}
                          <Text fontWeight="600" color="#F8FAFC">{dep.service_name}</Text>
                          <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B">{dep.id}</Text>
                        </HStack>
                      </Box>
                      <Box as="td" py={2.5} px={3} fontFamily="var(--font-mono)" color="#94A3B8">
                        {dep.image}
                      </Box>
                      <Box as="td" py={2.5} px={3} fontFamily="var(--font-mono)" color="#94A3B8">
                        {dep.builder_node || "auto"}
                      </Box>
                      <Box as="td" py={2.5} px={3} fontFamily="var(--font-mono)" color="#64748B">
                        {new Date(dep.started_at).toLocaleTimeString()}
                      </Box>
                      <Box as="td" py={2.5} pl={3} textAlign="right">
                        <StatusBadge status={dep.status} />
                      </Box>
                    </Box>
                  );
                })}
              </Box>
            </Box>
          </Box>
        )}
      </Box>
    </VStack>
  );
}

function StatItem({
  label,
  value,
  sub,
  mono,
  withDivider,
}: {
  label: string;
  value: string;
  sub: string;
  mono?: boolean;
  withDivider?: boolean;
}) {
  return (
    <Box
      flex={{ base: "1 1 42%", md: "1" }}
      pl={{ base: 0, md: withDivider ? 6 : 0 }}
      pr={{ base: 4, md: 6 }}
      borderLeft={{ base: "none", md: withDivider ? "1px solid #1A2233" : "none" }}
    >
      <Text fontSize="11px" fontWeight="600" color="#64748B" textTransform="uppercase" letterSpacing="0.06em">
        {label}
      </Text>
      <Text
        fontSize={mono ? "xl" : "2xl"}
        fontWeight="700"
        color="#F8FAFC"
        fontFamily={mono ? "var(--font-mono)" : undefined}
        letterSpacing="-0.02em"
        mt={1}
      >
        {value}
      </Text>
      <Text fontSize="11px" color="#64748B" mt={0.5} fontFamily="var(--font-mono)">
        {sub}
      </Text>
    </Box>
  );
}
