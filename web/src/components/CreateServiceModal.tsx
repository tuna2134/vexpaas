"use client";

import { useState } from "react";
import {
  Box,
  Button,
  Flex,
  Grid,
  Heading,
  HStack,
  Input,
  NativeSelect,
  Separator,
  Text,
  Textarea,
  VStack,
} from "@chakra-ui/react";
import { Container, FileCode2, GitBranch, Plus, Trash2, X } from "lucide-react";
import { api } from "@/lib/api";
import type { ClusterNode, Project } from "@/lib/types";

interface CreateServiceModalProps {
  open: boolean;
  onClose: () => void;
  onCreated: () => void;
  nodes: ClusterNode[];
  projects: Project[];
}

const IMAGE_PRESETS = [
  { name: "edge-nginx", image: "nginx:alpine", port: 80 },
  { name: "cache-redis", image: "redis:7-alpine", port: 6379 },
  { name: "app-postgres", image: "postgres:16-alpine", port: 5432 },
  { name: "whoami-demo", image: "traefik/whoami:latest", port: 80 },
];

const DOCKERFILE_TEMPLATES: Record<string, { label: string; port: number; content: string }> = {
  go: {
    label: "Go HTTP API",
    port: 8080,
    content: `FROM golang:1.24-alpine AS builder
WORKDIR /src
RUN printf 'module app\\n\\ngo 1.24\\n' > go.mod && \\
    printf 'package main\\nimport ("fmt";"net/http";"os")\\nfunc main(){http.HandleFunc("/",func(w http.ResponseWriter,r *http.Request){fmt.Fprintf(w,"ok from %%s\\\\n",os.Getenv("VEXPAAS_OVERLAY_IP"))});http.ListenAndServe(":8080",nil)}\\n' > main.go && \\
    go build -o /out/server .

FROM alpine:3.20
WORKDIR /app
COPY --from=builder /out/server ./server
EXPOSE 8080
ENV PORT=8080
CMD ["./server"]`,
  },
  node: {
    label: "Node.js App",
    port: 3000,
    content: `FROM node:22-alpine
WORKDIR /app
RUN printf 'const http = require("http");\\nhttp.createServer((req, res) => { res.end("hello from VexPaaS " + (process.env.VEXPAAS_OVERLAY_IP || "")); }).listen(3000);\\n' > server.js
EXPOSE 3000
ENV NODE_ENV=production
CMD ["node", "server.js"]`,
  },
  python: {
    label: "Python HTTP",
    port: 8000,
    content: `FROM python:3.12-alpine
WORKDIR /app
RUN printf '<h1>Hello from VexPaaS Python</h1>\\n' > index.html
EXPOSE 8000
CMD ["python3", "-m", "http.server", "8000"]`,
  },
};

