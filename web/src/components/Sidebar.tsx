"use client";

import { Box, Button, Flex, HStack, Text, VStack } from "@chakra-ui/react";
import {
  Activity,
  Boxes,
  Globe,
  Layers,
  LogOut,
  Network,
  Plus,
  Server,
  Settings,
} from "lucide-react";
import type { ClusterSummary, UserPublic } from "@/lib/types";

export type NavView = "overview" | "workspaces" | "services" | "ingress" | "nodes" | "settings";

interface SidebarProps {
  activeView: NavView;
  onSelectView: (v: NavView) => void;
  onOpenCreateService: () => void;
  cluster: ClusterSummary | null;
  user: UserPublic | null;
  onLogout: () => void;
}

const NAV_ITEMS: { id: NavView; label: string; icon: typeof Activity }[] = [
  { id: "overview", label: "Overview", icon: Activity },
  { id: "workspaces", label: "Workspaces", icon: Layers },
  { id: "services", label: "Services", icon: Boxes },
  { id: "ingress", label: "Domains & Proxy", icon: Globe },
  { id: "nodes", label: "Nodes & VXLAN", icon: Server },
  { id: "settings", label: "Settings", icon: Settings },
];

export function Sidebar({
  activeView,
  onSelectView,
  onOpenCreateService,
  cluster,
  user,
  onLogout,
}: SidebarProps) {
  return (
    <Flex
      as="aside"
      direction="column"
      w={{ base: "full", lg: "232px" }}
      minW={{ lg: "232px" }}
      bg="#0C1018"
      borderRight={{ lg: "1px solid #1A2233" }}
      borderBottom={{ base: "1px solid #1A2233", lg: "none" }}
      px={4}
      py={5}
      justify="space-between"
      gap={6}
    >
      <VStack align="stretch" gap={5}>
        {/* Brand */}
        <HStack gap={2.5} px={1}>
          <Flex
            w={7}
            h={7}
            borderRadius="md"
            bg="#0284C7"
            align="center"
            justify="center"
          >
            <Network size={15} color="#FFFFFF" strokeWidth={2.2} />
          </Flex>
          <Box>
            <Text fontWeight="700" fontSize="sm" letterSpacing="-0.01em" color="#F8FAFC" lineHeight="1.1">
              VexPaaS
            </Text>
            <Text fontSize="10px" color="#64748B" fontFamily="var(--font-mono)" mt={0.5}>
              vxlan · containerd
            </Text>
          </Box>
        </HStack>

        <Button
          id="sidebar-new-service-btn"
          size="sm"
          bg="#0284C7"
          color="white"
          _hover={{ bg: "#0369A1" }}
          fontWeight="600"
          borderRadius="md"
          onClick={onOpenCreateService}
          h="34px"
        >
          <Plus size={15} />
          Deploy Service
        </Button>

        <VStack align="stretch" gap={0.5}>
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const active = activeView === item.id;
            return (
              <Flex
                key={item.id}
                id={`nav-${item.id}`}
                as="button"
                align="center"
                gap={2.5}
                px={2.5}
                py={2}
                borderRadius="md"
                textAlign="left"
                cursor="pointer"
                transition="background 0.12s ease, color 0.12s ease"
                bg={active ? "#151D2E" : "transparent"}
                color={active ? "#F8FAFC" : "#8B9BB4"}
                _hover={{ bg: "#121926", color: "#E2E8F0" }}
                onClick={() => onSelectView(item.id)}
              >
                <Icon size={15} color={active ? "#38BDF8" : "#64748B"} />
                <Text fontSize="sm" fontWeight={active ? "600" : "500"}>
                  {item.label}
                </Text>
              </Flex>
            );
          })}
        </VStack>
      </VStack>

      {/* Flat Footer: User Session + Overlay Status */}
      <VStack align="stretch" gap={4}>
        {user && (
          <Flex
            pt={4}
            borderTop="1px solid #1A2233"
            px={1}
            justify="space-between"
            align="center"
          >
            <Box minW={0}>
              <Text fontSize="xs" fontWeight="600" color="#E2E8F0" truncate>
                {user.username}
              </Text>
              <Text fontSize="10px" fontFamily="var(--font-mono)" color="#64748B" textTransform="uppercase">
                {user.role}
              </Text>
            </Box>
            <Button
              id="sidebar-logout-btn"
              size="2xs"
              variant="ghost"
              color="#7E8FA8"
              _hover={{ color: "#FB7185", bg: "rgba(244,63,94,0.1)" }}
              onClick={onLogout}
            >
              <LogOut size={13} />
              Logout
            </Button>
          </Flex>
        )}

        <Box pt={4} borderTop="1px solid #1A2233" px={1}>
          <HStack justify="space-between" mb={2}>
            <Text fontSize="10px" fontWeight="600" color="#64748B" textTransform="uppercase" letterSpacing="0.08em">
              Overlay
            </Text>
            <HStack gap={1.5}>
              <Box w="6px" h="6px" borderRadius="full" bg={cluster && cluster.online_workers > 0 ? "#10B981" : "#F59E0B"} />
              <Text fontSize="11px" color="#CBD5E1" fontFamily="var(--font-mono)">
                {cluster ? `${cluster.online_workers}/${cluster.total_workers}` : "—"}
              </Text>
            </HStack>
          </HStack>
          <VStack align="stretch" gap={1} fontSize="11px" fontFamily="var(--font-mono)" color="#64748B">
            <Flex justify="space-between">
              <Text>CIDR</Text>
              <Text color="#94A3B8">{cluster?.config.cluster_cidr || "10.240.0.0/16"}</Text>
            </Flex>
            <Flex justify="space-between">
              <Text>VNI</Text>
              <Text color="#94A3B8">
                {cluster ? `${cluster.config.vni} · :${cluster.config.vxlan_port}` : "4200 · :4789"}
              </Text>
            </Flex>
          </VStack>
        </Box>
      </VStack>
    </Flex>
  );
}
