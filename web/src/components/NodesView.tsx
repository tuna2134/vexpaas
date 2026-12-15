"use client";

import { useState } from "react";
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
import { Check, Copy, Network, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import type { ClusterNode, ClusterSummary } from "@/lib/types";
import { StatusBadge } from "./StatusBadge";

interface NodesViewProps {
  cluster: ClusterSummary | null;
  nodes: ClusterNode[];
  onRefresh: () => void;
  onInspectVXLAN: (nodeId: string) => void;
}

export function NodesView({ cluster, nodes, onRefresh, onInspectVXLAN }: NodesViewProps) {
  const [copied, setCopied] = useState(false);

  const joinCmd = cluster
    ? `sudo vexpaas-worker \\\n  --node-id worker-node-03 \\\n  --master ${cluster.master_grpc_addr} \\\n  --token ${cluster.config.join_token} \\\n  --grpc :9091`
    : "";

  const copyJoinCmd = async () => {
    if (!joinCmd) return;
    await navigator.clipboard?.writeText(joinCmd);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <VStack align="stretch" gap={8}>
      <Box pb={5} borderBottom="1px solid #1A2233">
        <Heading as="h1" size="xl" fontWeight="700" letterSpacing="-0.02em" color="#F8FAFC">
          Nodes &amp; VXLAN
        </Heading>
        <Text fontSize="sm" color="#7E8FA8" mt={1}>
          Workers connect over gRPC, receive a /24 VXLAN subnet, and run containerd tasks inside isolated network namespaces.
        </Text>
      </Box>

      {/* Flat Nodes Table */}
      <Box overflowX="auto">
        <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
          <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
            <Box as="tr" borderBottom="1px solid #1A2233">
              <Box as="th" py={2.5} pr={4} fontWeight="600">Node</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Status</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">VXLAN Subnet / VTEP</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Drivers</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600" minW="170px">CPU / Memory</Box>
              <Box as="th" py={2.5} pl={3} textAlign="right" fontWeight="600">Actions</Box>
            </Box>
          </Box>
          <Box as="tbody">
            {nodes.map((node) => {
              const memPct = node.resources.memory_total_mb
                ? Math.min(100, Math.round((node.resources.memory_used_mb / node.resources.memory_total_mb) * 100))
                : 0;
              const cpuPct = Math.min(100, Math.round(node.resources.cpu_usage_percent || 0));

              return (
                <Box
                  as="tr"
                  key={node.id}
                  borderBottom="1px solid #151C2A"
                  _hover={{ bg: "rgba(255,255,255,0.02)" }}
                >
                  <Box as="td" py={4} pr={4} verticalAlign="top">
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
                    <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B" mt={0.5}>
                      {node.hostname} · {node.underlay_ip}
                    </Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top">
                    <StatusBadge status={node.status} />
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                    <Text color="#38BDF8" fontWeight="600">{node.subnet_cidr}</Text>
                    <Text fontSize="11px" color="#64748B" mt={0.5}>
                      {node.vtep_mac} · {node.vxlan_fdb_entries} peers
                    </Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                    <Text color="#CBD5E1">{node.runtime_driver}</Text>
                    <Text fontSize="11px" color="#64748B" mt={0.5}>
                      vxlan:{node.vxlan_driver} · build:{node.builder_driver}
                    </Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top">
                    <VStack align="stretch" gap={1.5} maxW="190px">
                      <Box>
                        <Flex justify="space-between" fontSize="10px" fontFamily="var(--font-mono)" color="#94A3B8" mb={0.5}>
                          <Text>CPU ({node.resources.cpu_cores}c)</Text>
                          <Text>{cpuPct}%</Text>
                        </Flex>
                        <Box h="4px" bg="#182131" borderRadius="full" overflow="hidden">
                          <Box h="full" w={`${cpuPct}%`} bg="#38BDF8" />
                        </Box>
                      </Box>
                      <Box>
                        <Flex justify="space-between" fontSize="10px" fontFamily="var(--font-mono)" color="#94A3B8" mb={0.5}>
                          <Text>MEM</Text>
                          <Text>{node.resources.memory_used_mb} / {node.resources.memory_total_mb} MB</Text>
                        </Flex>
                        <Box h="4px" bg="#182131" borderRadius="full" overflow="hidden">
                          <Box h="full" w={`${memPct}%`} bg="#10B981" />
                        </Box>
                      </Box>
                    </VStack>
                  </Box>

                  <Box as="td" py={4} pl={3} verticalAlign="top" textAlign="right">
                    <HStack justify="flex-end" gap={1}>
                      <Button
                        size="2xs"
                        variant="ghost"
                        color="#38BDF8"
                        _hover={{ bg: "#141E30" }}
                        onClick={() => onInspectVXLAN(node.id)}
                      >
                        <Network size={13} />
                        Inspect VXLAN
                      </Button>
                      {node.role === "worker" && (
                        <Button
                          size="2xs"
                          variant="ghost"
                          color="#64748B"
                          _hover={{ color: "#FB7185", bg: "rgba(244,63,94,0.1)" }}
                          onClick={async () => {
                            await api.deleteNode(node.id);
                            onRefresh();
                          }}
                        >
                          <Trash2 size={13} />
                        </Button>
                      )}
                    </HStack>
                  </Box>
                </Box>
              );
            })}
          </Box>
        </Box>
      </Box>

      {/* Flat Join Section */}
      <Box pt={2}>
        <Flex justify="space-between" align="center" mb={2.5} wrap="wrap" gap={2}>
          <Box>
            <Heading as="h2" size="sm" color="#F8FAFC">
              Join a New Worker Node
            </Heading>
            <Text fontSize="xs" color="#7E8FA8" mt={0.5}>
              Run on any Linux host with containerd. Master allocates a /24 VXLAN subnet and syncs FDB peers over gRPC.
            </Text>
          </Box>
          <Button
            size="xs"
            variant="outline"
            borderColor="#263248"
            color="#CBD5E1"
            onClick={copyJoinCmd}
          >
            {copied ? <Check size={13} color="#10B981" /> : <Copy size={13} />}
            {copied ? "Copied" : "Copy"}
          </Button>
        </Flex>
        <Code
          display="block"
          whiteSpace="pre"
          overflowX="auto"
          p={4}
          borderRadius="md"
          bg="#080B10"
          border="1px solid #1A2233"
          color="#38BDF8"
          fontSize="xs"
        >
          {joinCmd || "Loading..."}
        </Code>
      </Box>
    </VStack>
  );
}