export function CreateServiceModal({
  open,
  onClose,
  onCreated,
  nodes,
  projects,
}: CreateServiceModalProps) {
  const [sourceType, setSourceType] = useState<"image" | "dockerfile">("image");
  const [dockerfileMode, setDockerfileMode] = useState<"inline" | "git">("inline");
  const [name, setName] = useState("");
  const [projectId, setProjectId] = useState("proj-default");
  const [domain, setDomain] = useState("");
  const [tlsMode, setTlsMode] = useState<"none" | "letsencrypt" | "letsencrypt_staging" | "internal">("none");
  const [acmeEmail, setAcmeEmail] = useState("");
  const [image, setImage] = useState("nginx:alpine");
  const [gitUrl, setGitUrl] = useState("");
  const [gitBranch, setGitBranch] = useState("main");
  const [dockerfilePath, setDockerfilePath] = useState("Dockerfile");
  const [inlineDockerfile, setInlineDockerfile] = useState(DOCKERFILE_TEMPLATES.go.content);
  const [port, setPort] = useState("80");
  const [replicas, setReplicas] = useState("2");
  const [targetNodeId, setTargetNodeId] = useState("");
  const [memoryMb, setMemoryMb] = useState("256");
  const [cpuLimit, setCpuLimit] = useState("0.5");
  const [envRows, setEnvRows] = useState<{ key: string; value: string }[]>([
    { key: "APP_ENV", value: "production" },
  ]);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (!open) return null;

  const workerNodes = nodes.filter((n) => n.role === "worker");

  const handleSubmit = async () => {
    setError(null);
    if (!name.trim()) {
      setError("Service name is required.");
      return;
    }
    setSubmitting(true);
    try {
      const env: Record<string, string> = {};
      for (const row of envRows) {
        if (row.key.trim()) {
          env[row.key.trim()] = row.value;
        }
      }

      const containerPort = parseInt(port, 10) || 80;
      await api.createService({
        project_id: projectId,
        name: name.trim(),
        domain: domain.trim() || undefined,
        tls_mode: domain.trim() ? tlsMode : undefined,
        acme_email: acmeEmail.trim() || undefined,
        source_type: sourceType,
        image: sourceType === "image" ? image.trim() : undefined,
        build_config:
          sourceType === "dockerfile"
            ? dockerfileMode === "git"
              ? {
                  git_url: gitUrl.trim(),
                  git_branch: gitBranch.trim() || "main",
                  dockerfile_path: dockerfilePath.trim() || "Dockerfile",
                }
              : {
                  dockerfile_path: "Dockerfile",
                  inline_dockerfile: inlineDockerfile,
                }
            : undefined,
        replicas: Math.max(1, parseInt(replicas, 10) || 1),
        target_node_id: targetNodeId || undefined,
        ports: [{ container_port: containerPort, protocol: "tcp" }],
        env,
        memory_limit_mb: parseInt(memoryMb, 10) || 256,
        cpu_limit: parseFloat(cpuLimit) || 0.5,
      });

      setName("");
      setDomain("");
      setTlsMode("none");
      onCreated();
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to deploy service");
    } finally {
      setSubmitting(false);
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
        maxW="760px"
        maxH="90vh"
        overflowY="auto"
        bg="#111622"
        border="1px solid #2A3852"
        borderRadius="xl"
        p={6}
        boxShadow="0 24px 64px rgba(0,0,0,0.65)"
        onClick={(e) => e.stopPropagation()}
      >
        <Flex justify="space-between" align="center" mb={4}>
          <Box>
            <Heading as="h3" size="md" color="#F8FAFC">
              Deploy New Service
            </Heading>
            <Text fontSize="xs" color="#94A3B8" mt={0.5}>
              Deploy from an OCI container image or build directly from a Dockerfile across your VXLAN cluster.
            </Text>
          </Box>
          <Button size="xs" variant="ghost" color="#94A3B8" onClick={onClose}>
            <X size={16} />
          </Button>
        </Flex>

        {/* Source Type Selector */}
        <Grid templateColumns="repeat(2, 1fr)" gap={3} mb={5}>
          <Box
            as="button"
            id="source-type-image"
            p={3.5}
            borderRadius="md"
            textAlign="left"
            cursor="pointer"
            bg={sourceType === "image" ? "#172338" : "#0B0E14"}
            border="1px solid"
            borderColor={sourceType === "image" ? "#38BDF8" : "#1E283B"}
            onClick={() => setSourceType("image")}
          >
            <HStack gap={2.5}>
              <Container size={18} color={sourceType === "image" ? "#38BDF8" : "#64748B"} />
              <Box>
                <Text fontSize="sm" fontWeight="600" color="#F8FAFC">
                  Container Image
                </Text>
                <Text fontSize="xs" color="#94A3B8">
                  Pull OCI image via containerd
                </Text>
              </Box>
            </HStack>
          </Box>

          <Box
            as="button"
            id="source-type-dockerfile"
            p={3.5}
            borderRadius="md"
            textAlign="left"
            cursor="pointer"
            bg={sourceType === "dockerfile" ? "#172338" : "#0B0E14"}
            border="1px solid"
            borderColor={sourceType === "dockerfile" ? "#F59E0B" : "#1E283B"}
            onClick={() => {
              setSourceType("dockerfile");
              setPort("8080");
            }}
          >
            <HStack gap={2.5}>
              <FileCode2 size={18} color={sourceType === "dockerfile" ? "#F59E0B" : "#64748B"} />
              <Box>
                <Text fontSize="sm" fontWeight="600" color="#F8FAFC">
                  Dockerfile Build
                </Text>
                <Text fontSize="xs" color="#94A3B8">
                  Build from Git repo or inline Dockerfile
                </Text>
              </Box>
            </HStack>
          </Box>
        </Grid>

        <VStack align="stretch" gap={4}>
          {/* Name & Project */}
          <Grid templateColumns={{ base: "1fr", md: "2fr 1fr" }} gap={3}>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1.5}>
                Service Name
              </Text>
              <Input
                id="create-service-name"
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                placeholder="e.g. billing-api or edge-proxy"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1.5}>
                Workspace (Isolated VXLAN Network)
              </Text>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  id="create-service-workspace"
                  bg="#0B0E14"
                  color="#F8FAFC"
                  borderColor="#263248"
                  value={projectId}
                  onChange={(e) => setProjectId(e.target.value)}
                >
                  {projects.map((p) => (
                    <option key={p.id} value={p.id} style={{ background: "#0B0E14" }}>
                      {p.name} (VNI {p.vni} · {p.network_cidr})
                    </option>
                  ))}
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>
          </Grid>

          {/* Optional Custom Domain & Caddy Let's Encrypt TLS */}
          <Grid templateColumns={{ base: "1fr", md: "1.4fr 1fr 1fr" }} gap={3}>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>
                Custom Domain (Caddy Reverse Proxy)
              </Text>
              <Input
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="optional: app.example.com"
                value={domain}
                onChange={(e) => setDomain(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>
                TLS / Let&apos;s Encrypt
              </Text>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  bg="#0B0E14"
                  color="#F8FAFC"
                  borderColor="#263248"
                  value={tlsMode}
                  onChange={(e) => setTlsMode(e.target.value as "none" | "letsencrypt" | "letsencrypt_staging" | "internal")}
                >
                  <option value="none" style={{ background: "#0B0E14" }}>HTTP Only</option>
                  <option value="letsencrypt" style={{ background: "#0B0E14" }}>Let&apos;s Encrypt (HTTPS)</option>
                  <option value="letsencrypt_staging" style={{ background: "#0B0E14" }}>Let&apos;s Encrypt Staging</option>
                  <option value="internal" style={{ background: "#0B0E14" }}>Caddy Internal CA</option>
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>
                ACME Email
              </Text>
              <Input
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                placeholder="ops@example.com"
                disabled={tlsMode !== "letsencrypt" && tlsMode !== "letsencrypt_staging"}
                value={acmeEmail}
                onChange={(e) => setAcmeEmail(e.target.value)}
              />
            </Box>
          </Grid>

          {/* Source-specific fields */}
          {sourceType === "image" ? (
            <Box>
              <Flex justify="space-between" align="center" mb={1.5}>
                <Text fontSize="xs" fontWeight="600" color="#CBD5E1">
                  Container Image Reference
                </Text>
                <HStack gap={1.5} wrap="wrap">
                  {IMAGE_PRESETS.map((p) => (
                    <Button
                      key={p.name}
                      size="2xs"
                      variant="outline"
                      borderColor="#263248"
                      color="#94A3B8"
                      _hover={{ borderColor: "#38BDF8", color: "#38BDF8" }}
                      onClick={() => {
                        setImage(p.image);
                        setPort(String(p.port));
                        if (!name) setName(p.name);
                      }}
                    >
                      {p.image}
                    </Button>
                  ))}
                </HStack>
              </Flex>
              <Input
                id="create-service-image"
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="docker.io/library/nginx:alpine"
                value={image}
                onChange={(e) => setImage(e.target.value)}
              />
            </Box>
          ) : (
            <Box p={4} bg="#0D121D" border="1px solid #1E283B" borderRadius="md">
              <HStack gap={2} mb={3}>
                <Button
                  size="xs"
                  bg={dockerfileMode === "inline" ? "#1E293B" : "transparent"}
                  color={dockerfileMode === "inline" ? "#F8FAFC" : "#94A3B8"}
                  border="1px solid"
                  borderColor={dockerfileMode === "inline" ? "#38BDF8" : "#1E283B"}
                  onClick={() => setDockerfileMode("inline")}
                >
                  <FileCode2 size={13} />
                  Inline Dockerfile
                </Button>
                <Button
                  size="xs"
                  bg={dockerfileMode === "git" ? "#1E293B" : "transparent"}
                  color={dockerfileMode === "git" ? "#F8FAFC" : "#94A3B8"}
                  border="1px solid"
                  borderColor={dockerfileMode === "git" ? "#38BDF8" : "#1E283B"}
                  onClick={() => setDockerfileMode("git")}
                >
                  <GitBranch size={13} />
                  Git Repository
                </Button>
              </HStack>

              {dockerfileMode === "git" ? (
                <Grid templateColumns={{ base: "1fr", md: "2fr 1fr 1fr" }} gap={3}>
                  <Box>
                    <Text fontSize="xs" color="#94A3B8" mb={1}>Git Repository URL</Text>
                    <Input
                      size="sm"
                      bg="#0B0E14"
                      borderColor="#263248"
                      color="#F8FAFC"
                      fontFamily="var(--font-mono)"
                      placeholder="https://github.com/org/repo.git"
                      value={gitUrl}
                      onChange={(e) => setGitUrl(e.target.value)}
                    />
                  </Box>
                  <Box>
                    <Text fontSize="xs" color="#94A3B8" mb={1}>Branch</Text>
                    <Input
                      size="sm"
                      bg="#0B0E14"
                      borderColor="#263248"
                      color="#F8FAFC"
                      fontFamily="var(--font-mono)"
                      value={gitBranch}
                      onChange={(e) => setGitBranch(e.target.value)}
                    />
                  </Box>
                  <Box>
                    <Text fontSize="xs" color="#94A3B8" mb={1}>Dockerfile Path</Text>
                    <Input
                      size="sm"
                      bg="#0B0E14"
                      borderColor="#263248"
                      color="#F8FAFC"
                      fontFamily="var(--font-mono)"
                      value={dockerfilePath}
                      onChange={(e) => setDockerfilePath(e.target.value)}
                    />
                  </Box>
                </Grid>
              ) : (
                <Box>
                  <Flex justify="space-between" align="center" mb={2}>
                    <Text fontSize="xs" color="#94A3B8">Dockerfile Instructions</Text>
                    <HStack gap={1.5}>
                      {Object.entries(DOCKERFILE_TEMPLATES).map(([k, tpl]) => (
                        <Button
                          key={k}
                          size="2xs"
                          variant="outline"
                          borderColor="#263248"
                          color="#94A3B8"
                          _hover={{ borderColor: "#F59E0B", color: "#FBBF24" }}
                          onClick={() => {
                            setInlineDockerfile(tpl.content);
                            setPort(String(tpl.port));
                          }}
                        >
                          {tpl.label}
                        </Button>
                      ))}
                    </HStack>
                  </Flex>
                  <Textarea
                    id="create-service-dockerfile"
                    rows={7}
                    bg="#080B10"
                    borderColor="#263248"
                    color="#E2E8F0"
                    fontFamily="var(--font-mono)"
                    fontSize="xs"
                    value={inlineDockerfile}
                    onChange={(e) => setInlineDockerfile(e.target.value)}
                  />
                </Box>
              )}
            </Box>
          )}

          {/* Scheduling & Resources */}
          <Grid templateColumns={{ base: "repeat(2, 1fr)", md: "repeat(5, 1fr)" }} gap={3}>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>Port</Text>
              <Input
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                value={port}
                onChange={(e) => setPort(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>Replicas</Text>
              <Input
                size="sm"
                type="number"
                min={1}
                max={16}
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                value={replicas}
                onChange={(e) => setReplicas(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>Memory (MB)</Text>
              <Input
                size="sm"
                type="number"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                value={memoryMb}
                onChange={(e) => setMemoryMb(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>CPU Cores</Text>
              <Input
                size="sm"
                bg="#0B0E14"
                borderColor="#263248"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                value={cpuLimit}
                onChange={(e) => setCpuLimit(e.target.value)}
              />
            </Box>
            <Box>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1" mb={1}>Placement</Text>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  bg="#0B0E14"
                  color="#F8FAFC"
                  borderColor="#263248"
                  value={targetNodeId}
                  onChange={(e) => setTargetNodeId(e.target.value)}
                >
                  <option value="" style={{ background: "#0B0E14" }}>Auto-spread</option>
                  {workerNodes.map((n) => (
                    <option key={n.id} value={n.id} style={{ background: "#0B0E14" }}>
                      {n.id}
                    </option>
                  ))}
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>
          </Grid>

          {/* Environment Variables */}
          <Box>
            <Flex justify="space-between" align="center" mb={2}>
              <Text fontSize="xs" fontWeight="600" color="#CBD5E1">
                Environment Variables
              </Text>
              <Button
                size="2xs"
                variant="outline"
                borderColor="#263248"
                color="#94A3B8"
                onClick={() => setEnvRows([...envRows, { key: "", value: "" }])}
              >
                <Plus size={12} />
                Add Variable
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
                    _hover={{ color: "#FB7185" }}
                    onClick={() => setEnvRows(envRows.filter((_, i) => i !== idx))}
                  >
                    <Trash2 size={13} />
                  </Button>
                </HStack>
              ))}
            </VStack>
          </Box>

          {error && (
            <Box p={3} bg="rgba(244, 63, 94, 0.1)" border="1px solid rgba(244, 63, 94, 0.35)" borderRadius="md" color="#FB7185" fontSize="xs">
              {error}
            </Box>
          )}

          <Separator borderColor="#1E283B" />

          <Flex justify="flex-end" gap={2.5}>
            <Button size="sm" variant="ghost" color="#94A3B8" onClick={onClose}>
              Cancel
            </Button>
            <Button
              id="create-service-submit"
              size="sm"
              bg="#0284C7"
              color="white"
              _hover={{ bg: "#0369A1" }}
              loading={submitting}
              onClick={handleSubmit}
            >
              {sourceType === "dockerfile" ? "Build & Deploy" : "Deploy Container"}
            </Button>
          </Flex>
        </VStack>
      </Box>
    </Flex>
  );
}
