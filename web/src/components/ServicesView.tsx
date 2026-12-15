"use client";

import { useState } from "react";
import {
  Box,
  Button,
  Code,
  Flex,
  Heading,
  HStack,
  Input,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  Container,
  FileCode2,
  Play,
  Plus,
  Search,
  Square,
  Terminal,
  Trash2,
} from "lucide-react";
import { api } from "@/lib/api";
import type { Project, Service } from "@/lib/types";
import { StatusBadge } from "./StatusBadge";

interface ServicesViewProps {
  services: Service[];
  projects: Project[];
  workspaceFilter: string;
  onChangeWorkspaceFilter: (id: string) => void;
  onRefresh: () => void;
  onSelectService: (svc: Service) => void;
  onOpenCreate: () => void;
}

export function ServicesView({
  services,
  projects,
  workspaceFilter,
  onChangeWorkspaceFilter,
  onRefresh,
  onSelectService,
  onOpenCreate,
}: ServicesViewProps) {
  const [query, setQuery] = useState("");
  const [busyId, setBusyId] = useState<string | null>(null);

  const projectMap = new Map(projects.map((p) => [p.id, p]));

  const filtered = services.filter((s) => {
    if (workspaceFilter !== "all" && s.project_id !== workspaceFilter) return false;
    if (
      query.trim() &&
      !s.name.toLowerCase().includes(query.toLowerCase()) &&
      !s.image.toLowerCase().includes(query.toLowerCase())
    ) {
      return false;
    }
    return true;
  });

  const handleAction = async (id: string, fn: () => Promise<unknown>) => {
    setBusyId(id);
    try {
      await fn();
      onRefresh();
    } finally {
      setBusyId(null);
    }
  };

  return (
    <VStack align="stretch" gap={6}>
      {/* Header */}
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
            Services
          </Heading>
          <Text fontSize="sm" color="#7E8FA8" mt={1}>
            Container images and Dockerfile builds isolated inside each workspace&apos;s VXLAN VNI overlay.
          </Text>
        </Box>
        <Button
          id="services-new-btn"
          size="sm"
          bg="#0284C7"
          color="white"
          _hover={{ bg: "#0369A1" }}
          onClick={onOpenCreate}
        >
          <Plus size={15} />
          New Service
        </Button>
      </Flex>

      {/* Filter Bar */}
      <Flex gap={3} wrap="wrap" align="center" justify="space-between">
        <HStack
          w={{ base: "full", md: "320px" }}
          borderBottom="1px solid #222D42"
          pb={1}
          px={1}
        >
          <Search size={14} color="#64748B" />
          <Input
            variant="subtle"
            bg="transparent"
            border="none"
            color="#F8FAFC"
            size="sm"
            px={1}
            h="30px"
            placeholder="Filter by service name or image..."
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            _focus={{ outline: "none", boxShadow: "none" }}
          />
        </HStack>

        <HStack gap={1} wrap="wrap">
          <Button
            size="xs"
            variant="ghost"
            bg={workspaceFilter === "all" ? "#151D2E" : "transparent"}
            color={workspaceFilter === "all" ? "#F8FAFC" : "#7E8FA8"}
            onClick={() => onChangeWorkspaceFilter("all")}
          >
            All ({services.length})
          </Button>
          {projects.map((p) => (
            <Button
              key={p.id}
              size="xs"
              variant="ghost"
              bg={workspaceFilter === p.id ? "#151D2E" : "transparent"}
              color={workspaceFilter === p.id ? "#38BDF8" : "#7E8FA8"}
              onClick={() => onChangeWorkspaceFilter(p.id)}
            >
              {p.name} · VNI {p.vni}
            </Button>
          ))}
        </HStack>
      </Flex>

      {/* Flat Services Table */}
      {filtered.length === 0 ? (
        <Box py={12} textAlign="center" borderTop="1px solid #1A2233">
          <Text fontSize="sm" fontWeight="600" color="#CBD5E1">
            No services in this workspace yet
          </Text>
          <Text fontSize="xs" color="#64748B" mt={1} mb={4}>
            Deploy an OCI container image or build directly from a Dockerfile.
          </Text>
          <Button size="sm" bg="#0284C7" color="white" _hover={{ bg: "#0369A1" }} onClick={onOpenCreate}>
            <Plus size={14} />
            Deploy First Service
          </Button>
        </Box>
      ) : (
        <Box overflowX="auto" borderTop="1px solid #1A2233">
          <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
            <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
              <Box as="tr" borderBottom="1px solid #1A2233">
                <Box as="th" py={2.5} pr={4} fontWeight="600">Service</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Workspace / VNI</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Status</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">VXLAN Overlay Endpoints</Box>
                <Box as="th" py={2.5} px={3} fontWeight="600">Replicas</Box>
                <Box as="th" py={2.5} pl={3} textAlign="right" fontWeight="600">Actions</Box>
              </Box>
            </Box>
            <Box as="tbody">
              {filtered.map((svc) => {
                const ws = projectMap.get(svc.project_id);
                const runningCount = (svc.instances || []).filter((i) => i.status === "running").length;
                const isBusy = busyId === svc.id;
                return (
                  <Box
                    as="tr"
                    key={svc.id}
                    borderBottom="1px solid #151C2A"
                    _hover={{ bg: "rgba(255,255,255,0.02)" }}
                    transition="background 0.12s ease"
                  >
                    <Box as="td" py={4} pr={4} verticalAlign="top">
                      <HStack gap={2.5} align="flex-start">
                        <Box mt={0.5}>
                          {svc.source_type === "dockerfile" ? (
                            <FileCode2 size={16} color="#F59E0B" />
                          ) : (
                            <Container size={16} color="#38BDF8" />
                          )}
                        </Box>
                        <Box minW={0}>
                          <HStack gap={2}>
                            <Text
                              fontWeight="600"
                              fontSize="sm"
                              color="#F8FAFC"
                              cursor="pointer"
                              _hover={{ color: "#38BDF8" }}
                              onClick={() => onSelectService(svc)}
                            >
                              {svc.name}
                            </Text>
                            <Text fontSize="10px" fontFamily="var(--font-mono)" color="#64748B" textTransform="uppercase">
                              {svc.source_type}
                            </Text>
                          </HStack>
                          <Text fontSize="11px" fontFamily="var(--font-mono)" color="#7E8FA8" mt={0.5}>
                            {svc.image || "building..."}
                          </Text>
                        </Box>
                      </HStack>
                    </Box>

                    <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)" whiteSpace="nowrap">
                      <Text color="#F8FAFC" fontWeight="600" fontFamily="var(--font-sans)">
                        {ws?.name || svc.project_id}
                      </Text>
                      <Text fontSize="11px" color="#FBBF24" mt={0.5}>
                        VNI {ws?.vni || svc.workspace_vni || 4200}
                      </Text>
                    </Box>

                    <Box as="td" py={4} px={3} verticalAlign="top">
                      <StatusBadge status={svc.status} />
                    </Box>

                    <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                      {!svc.instances || svc.instances.length === 0 ? (
                        <Text color="#475569">—</Text>
                      ) : (
                        <VStack align="flex-start" gap={1}>
                          {svc.instances.map((inst) => (
                            <HStack key={inst.id} gap={2} fontSize="11px" whiteSpace="nowrap">
                              <Box
                                w="6px"
                                h="6px"
                                borderRadius="full"
                                flexShrink={0}
                                bg={inst.status === "running" ? "#10B981" : inst.status === "failed" ? "#F43F5E" : "#F59E0B"}
                              />
                              <Text color="#94A3B8">{inst.node_id}</Text>
                              <Code bg="transparent" color="#38BDF8" fontSize="11px" px={0}>
                                {inst.overlay_ip}:{svc.ports?.[0]?.container_port ?? 80}
                              </Code>
                            </HStack>
                          ))}
                        </VStack>
                      )}
                    </Box>

                    <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)" whiteSpace="nowrap">
                      <Text color="#F8FAFC" fontWeight="600">
                        {runningCount} / {svc.replicas}
                      </Text>
                      <Text fontSize="11px" color="#64748B" mt={0.5}>
                        {svc.cpu_limit}c · {svc.memory_limit_mb}MB
                      </Text>
                    </Box>

                    <Box as="td" py={4} pl={3} verticalAlign="top" textAlign="right">
                      <HStack justify="flex-end" gap={1}>
                        <Button
                          size="2xs"
                          variant="ghost"
                          color="#38BDF8"
                          _hover={{ bg: "#141E30" }}
                          onClick={() => onSelectService(svc)}
                        >
                          <Terminal size={13} />
                          Logs
                        </Button>
                        <Button
                          size="2xs"
                          variant="ghost"
                          color="#CBD5E1"
                          _hover={{ bg: "#141C2B" }}
                          disabled={isBusy}
                          onClick={() => handleAction(svc.id, () => api.deployService(svc.id))}
                        >
                          <Play size={12} />
                          Deploy
                        </Button>
                        {svc.status !== "stopped" && (
                          <Button
                            size="2xs"
                            variant="ghost"
                            color="#94A3B8"
                            _hover={{ color: "#FBBF24", bg: "#141C2B" }}
                            disabled={isBusy}
                            onClick={() => handleAction(svc.id, () => api.stopService(svc.id))}
                          >
                            <Square size={12} />
                            Stop
                          </Button>
                        )}
                        <Button
                          size="2xs"
                          variant="ghost"
                          color="#64748B"
                          _hover={{ color: "#FB7185", bg: "rgba(244,63,94,0.1)" }}
                          disabled={isBusy}
                          onClick={() => handleAction(svc.id, () => api.deleteService(svc.id))}
                        >
                          <Trash2 size={13} />
                        </Button>
                      </HStack>
                    </Box>
                  </Box>
                );
              })}
            </Box>
          </Box>
        </Box>
      )}
    </VStack>
  );
}
