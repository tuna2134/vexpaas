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
import { Layers, Plus, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import type { ClusterNode, Project, Service } from "@/lib/types";

interface WorkspacesViewProps {
  projects: Project[];
  nodes: ClusterNode[];
  services: Service[];
  onRefresh: () => void;
  onFilterServicesByWorkspace: (workspaceId: string) => void;
}

export function WorkspacesView({
  projects,
  nodes,
  services,
  onRefresh,
  onFilterServicesByWorkspace,
}: WorkspacesViewProps) {
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [networkCidr, setNetworkCidr] = useState("");
  const [vni, setVni] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const workerNodes = nodes.filter((n) => n.role === "worker");

  const handleCreate = async () => {
    setError(null);
    if (!name.trim()) {
      setError("Workspace name is required.");
      return;
    }
    setSubmitting(true);
    try {
      await api.createProject({
        name: name.trim(),
        description: description.trim(),
        network_cidr: networkCidr.trim() || undefined,
        vni: vni.trim() ? parseInt(vni.trim(), 10) : undefined,
      });
      setName("");
      setDescription("");
      setNetworkCidr("");
      setVni("");
      setCreating(false);
      onRefresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to create workspace");
    } finally {
      setSubmitting(false);
    }
  };

  const handleDelete = async (id: string) => {
    setError(null);
    try {
      await api.deleteProject(id);
      onRefresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to delete workspace");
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
            Workspaces &amp; Isolated VXLAN Networks
          </Heading>
          <Text fontSize="sm" color="#7E8FA8" mt={1}>
            Each workspace provisions its own VXLAN VNI, /16 overlay CIDR, Linux bridge, and isolated FDB routing domain across all worker nodes.
          </Text>
        </Box>
        <Button
          id="workspaces-new-btn"
          size="sm"
          bg="#0284C7"
          color="white"
          _hover={{ bg: "#0369A1" }}
          onClick={() => setCreating((v) => !v)}
        >
          <Plus size={15} />
          New Workspace
        </Button>
      </Flex>

      {/* Inline Flat Create Workspace Form */}
      {creating && (
        <Box pb={5} borderBottom="1px solid #1A2233">
          <Text fontSize="xs" fontWeight="600" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={3}>
            Provision New Isolated Workspace Network
          </Text>
          <Flex gap={3} wrap="wrap" align="flex-end">
            <Box flex="1" minW="180px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Workspace Name</Text>
              <Input
                id="workspace-name-input"
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                placeholder="e.g. Staging or Tenant-A"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Box>
            <Box flex="1.4" minW="200px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Description</Text>
              <Input
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                placeholder="Isolated VXLAN overlay for staging apps"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </Box>
            <Box w="160px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Overlay CIDR (optional)</Text>
              <Input
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="Auto (/16)"
                value={networkCidr}
                onChange={(e) => setNetworkCidr(e.target.value)}
              />
            </Box>
            <Box w="110px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>VNI (optional)</Text>
              <Input
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="Auto"
                value={vni}
                onChange={(e) => setVni(e.target.value)}
              />
            </Box>
            <HStack gap={2}>
              <Button
                id="workspace-create-submit"
                size="sm"
                bg="#0284C7"
                color="white"
                _hover={{ bg: "#0369A1" }}
                loading={submitting}
                onClick={handleCreate}
              >
                Create &amp; Sync VXLAN
              </Button>
              <Button size="sm" variant="ghost" color="#94A3B8" onClick={() => setCreating(false)}>
                Cancel
              </Button>
            </HStack>
          </Flex>
        </Box>
      )}

      {error && (
        <Box py={2.5} px={3} borderLeft="2px solid #F43F5E" bg="rgba(244,63,94,0.08)" color="#FB7185" fontSize="xs">
          {error}
        </Box>
      )}

      {/* Flat Workspaces Table */}
      <Box overflowX="auto">
        <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
          <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
            <Box as="tr" borderBottom="1px solid #1A2233">
              <Box as="th" py={2.5} pr={4} fontWeight="600">Workspace</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">VXLAN Device / VNI</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Overlay CIDR</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Bridge</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Worker Node Subnets (/24)</Box>
              <Box as="th" py={2.5} px={3} fontWeight="600">Services</Box>
              <Box as="th" py={2.5} pl={3} textAlign="right" fontWeight="600">Actions</Box>
            </Box>
          </Box>
          <Box as="tbody">
            {projects.map((ws) => {
              const wsServices = services.filter((s) => s.project_id === ws.id);
              return (
                <Box
                  as="tr"
                  key={ws.id}
                  borderBottom="1px solid #151C2A"
                  _hover={{ bg: "rgba(255,255,255,0.02)" }}
                >
                  <Box as="td" py={4} pr={4} verticalAlign="top">
                    <HStack gap={2}>
                      <Layers size={15} color="#38BDF8" />
                      <Text fontWeight="600" fontSize="sm" color="#F8FAFC">
                        {ws.name}
                      </Text>
                    </HStack>
                    <Text fontSize="11px" color="#64748B" mt={0.5}>
                      {ws.description || ws.id}
                    </Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                    <Text color="#FBBF24" fontWeight="600">vxlan.{ws.vni}</Text>
                    <Text fontSize="11px" color="#64748B" mt={0.5}>VNI {ws.vni}</Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                    <Text color="#38BDF8" fontWeight="600">{ws.network_cidr}</Text>
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)" color="#CBD5E1">
                    {ws.bridge_name}
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                    {workerNodes.length === 0 ? (
                      <Text color="#475569">No workers</Text>
                    ) : (
                      <VStack align="flex-start" gap={1}>
                        {workerNodes.map((n) => (
                          <HStack key={n.id} gap={2} fontSize="11px" whiteSpace="nowrap">
                            <Text color="#94A3B8">{n.id}</Text>
                            <Code bg="transparent" color="#34D399" fontSize="11px" px={0}>
                              {n.workspace_subnets?.[ws.id] || "—"}
                            </Code>
                          </HStack>
                        ))}
                      </VStack>
                    )}
                  </Box>

                  <Box as="td" py={4} px={3} verticalAlign="top">
                    <Button
                      size="2xs"
                      variant="ghost"
                      color="#38BDF8"
                      _hover={{ bg: "#141E30" }}
                      onClick={() => onFilterServicesByWorkspace(ws.id)}
                    >
                      {wsServices.length} service{wsServices.length === 1 ? "" : "s"}
                    </Button>
                  </Box>

                  <Box as="td" py={4} pl={3} verticalAlign="top" textAlign="right">
                    {ws.id !== "proj-default" ? (
                      <Button
                        size="2xs"
                        variant="ghost"
                        color="#64748B"
                        _hover={{ color: "#FB7185", bg: "rgba(244,63,94,0.1)" }}
                        onClick={() => handleDelete(ws.id)}
                      >
                        <Trash2 size={13} />
                      </Button>
                    ) : (
                      <Text fontSize="11px" color="#475569" fontFamily="var(--font-mono)">default</Text>
                    )}
                  </Box>
                </Box>
              );
            })}
          </Box>
        </Box>
      </Box>
    </VStack>
  );
}
