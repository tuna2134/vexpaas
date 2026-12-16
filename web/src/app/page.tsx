"use client";

import { useCallback, useEffect, useState } from "react";
import { Box, Flex, HStack, Spinner, Text } from "@chakra-ui/react";
import { api, setUnauthorizedHandler } from "@/lib/api";
import type {
  AuthState,
  ClusterNode,
  ClusterSummary,
  Deployment,
  IngressStatus,
  Project,
  Service,
  UserPublic,
} from "@/lib/types";
import { LoginView } from "@/components/LoginView";
import { Sidebar, type NavView } from "@/components/Sidebar";
import { TopologyView } from "@/components/TopologyView";
import { WorkspacesView } from "@/components/WorkspacesView";
import { ServicesView } from "@/components/ServicesView";
import { IngressView } from "@/components/IngressView";
import { NodesView } from "@/components/NodesView";
import { SettingsView } from "@/components/SettingsView";
import { CreateServiceModal } from "@/components/CreateServiceModal";
import { ServiceDetailModal } from "@/components/ServiceDetailModal";
import { VxlanInspectorModal } from "@/components/VxlanInspectorModal";

export default function HomePage() {
  const [authChecking, setAuthChecking] = useState(true);
  const [user, setUser] = useState<UserPublic | null>(null);

  const [view, setView] = useState<NavView>("overview");
  const [workspaceFilter, setWorkspaceFilter] = useState<string>("all");
  const [cluster, setCluster] = useState<ClusterSummary | null>(null);
  const [nodes, setNodes] = useState<ClusterNode[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [services, setServices] = useState<Service[]>([]);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [ingress, setIngress] = useState<IngressStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [apiError, setApiError] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [selectedServiceId, setSelectedServiceId] = useState<string | null>(null);
  const [inspectNodeId, setInspectNodeId] = useState<string | null>(null);

  const clearAuth = useCallback(() => {
    setUser(null);
    setCluster(null);
    setNodes([]);
    setProjects([]);
    setServices([]);
    setDeployments([]);
    setIngress(null);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(clearAuth);
    return () => setUnauthorizedHandler(null);
  }, [clearAuth]);

  // Check active HttpOnly session on boot
  useEffect(() => {
    api
      .authMe()
      .then((res) => {
        if (res.authenticated && res.user) {
          setUser(res.user);
        }
      })
      .finally(() => setAuthChecking(false));
  }, []);

  const fetchAll = useCallback(async () => {
    if (!user) return;
    try {
      const [cl, nd, pr, sv, dp, ing] = await Promise.all([
        api.getCluster(),
        api.listNodes(),
        api.listProjects(),
        api.listServices(),
        api.listDeployments(),
        api.getIngress(),
      ]);
      setCluster(cl);
      setNodes(nd || []);
      setProjects(pr || []);
      setServices(sv || []);
      setDeployments(dp || []);
      setIngress(ing);
      setApiError(null);
    } catch (e) {
      setApiError(e instanceof Error ? e.message : "Unable to reach VexPaaS Master API");
    } finally {
      setLoading(false);
    }
  }, [user]);

  useEffect(() => {
    if (!user) return;
    setLoading(true);
    fetchAll();
    const timer = setInterval(fetchAll, 3000);
    return () => clearInterval(timer);
  }, [user, fetchAll]);

  const handleLoginSuccess = (res: AuthState) => {
    if (res.user) {
      setUser(res.user);
      setApiError(null);
    }
  };

  const handleLogout = async () => {
    await api.logout();
    clearAuth();
  };

  if (authChecking) {
    return (
      <Flex minH="100vh" bg="#0B0E14" align="center" justify="center">
        <HStack gap={3}>
          <Spinner color="#38BDF8" size="sm" />
          <Text fontSize="sm" color="#94A3B8">
            Verifying session...
          </Text>
        </HStack>
      </Flex>
    );
  }

  if (!user) {
    return <LoginView onSuccess={handleLoginSuccess} />;
  }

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
        user={user}
        onLogout={handleLogout}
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

            {view === "ingress" && (
              <IngressView
                ingress={ingress}
                services={services}
                onRefresh={fetchAll}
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
              <SettingsView
                cluster={cluster}
                currentUser={user}
                onRefresh={fetchAll}
                onLoggedOut={clearAuth}
              />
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
