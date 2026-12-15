"use client";

import { useCallback, useEffect, useState } from "react";
import { Box, Flex, HStack, Spinner, Text } from "@chakra-ui/react";
import { api } from "@/lib/api";
import type { ClusterNode, ClusterSummary, Deployment, Project, Service } from "@/lib/types";
import { Sidebar, type NavView } from "@/components/Sidebar";
import { TopologyView } from "@/components/TopologyView";
import { WorkspacesView } from "@/components/WorkspacesView";
import { ServicesView } from "@/components/ServicesView";
import { NodesView } from "@/components/NodesView";
import { SettingsView } from "@/components/SettingsView";
import { CreateServiceModal } from "@/components/CreateServiceModal";
import { ServiceDetailModal } from "@/components/ServiceDetailModal";
import { VxlanInspectorModal } from "@/components/VxlanInspectorModal";

export default function HomePage() {
  const [view, setView] = useState<NavView>("overview");
  const [workspaceFilter, setWorkspaceFilter] = useState<string>("all");
  const [cluster, setCluster] = useState<ClusterSummary | null>(null);
  const [nodes, setNodes] = useState<ClusterNode[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [services, setServices] = useState<Service[]>([]);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [loading, setLoading] = useState(true);
  const [apiError, setApiError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [selectedServiceId, setSelectedServiceId] = useState<string | null>(null);
  const [inspectNodeId, setInspectNodeId] = useState<string | null>(null);

  const fetchAll = useCallback(async () => {
    try {
      const [cl, nd, pr, sv, dp] = await Promise.all([
        api.getCluster(),
        api.listNodes(),
        api.listProjects(),
        api.listServices(),
        api.listDeployments(),
      ]);
      setCluster(cl);
      setNodes(nd || []);
      setProjects(pr || []);
      setServices(sv || []);
      setDeployments(dp || []);
      setApiError(null);
    } catch (e) {
      setApiError(e instanceof Error ? e.message : "Unable to reach VexPaaS Master API");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchAll();
    const timer = setInterval(fetchAll, 3000);
    return () => clearInterval(timer);
  }, [fetchAll]);

  const selectedService = selectedServiceId
    ? services.find((s) => s.id === selectedServiceId) || null
    : null;

  return (
    <Flex minH="100vh" direction={{ base: "column", lg: "row" }} bg="#0B0E14">
      <Sidebar
        activeView={view}
        onSelectView={setView}
        onOpenCreateService={() => setCreateOpen(true)}
        cluster={cluster}
      />

      <Box as="main" flex="1" minW={0} p={{ base: 4, md: 7 }} maxW="1440px" mx="auto" w="full">
        {apiError && (
          <Box
            mb={4}
            p={3}
            borderRadius="md"
            bg="rgba(244, 63, 94, 0.1)"
            border="1px solid rgba(244, 63, 94, 0.35)"
            color="#FB7185"
            fontSize="xs"
            fontFamily="var(--font-mono)"
          >
            Master API connection warning: {apiError}
          </Box>
        )}

        {loading && !cluster ? (
          <Flex h="60vh" align="center" justify="center">
            <HStack gap={3}>
              <Spinner color="#38BDF8" size="sm" />
              <Text fontSize="sm" color="#94A3B8">
                Connecting to VexPaaS Master Control Plane...
              </Text>
            </HStack>
          </Flex>
        ) : (
          <>
            {view === "overview" && (
              <TopologyView
                cluster={cluster}
                nodes={nodes}
                projects={projects}
                services={services}
                deployments={deployments}
                onInspectVXLAN={(id) => setInspectNodeId(id)}
                onSelectService={(svc) => setSelectedServiceId(svc.id)}
                onOpenCreateService={() => setCreateOpen(true)}
              />
            )}

            {view === "workspaces" && (
              <WorkspacesView
                projects={projects}
                nodes={nodes}
                services={services}
                onRefresh={fetchAll}
                onFilterServicesByWorkspace={(wsId) => {
                  setWorkspaceFilter(wsId);
                  setView("services");
                }}
              />
            )}

            {view === "services" && (
              <ServicesView
                services={services}
                projects={projects}
                workspaceFilter={workspaceFilter}
                onChangeWorkspaceFilter={setWorkspaceFilter}
                onRefresh={fetchAll}
                onSelectService={(svc) => setSelectedServiceId(svc.id)}
                onOpenCreate={() => setCreateOpen(true)}
              />
            )}

            {view === "nodes" && (
              <NodesView
                cluster={cluster}
                nodes={nodes}
                onRefresh={fetchAll}
                onInspectVXLAN={(id) => setInspectNodeId(id)}
              />
            )}

            {view === "settings" && (
              <SettingsView cluster={cluster} onRefresh={fetchAll} />
            )}
          </>
        )}
      </Box>

      {/* Modals */}
      <CreateServiceModal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onCreated={() => {
          fetchAll();
          setView("services");
        }}
        nodes={nodes}
        projects={projects}
      />

      <ServiceDetailModal
        service={selectedService}
        onClose={() => setSelectedServiceId(null)}
        onUpdated={fetchAll}
      />

      <VxlanInspectorModal
        nodeId={inspectNodeId}
        onClose={() => setInspectNodeId(null)}
      />
    </Flex>
  );
}
