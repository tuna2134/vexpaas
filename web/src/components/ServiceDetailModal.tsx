"use client";

import { useEffect, useRef, useState } from "react";
import {
  Box,
  Button,
  Code,
  Flex,
  Heading,
  HStack,
  Input,
  Separator,
  Text,
  Textarea,
  VStack,
} from "@chakra-ui/react";
import {
  Minus,
  Play,
  Plus,
  RefreshCw,
  Terminal,
  Trash2,
  X,
} from "lucide-react";
import { api } from "@/lib/api";
import type { Deployment, LogEntry, Service } from "@/lib/types";
import { StatusBadge } from "./StatusBadge";

interface ServiceDetailModalProps {
  service: Service | null;
  onClose: () => void;
  onUpdated: () => void;
}

type TabId = "overview" | "logs" | "env" | "deployments";

export function ServiceDetailModal({ service, onClose, onUpdated }: ServiceDetailModalProps) {
  const [tab, setTab] = useState<TabId>("overview");
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [streamFilter, setStreamFilter] = useState<string>("all");
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [selectedDeployId, setSelectedDeployId] = useState<string | null>(null);
  const [deployLogs, setDeployLogs] = useState<LogEntry[]>([]);
  const [envRows, setEnvRows] = useState<{ key: string; value: string }[]>([]);
  const [dockerfileEdit, setDockerfileEdit] = useState("");
  const [imageEdit, setImageEdit] = useState("");
  const [saving, setSaving] = useState(false);
  const [scaling, setScaling] = useState(false);
  const logEndRef = useRef<HTMLDivElement>(null);

  // Sync editable state when service changes
  useEffect(() => {
    if (!service) return;
    setEnvRows(
      Object.entries(service.env || {}).map(([key, value]) => ({ key, value }))
    );
    setDockerfileEdit(service.build_config?.inline_dockerfile || "");
    setImageEdit(service.image || "");
  }, [service?.id]);

  // Connect live SSE log stream for the service
  useEffect(() => {
    if (!service) return;
    setLogs([]);
    const es = new EventSource(api.getServiceLogStreamURL(service.id));
    es.onmessage = (evt) => {
      try {
        const entry = JSON.parse(evt.data) as LogEntry;
        setLogs((prev) => {
          const next = [...prev, entry];
          return next.length > 400 ? next.slice(next.length - 400) : next;
        });
      } catch {
        // ignore heartbeat
      }
    };
    return () => {
      es.close();
    };
  }, [service?.id]);

  // Auto-scroll log terminal
  useEffect(() => {
    if (tab === "logs") {
      logEndRef.current?.scrollIntoView({ behavior: "smooth" });
    }
  }, [logs, tab]);

  // Load deployments history
  useEffect(() => {
    if (!service) return;
    api.listDeployments(service.id).then(setDeployments).catch(() => {});
  }, [service?.id, service?.updated_at, tab]);

  // Load build logs for selected deployment
  useEffect(() => {
    if (!selectedDeployId) {
      setDeployLogs([]);
      return;
    }
    api.getDeploymentLogs(selectedDeployId).then(setDeployLogs).catch(() => {});
  }, [selectedDeployId]);

  if (!service) return null;

  const filteredLogs = logs.filter((l) => streamFilter === "all" || l.stream === streamFilter);

  const handleScale = async (delta: number) => {
    setScaling(true);
    try {
      await api.scaleService(service.id, Math.max(0, service.replicas + delta));
      onUpdated();
    } finally {
      setScaling(false);
    }
  };

  const handleSaveConfig = async (redeploy: boolean) => {
    setSaving(true);
    try {
      const env: Record<string, string> = {};
      for (const r of envRows) {
        if (r.key.trim()) env[r.key.trim()] = r.value;
      }
      await api.updateService(service.id, {
        env,
        image: service.source_type === "image" ? imageEdit : undefined,
        build_config:
          service.source_type === "dockerfile" && service.build_config
            ? { ...service.build_config, inline_dockerfile: dockerfileEdit }
            : undefined,
        redeploy,
      });
      onUpdated();
    } finally {
      setSaving(false);
    }
  };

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
        maxW="960px"
        maxH="90vh"
        display="flex"
        flexDirection="column"
        bg="#111622"
        border="1px solid #2A3852"
        borderRadius="xl"
        boxShadow="0 24px 64px rgba(0,0,0,0.65)"
        overflow="hidden"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Top Bar */}
        <Flex justify="space-between" align="center" px={6} py={4} borderBottom="1px solid #1E283B">
          <HStack gap={3}>
            <Box>
              <HStack gap={2.5}>
                <Heading as="h3" size="md" color="#F8FAFC">
                  {service.name}
                </Heading>
                <StatusBadge status={service.status} />
              </HStack>
              <Text fontSize="xs" fontFamily="var(--font-mono)" color="#94A3B8" mt={0.5}>
                {service.image} · /proxy/{service.name}/
              </Text>
            </Box>
          </HStack>
          <HStack gap={2}>
            <Button
              size="xs"
              bg="#0284C7"
              color="white"
              _hover={{ bg: "#0369A1" }}
              onClick={async () => {
                await api.deployService(service.id);
                onUpdated();
                setTab("logs");
              }}
            >
              <Play size={12} />
              Redeploy
            </Button>
            <Button size="xs" variant="ghost" color="#94A3B8" onClick={onClose}>
              <X size={16} />
            </Button>
          </HStack>
        </Flex>

        {/* Tab Strip */}
        <HStack gap={1} px={6} py={2.5} bg="#0D121D" borderBottom="1px solid #1E283B">
          {(
            [
              ["overview", "Replicas & Networking"],
              ["logs", `Live Logs (${logs.length})`],
              ["env", "Env & Build Config"],
              ["deployments", `Deployments (${deployments.length})`],
            ] as [TabId, string][]
          ).map(([id, label]) => (
            <Button
              key={id}
              size="xs"
              bg={tab === id ? "#1A2538" : "transparent"}
              color={tab === id ? "#38BDF8" : "#94A3B8"}
              border="1px solid"
              borderColor={tab === id ? "#2C4266" : "transparent"}
              _hover={{ color: "#F8FAFC" }}
              onClick={() => setTab(id)}
            >
              {label}
            </Button>
          ))}
        </HStack>

        {/* Body */}
        <Box p={6} overflowY="auto" flex="1">
          {tab === "overview" && (
            <VStack align="stretch" gap={5}>
              {/* Flat Scaling & Proxy Strip */}
              <Flex
                wrap="wrap"
                gap={6}
                pb={4}
                borderBottom="1px solid #1E283B"
                align="center"
              >
                <Box>
                  <Text fontSize="10px" color="#64748B" textTransform="uppercase" letterSpacing="0.06em">Replicas</Text>
                  <HStack gap={2} mt={1}>
                    <Text fontSize="lg" fontWeight="700" fontFamily="var(--font-mono)" color="#F8FAFC">
                      {service.replicas}
                    </Text>
                    <Button
                      size="2xs"
                      variant="outline"
                      borderColor="#263248"
                      color="#CBD5E1"
                      disabled={scaling || service.replicas <= 0}
                      onClick={() => handleScale(-1)}
                    >
                      <Minus size={11} />
                    </Button>
                    <Button
                      size="2xs"
                      variant="outline"
                      borderColor="#263248"
                      color="#CBD5E1"
                      disabled={scaling}
                      onClick={() => handleScale(1)}
                    >
                      <Plus size={11} />
                    </Button>
                  </HStack>
                </Box>

                <Box pl={{ md: 6 }} borderLeft={{ md: "1px solid #1E283B" }}>
                  <Text fontSize="10px" color="#64748B" textTransform="uppercase" letterSpacing="0.06em">Overlay Proxy</Text>
                  <Code mt={1.5} display="block" bg="transparent" color="#38BDF8" px={0} fontSize="xs">
                    /proxy/{service.name}/
                  </Code>
                </Box>

                <Box pl={{ md: 6 }} borderLeft={{ md: "1px solid #1E283B" }}>
                  <Text fontSize="10px" color="#64748B" textTransform="uppercase" letterSpacing="0.06em">Resources / Port</Text>
                  <Text fontSize="xs" fontFamily="var(--font-mono)" color="#E2E8F0" mt={1.5}>
                    {service.cpu_limit} vCPU · {service.memory_limit_mb} MB · :{service.ports?.[0]?.container_port ?? 80}/tcp
                  </Text>
                </Box>
              </Flex>

              {/* Active Replicas Table */}
              <Box>
                <Text fontSize="xs" fontWeight="700" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={2}>
                  Running Containerd Tasks on VXLAN Overlay
                </Text>
                <Box bg="#0B0E14" border="1px solid #1E283B" borderRadius="md" overflowX="auto">
                  <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)">
                    <Box as="thead" bg="#141B29" color="#94A3B8" textAlign="left">
                      <Box as="tr">
                        <Box as="th" p={2.5}>Replica ID</Box>
                        <Box as="th" p={2.5}>Worker Node</Box>
                        <Box as="th" p={2.5}>VXLAN Overlay IP</Box>
                        <Box as="th" p={2.5}>PID</Box>
                        <Box as="th" p={2.5}>CPU / Mem</Box>
                        <Box as="th" p={2.5}>Status</Box>
                      </Box>
                    </Box>
                    <Box as="tbody" color="#E2E8F0">
                      {!service.instances || service.instances.length === 0 ? (
                        <tr><td colSpan={6} style={{ padding: "16px", color: "#64748B" }}>No container replicas currently running.</td></tr>
                      ) : (
                        service.instances.map((inst) => (
                          <Box as="tr" key={inst.id} borderTop="1px solid #192233">
                            <Box as="td" p={2.5} fontWeight="600">{inst.id}</Box>
                            <Box as="td" p={2.5}>{inst.node_id}</Box>
                            <Box as="td" p={2.5} color="#38BDF8">{inst.overlay_ip}</Box>
                            <Box as="td" p={2.5} color="#94A3B8">{inst.pid || "—"}</Box>
                            <Box as="td" p={2.5} color="#CBD5E1">
                              {inst.cpu_percent ? `${inst.cpu_percent.toFixed(1)}%` : "—"} / {inst.memory_mb ? `${inst.memory_mb}MB` : "—"}
                            </Box>
                            <Box as="td" p={2.5}><StatusBadge status={inst.status} /></Box>
                          </Box>
                        ))
                      )}
                    </Box>
                  </Box>
                </Box>
              </Box>
            </VStack>
          )}

          {tab === "logs" && (
            <VStack align="stretch" gap={3}>
              <Flex justify="space-between" align="center" wrap="wrap" gap={2}>
                <HStack gap={1.5}>
                  {["all", "build", "stdout", "stderr", "system"].map((st) => (
                    <Button
                      key={st}
                      size="2xs"
                      bg={streamFilter === st ? "#1E293B" : "#0B0E14"}
                      border="1px solid"
                      borderColor={streamFilter === st ? "#38BDF8" : "#1E283B"}
                      color={streamFilter === st ? "#F8FAFC" : "#94A3B8"}
                      onClick={() => setStreamFilter(st)}
                    >
                      {st}
                    </Button>
                  ))}
                </HStack>
                <HStack gap={2} fontSize="xs" color="#34D399">
                  <Box w="6px" h="6px" borderRadius="full" bg="#10B981" className="status-pulse" />
                  <Text fontFamily="var(--font-mono)">SSE live stream connected</Text>
                </HStack>
              </Flex>

              <Box
                bg="#070A0F"
                border="1px solid #1E283B"
                borderRadius="md"
                p={3.5}
                h="400px"
                overflowY="auto"
                fontFamily="var(--font-mono)"
                fontSize="xs"
                lineHeight="1.65"
              >
                {filteredLogs.length === 0 ? (
                  <Flex h="full" align="center" justify="center" color="#475569" gap={2}>
                    <Terminal size={15} />
                    <Text>Waiting for build or container log output...</Text>
                  </Flex>
                ) : (
                  filteredLogs.map((l, idx) => (
                    <Box key={idx} whiteSpace="pre-wrap" wordBreak="break-word">
                      <Box as="span" color="#475569" mr={2}>
                        {new Date(l.timestamp_ms).toLocaleTimeString()}
                      </Box>
                      <Box
                        as="span"
                        mr={2}
                        fontWeight="600"
                        color={
                          l.stream === "stderr"
                            ? "#FB7185"
                            : l.stream === "build"
                            ? "#FBBF24"
                            : l.stream === "system"
                            ? "#38BDF8"
                            : "#34D399"
                        }
                      >
                        [{l.node_id}/{l.stream}]
                      </Box>
                      <Box as="span" color="#E2E8F0">
                        {l.line}
                      </Box>
                    </Box>
                  ))
                )}
                <div ref={logEndRef} />
              </Box>
            </VStack>
          )}

          {tab === "env" && (
            <VStack align="stretch" gap={4}>
              {service.source_type === "image" ? (
                <Box>
                  <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1.5}>Container Image</Text>
                  <Input
                    size="sm"
                    bg="#0B0E14"
                    borderColor="#263248"
                    color="#F8FAFC"
                    fontFamily="var(--font-mono)"
                    value={imageEdit}
                    onChange={(e) => setImageEdit(e.target.value)}
                  />
                </Box>
              ) : (
                <Box>
                  <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1.5}>Inline Dockerfile</Text>
                  <Textarea
                    rows={7}
                    bg="#070A0F"
                    borderColor="#263248"
                    color="#E2E8F0"
                    fontFamily="var(--font-mono)"
                    fontSize="xs"
                    value={dockerfileEdit}
                    onChange={(e) => setDockerfileEdit(e.target.value)}
                  />
                </Box>
              )}

              <Box>
                <Flex justify="space-between" align="center" mb={2}>
                  <Text fontSize="xs" fontWeight="600" color="#CBD5E1">Environment Variables</Text>
                  <Button
                    size="2xs"
                    variant="outline"
                    borderColor="#263248"
                    color="#94A3B8"
                    onClick={() => setEnvRows([...envRows, { key: "", value: "" }])}
                  >
                    <Plus size={12} /> Add Env
                  </Button>
                </Flex>
                <VStack align="stretch" gap={2}>
                  {envRows.map((row, idx) => (
                    <HStack key={idx} gap={2}>
                      <Input
                        size="xs"
                        bg="#0B0E14"
                        borderColor="#263248"
                        color="#F8FAFC"
                        fontFamily="var(--font-mono)"
                        placeholder="KEY"
                        value={row.key}
                        onChange={(e) => {
                          const next = [...envRows];
                          next[idx].key = e.target.value;
                          setEnvRows(next);
                        }}
                      />
                      <Input
                        size="xs"
                        bg="#0B0E14"
                        borderColor="#263248"
                        color="#F8FAFC"
                        fontFamily="var(--font-mono)"
                        placeholder="VALUE"
                        value={row.value}
                        onChange={(e) => {
                          const next = [...envRows];
                          next[idx].value = e.target.value;
                          setEnvRows(next);
                        }}
                      />
                      <Button
                        size="xs"
                        variant="ghost"
                        color="#64748B"
                        onClick={() => setEnvRows(envRows.filter((_, i) => i !== idx))}
                      >
                        <Trash2 size={13} />
                      </Button>
                    </HStack>
                  ))}
                </VStack>
              </Box>

              <Separator borderColor="#1E283B" />
              <Flex justify="flex-end" gap={2}>
                <Button size="sm" variant="outline" borderColor="#263248" color="#CBD5E1" loading={saving} onClick={() => handleSaveConfig(false)}>
                  Save Only
                </Button>
                <Button size="sm" bg="#0284C7" color="white" _hover={{ bg: "#0369A1" }} loading={saving} onClick={() => handleSaveConfig(true)}>
                  <RefreshCw size={13} />
                  Save &amp; Redeploy
                </Button>
              </Flex>
            </VStack>
          )}

          {tab === "deployments" && (
            <VStack align="stretch" gap={4}>
              {deployments.length === 0 ? (
                <Text fontSize="sm" color="#64748B">No deployments recorded yet.</Text>
              ) : (
                <VStack align="stretch" gap={2}>
                  {deployments.map((d) => (
                    <Box
                      key={d.id}
                      p={3}
                      bg={selectedDeployId === d.id ? "#162033" : "#0B0E14"}
                      border="1px solid"
                      borderColor={selectedDeployId === d.id ? "#38BDF8" : "#1E283B"}
                      borderRadius="md"
                      cursor="pointer"
                      onClick={() => setSelectedDeployId(d.id)}
                    >
                      <Flex justify="space-between" align="center">
                        <Box>
                          <HStack gap={2}>
                            <Text fontSize="xs" fontWeight="700" fontFamily="var(--font-mono)" color="#F8FAFC">
                              {d.id}
                            </Text>
                            <Text fontSize="xs" color="#94A3B8">trigger: {d.trigger}</Text>
                          </HStack>
                          <Text fontSize="xs" fontFamily="var(--font-mono)" color="#64748B" mt={0.5}>
                            {d.image} · builder: {d.builder_node || "auto"}
                          </Text>
                        </Box>
                        <StatusBadge status={d.status} />
                      </Flex>
                    </Box>
                  ))}
                </VStack>
              )}

              {selectedDeployId && (
                <Box>
                  <Text fontSize="xs" fontWeight="600" color="#94A3B8" mb={2}>
                    Build &amp; Scheduling Logs — {selectedDeployId}
                  </Text>
                  <Box
                    bg="#070A0F"
                    border="1px solid #1E283B"
                    borderRadius="md"
                    p={3}
                    maxH="220px"
                    overflowY="auto"
                    fontFamily="var(--font-mono)"
                    fontSize="xs"
                  >
                    {deployLogs.length === 0 ? (
                      <Text color="#64748B">No logs recorded for this deployment.</Text>
                    ) : (
                      deployLogs.map((l, i) => (
                        <Box key={i} color="#CBD5E1">
                          <Box as="span" color="#475569" mr={2}>{new Date(l.timestamp_ms).toLocaleTimeString()}</Box>
                          {l.line}
                        </Box>
                      ))
                    )}
                  </Box>
                </Box>
              )}
            </VStack>
          )}
        </Box>
      </Box>
    </Flex>
  );
}
