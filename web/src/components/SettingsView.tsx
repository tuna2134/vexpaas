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
import { Check, Copy, RefreshCw } from "lucide-react";
import { api } from "@/lib/api";
import type { ClusterSummary } from "@/lib/types";

interface SettingsViewProps {
  cluster: ClusterSummary | null;
  onRefresh: () => void;
}

export function SettingsView({ cluster, onRefresh }: SettingsViewProps) {
  const [name, setName] = useState(cluster?.config.cluster_name || "vexpaas-cluster");
  const [saving, setSaving] = useState(false);
  const [rotating, setRotating] = useState(false);
  const [copied, setCopied] = useState(false);

  const saveName = async () => {
    setSaving(true);
    try {
      await api.updateCluster(name);
      onRefresh();
    } finally {
      setSaving(false);
    }
  };

  const rotateToken = async () => {
    setRotating(true);
    try {
      await api.rotateToken();
      onRefresh();
    } finally {
      setRotating(false);
    }
  };

  const copyToken = async () => {
    if (!cluster?.config.join_token) return;
    await navigator.clipboard?.writeText(cluster.config.join_token);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  return (
    <VStack align="stretch" gap={0} maxW="820px">
      <Box pb={5} borderBottom="1px solid #1A2233">
        <Heading as="h1" size="xl" fontWeight="700" letterSpacing="-0.02em" color="#F8FAFC">
          Settings
        </Heading>
        <Text fontSize="sm" color="#7E8FA8" mt={1}>
          Cluster identity, VXLAN overlay network parameters, and gRPC worker join token.
        </Text>
      </Box>

      {/* Row 1: Cluster Name */}
      <Flex
        py={6}
        borderBottom="1px solid #1A2233"
        direction={{ base: "column", md: "row" }}
        justify="space-between"
        align={{ base: "stretch", md: "center" }}
        gap={4}
      >
        <Box maxW="300px">
          <Text fontSize="sm" fontWeight="600" color="#F8FAFC">Cluster Name</Text>
          <Text fontSize="xs" color="#64748B" mt={0.5}>Displayed in the header and deployment metadata.</Text>
        </Box>
        <HStack gap={2} flex="1" maxW="420px">
          <Input
            size="sm"
            bg="#080B10"
            borderColor="#222D42"
            color="#F8FAFC"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Button size="sm" bg="#0284C7" color="white" _hover={{ bg: "#0369A1" }} loading={saving} onClick={saveName}>
            Save
          </Button>
        </HStack>
      </Flex>

      {/* Row 2: VXLAN & Control Plane Parameters */}
      <Flex
        py={6}
        borderBottom="1px solid #1A2233"
        direction={{ base: "column", md: "row" }}
        justify="space-between"
        align="flex-start"
        gap={4}
      >
        <Box maxW="300px">
          <Text fontSize="sm" fontWeight="600" color="#F8FAFC">VXLAN &amp; gRPC</Text>
          <Text fontSize="xs" color="#64748B" mt={0.5}>Configured at master boot via CLI flags.</Text>
        </Box>
        <VStack align="stretch" flex="1" maxW="420px" gap={2.5} fontSize="xs" fontFamily="var(--font-mono)">
          <Flex justify="space-between" pb={2} borderBottom="1px solid #151C2A">
            <Text color="#64748B">Overlay CIDR</Text>
            <Text color="#38BDF8" fontWeight="600">{cluster?.config.cluster_cidr}</Text>
          </Flex>
          <Flex justify="space-between" pb={2} borderBottom="1px solid #151C2A">
            <Text color="#64748B">VNI / UDP Port</Text>
            <Text color="#E2E8F0">VNI {cluster?.config.vni} · UDP :{cluster?.config.vxlan_port}</Text>
          </Flex>
          <Flex justify="space-between" pb={2} borderBottom="1px solid #151C2A">
            <Text color="#64748B">ControlPlane gRPC</Text>
            <Text color="#34D399">{cluster?.master_grpc_addr}</Text>
          </Flex>
          <Flex justify="space-between">
            <Text color="#64748B">Master UI</Text>
            <Text color="#CBD5E1">Next.js output: &apos;export&apos; (go:embed)</Text>
          </Flex>
        </VStack>
      </Flex>

      {/* Row 3: Join Token */}
      <Flex
        py={6}
        direction={{ base: "column", md: "row" }}
        justify="space-between"
        align="flex-start"
        gap={4}
      >
        <Box maxW="300px">
          <Text fontSize="sm" fontWeight="600" color="#F8FAFC">Worker Join Token</Text>
          <Text fontSize="xs" color="#64748B" mt={0.5}>
            Authenticates newly joining workers on <Code fontSize="11px" bg="transparent" color="#94A3B8">RegisterNode</Code>.
          </Text>
        </Box>
        <VStack align="stretch" flex="1" maxW="420px" gap={2.5}>
          <Code p={2.5} bg="#080B10" border="1px solid #1A2233" borderRadius="md" color="#FBBF24" fontSize="xs" wordBreak="break-all">
            {cluster?.config.join_token || "—"}
          </Code>
          <HStack gap={2}>
            <Button size="xs" variant="outline" borderColor="#263248" color="#CBD5E1" onClick={copyToken}>
              {copied ? <Check size={13} color="#10B981" /> : <Copy size={13} />}
              {copied ? "Copied" : "Copy Token"}
            </Button>
            <Button size="xs" variant="outline" borderColor="#3B2F1E" color="#FBBF24" loading={rotating} onClick={rotateToken}>
              <RefreshCw size={13} />
              Rotate Token
            </Button>
          </HStack>
        </VStack>
      </Flex>
    </VStack>
  );
}
