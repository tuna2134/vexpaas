"use client";

import { useEffect, useState } from "react";
import {
  Box,
  Button,
  Code,
  Flex,
  Heading,
  HStack,
  Input,
  NativeSelect,
  Text,
  VStack,
} from "@chakra-ui/react";
import {
  Check,
  Copy,
  Globe,
  Lock,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { api } from "@/lib/api";
import type { IngressStatus, Service, TLSMode } from "@/lib/types";

interface IngressViewProps {
  ingress: IngressStatus | null;
  services: Service[];
  onRefresh: () => void;
}

type InspectorTab = "dns" | "caddyfile" | "corefile" | "caddyjson";

export function IngressView({ ingress, services, onRefresh }: IngressViewProps) {
  const [adding, setAdding] = useState(false);
  const [domain, setDomain] = useState("");
  const [serviceId, setServiceId] = useState("");
  const [targetPort, setTargetPort] = useState("");
  const [pathPrefix, setPathPrefix] = useState("");
  const [tlsMode, setTlsMode] = useState<TLSMode>("letsencrypt");
  const [acmeEmail, setAcmeEmail] = useState("");
  const [useCoreDNS, setUseCoreDNS] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [globalAcmeEmail, setGlobalAcmeEmail] = useState(ingress?.acme_email || "");
  const [savingGlobal, setSavingGlobal] = useState(false);
  const [inspectorTab, setInspectorTab] = useState<InspectorTab>("dns");
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (ingress?.acme_email && !globalAcmeEmail) {
      setGlobalAcmeEmail(ingress.acme_email);
    }
  }, [ingress?.acme_email]);

  useEffect(() => {
    if (!serviceId && services.length > 0) {
      setServiceId(services[0].id);
      setTargetPort(String(services[0].ports?.[0]?.container_port ?? 80));
    }
  }, [services, serviceId]);

  const routes = ingress?.routes || [];
  const dnsRecords = ingress?.dns_records || [];
  const letsEncryptCount = routes.filter(
    (r) => r.enabled && (r.tls_mode === "letsencrypt" || r.tls_mode === "letsencrypt_staging")
  ).length;

  const handleCreateRoute = async () => {
    setError(null);
    if (!domain.trim()) {
      setError("Domain is required (e.g. app.example.com).");
      return;
    }
    if (!serviceId) {
      setError("Select a target service.");
      return;
    }
    const emailToUse = acmeEmail.trim() || ingress?.acme_email || globalAcmeEmail.trim();
    if ((tlsMode === "letsencrypt" || tlsMode === "letsencrypt_staging") && !emailToUse) {
      setError("Let's Encrypt email is required for ACME certificate issuance.");
      return;
    }

    setSubmitting(true);
    try {
      await api.createIngressRoute({
        service_id: serviceId,
        domain: domain.trim(),
        path_prefix: pathPrefix.trim() || undefined,
        target_port: parseInt(targetPort, 10) || undefined,
        tls_mode: tlsMode,
        acme_email: emailToUse || undefined,
        force_https: tlsMode !== "none",
        use_coredns_upstream: useCoreDNS,
      });
      setDomain("");
      setPathPrefix("");
      setAdding(false);
      onRefresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to create domain route");
    } finally {
      setSubmitting(false);
    }
  };

  const handleSaveGlobalACME = async () => {
    setSavingGlobal(true);
    setError(null);
    try {
      await api.updateIngressConfig({ acme_email: globalAcmeEmail.trim() });
      onRefresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to update ACME config");
    } finally {
      setSavingGlobal(false);
    }
  };

  const handleReload = async () => {
    setReloading(true);
    try {
      await api.reloadIngress();
      onRefresh();
    } finally {
      setReloading(false);
    }
  };

  const copyConfig = async (text: string) => {
    await navigator.clipboard?.writeText(text);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  const activeConfigText =
    inspectorTab === "caddyfile"
      ? ingress?.caddyfile || ""
      : inspectorTab === "corefile"
      ? `${ingress?.corefile || ""}\n# --- hosts.vexpaas ---\n${ingress?.coredns_hosts || ""}`
      : ingress?.caddy_json || "";

  return (
    <VStack align="stretch" gap={8}>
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
            Domains &amp; Reverse Proxy
          </Heading>
          <Text fontSize="sm" color="#7E8FA8" mt={1}>
            CoreDNS internal service discovery + Caddy domain reverse proxy with optional automatic Let&apos;s Encrypt HTTPS.
          </Text>
        </Box>
        <HStack gap={2}>
          <Button
            size="sm"
            variant="outline"
            borderColor="#263248"
            color="#CBD5E1"
            loading={reloading}
            onClick={handleReload}
          >
            <RefreshCw size={14} />
            Sync CoreDNS &amp; Caddy
          </Button>
          <Button
            id="ingress-add-route-btn"
            size="sm"
            bg="#0284C7"
            color="white"
            _hover={{ bg: "#0369A1" }}
            onClick={() => setAdding((v) => !v)}
          >
            <Plus size={15} />
            Add Domain
          </Button>
        </HStack>
      </Flex>

      {/* Flat Status Metrics Strip */}
      <Flex wrap="wrap" gap={{ base: 6, md: 0 }} pb={6} borderBottom="1px solid #1A2233">
        <MetricCell
          label="CoreDNS"
          value={ingress?.coredns_running ? "Active" : "Config Ready"}
          sub={`${ingress?.coredns_driver || "coredns"} · UDP ${ingress?.coredns_addr || ":1053"}`}
          accent={ingress?.coredns_running ? "#34D399" : "#FBBF24"}
        />
        <MetricCell
          label="Caddy Proxy"
          value={ingress?.caddy_running ? "Live Admin API" : "Host Proxy + Config"}
          sub={`:${ingress?.caddy_http_port ?? 80} / :${ingress?.caddy_https_port ?? 443} · ${ingress?.caddy_admin_url || "127.0.0.1:2019"}`}
          accent={ingress?.caddy_running ? "#34D399" : "#38BDF8"}
          withDivider
        />
        <MetricCell
          label="Let's Encrypt TLS"
          value={`${letsEncryptCount} / ${routes.length}`}
          sub={ingress?.acme_email ? `ACME ${ingress.acme_email}` : "Set ACME email below"}
          withDivider
        />
        <MetricCell
          label="DNS Records"
          value={`${dnsRecords.length}`}
          sub="*.vexpaas.internal + custom domains"
          withDivider
        />
      </Flex>

      {/* Inline Add Domain Route Form */}
      {adding && (
        <Box pb={6} borderBottom="1px solid #1A2233">
          <Text fontSize="xs" fontWeight="600" color="#94A3B8" textTransform="uppercase" letterSpacing="0.06em" mb={3}>
            Configure Domain Reverse Proxy &amp; TLS Certificate
          </Text>
          <Flex gap={3} wrap="wrap" align="flex-end">
            <Box flex="1.3" minW="210px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Domain</Text>
              <Input
                id="ingress-domain-input"
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="api.example.com"
                value={domain}
                onChange={(e) => setDomain(e.target.value)}
              />
            </Box>

            <Box flex="1" minW="180px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Target Service</Text>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  id="ingress-service-select"
                  bg="#080B10"
                  color="#F8FAFC"
                  borderColor="#222D42"
                  value={serviceId}
                  onChange={(e) => {
                    const id = e.target.value;
                    setServiceId(id);
                    const svc = services.find((s) => s.id === id);
                    if (svc) setTargetPort(String(svc.ports?.[0]?.container_port ?? 80));
                  }}
                >
                  {services.map((s) => (
                    <option key={s.id} value={s.id} style={{ background: "#080B10" }}>
                      {s.name} (:{s.ports?.[0]?.container_port ?? 80})
                    </option>
                  ))}
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>

            <Box w="90px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Port</Text>
              <Input
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                value={targetPort}
                onChange={(e) => setTargetPort(e.target.value)}
              />
            </Box>

            <Box w="120px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>Path Prefix</Text>
              <Input
                size="sm"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                fontFamily="var(--font-mono)"
                placeholder="/ (all)"
                value={pathPrefix}
                onChange={(e) => setPathPrefix(e.target.value)}
              />
            </Box>

            <Box flex="1.1" minW="195px">
              <Text fontSize="xs" color="#CBD5E1" mb={1}>TLS / Let&apos;s Encrypt</Text>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  id="ingress-tls-select"
                  bg="#080B10"
                  color="#F8FAFC"
                  borderColor="#222D42"
                  value={tlsMode}
                  onChange={(e) => setTlsMode(e.target.value as TLSMode)}
                >
                  <option value="letsencrypt" style={{ background: "#080B10" }}>
                    Let&apos;s Encrypt (Auto HTTPS)
                  </option>
                  <option value="letsencrypt_staging" style={{ background: "#080B10" }}>
                    Let&apos;s Encrypt Staging (Test)
                  </option>
                  <option value="internal" style={{ background: "#080B10" }}>
                    Caddy Internal CA (.local)
                  </option>
                  <option value="none" style={{ background: "#080B10" }}>
                    HTTP Only (No TLS)
                  </option>
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>

            {(tlsMode === "letsencrypt" || tlsMode === "letsencrypt_staging") && (
              <Box flex="1.1" minW="200px">
                <Text fontSize="xs" color="#CBD5E1" mb={1}>Let&apos;s Encrypt Email</Text>
                <Input
                  id="ingress-acme-email-input"
                  size="sm"
                  bg="#080B10"
                  borderColor="#222D42"
                  color="#F8FAFC"
                  placeholder={ingress?.acme_email || "ops@example.com"}
                  value={acmeEmail}
                  onChange={(e) => setAcmeEmail(e.target.value)}
                />
              </Box>
            )}
          </Flex>

          <Flex justify="space-between" align="center" mt={4} wrap="wrap" gap={3}>
            <HStack gap={2} as="label" cursor="pointer" fontSize="xs" color="#94A3B8">
              <input
                type="checkbox"
                checked={useCoreDNS}
                onChange={(e) => setUseCoreDNS(e.target.checked)}
              />
              <Text>
                Route upstream via CoreDNS service discovery (<Code fontSize="11px" bg="transparent" color="#38BDF8">*.vexpaas.internal</Code>) instead of static VXLAN IPs
              </Text>
            </HStack>

            <HStack gap={2}>
              <Button size="sm" variant="ghost" color="#94A3B8" onClick={() => setAdding(false)}>
                Cancel
              </Button>
              <Button
                id="ingress-create-submit"
                size="sm"
                bg="#0284C7"
                color="white"
                _hover={{ bg: "#0369A1" }}
                loading={submitting}
                onClick={handleCreateRoute}
              >
                Save Route &amp; Reload Caddy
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

      {/* Domain Reverse Proxy Routes Table */}
      <Box>
        <Flex justify="space-between" align="baseline" mb={3} wrap="wrap" gap={2}>
          <HStack gap={2}>
            <Globe size={16} color="#38BDF8" />
            <Heading as="h2" size="md" fontWeight="600" color="#F8FAFC">
              Domain Reverse Proxy Rules
            </Heading>
          </HStack>
          <HStack gap={2}>
            <Text fontSize="xs" color="#64748B">Default Let&apos;s Encrypt Email:</Text>
            <Input
              size="xs"
              w="210px"
              bg="#080B10"
              borderColor="#222D42"
              color="#F8FAFC"
              placeholder="admin@example.com"
              value={globalAcmeEmail}
              onChange={(e) => setGlobalAcmeEmail(e.target.value)}
            />
            <Button
              size="xs"
              variant="outline"
              borderColor="#263248"
              color="#CBD5E1"
              loading={savingGlobal}
              onClick={handleSaveGlobalACME}
            >
              Save
            </Button>
          </HStack>
        </Flex>

        {routes.length === 0 ? (
          <Box py={10} textAlign="center" borderTop="1px solid #1A2233">
            <Text fontSize="sm" color="#94A3B8">
              No custom domains configured yet. Click <strong>Add Domain</strong> to map a domain to any service with optional Let&apos;s Encrypt HTTPS.
            </Text>
          </Box>
        ) : (
          <Box overflowX="auto" borderTop="1px solid #1A2233">
            <Box as="table" w="full" fontSize="xs" style={{ borderCollapse: "collapse" }}>
              <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
                <Box as="tr" borderBottom="1px solid #1A2233">
                  <Box as="th" py={2.5} pr={4} fontWeight="600">Domain</Box>
                  <Box as="th" py={2.5} px={3} fontWeight="600">Target Service</Box>
                  <Box as="th" py={2.5} px={3} fontWeight="600">TLS / Let&apos;s Encrypt</Box>
                  <Box as="th" py={2.5} px={3} fontWeight="600">Caddy Upstream (CoreDNS / VXLAN)</Box>
                  <Box as="th" py={2.5} pl={3} textAlign="right" fontWeight="600">Actions</Box>
                </Box>
              </Box>
              <Box as="tbody">
                {routes.map((rt) => {
                  const isHTTPS = rt.tls_mode !== "none";
                  return (
                    <Box
                      as="tr"
                      key={rt.id}
                      borderBottom="1px solid #151C2A"
                      _hover={{ bg: "rgba(255,255,255,0.02)" }}
                    >
                      <Box as="td" py={3.5} pr={4} verticalAlign="top" fontFamily="var(--font-mono)">
                        <HStack gap={2}>
                          {isHTTPS ? <Lock size={13} color="#34D399" /> : <Globe size={13} color="#64748B" />}
                          <Text fontWeight="600" fontSize="sm" color="#F8FAFC">
                            {isHTTPS ? "https://" : "http://"}
                            {rt.domain}
                            {rt.path_prefix && rt.path_prefix !== "/" ? rt.path_prefix : ""}
                          </Text>
                        </HStack>
                        <Text fontSize="11px" color="#64748B" mt={0.5}>
                          {rt.workspace_name || rt.workspace_id}
                        </Text>
                      </Box>

                      <Box as="td" py={3.5} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                        <Text color="#E2E8F0" fontWeight="600" fontFamily="var(--font-sans)">
                          {rt.service_name}
                        </Text>
                        <Text fontSize="11px" color="#64748B" mt={0.5}>
                          port :{rt.target_port}
                        </Text>
                      </Box>

                      <Box as="td" py={3.5} px={3} verticalAlign="top">
                        <TLSBadge mode={rt.tls_mode} email={rt.acme_email || ingress?.acme_email} />
                      </Box>

                      <Box as="td" py={3.5} px={3} verticalAlign="top" fontFamily="var(--font-mono)">
                        {(rt.upstreams || []).map((u, idx) => (
                          <Text key={idx} fontSize="11px" color="#38BDF8" whiteSpace="nowrap">
                            {u}
                          </Text>
                        ))}
                        <Text fontSize="10px" color="#64748B" mt={0.5}>
                          {rt.use_coredns_upstream ? "via CoreDNS round-robin" : "direct VXLAN IPs"}
                        </Text>
                      </Box>

                      <Box as="td" py={3.5} pl={3} verticalAlign="top" textAlign="right">
                        <HStack justify="flex-end" gap={1}>
                          <Button
                            size="2xs"
                            variant="ghost"
                            color={rt.tls_mode === "letsencrypt" ? "#34D399" : "#94A3B8"}
                            _hover={{ bg: "#141E30", color: "#38BDF8" }}
                            onClick={async () => {
                              const nextMode: TLSMode =
                                rt.tls_mode === "letsencrypt" ? "none" : "letsencrypt";
                              await api.updateIngressRoute(rt.id, {
                                tls_mode: nextMode,
                                acme_email: rt.acme_email || globalAcmeEmail || "admin@example.com",
                              });
                              onRefresh();
                            }}
                          >
                            <ShieldCheck size={13} />
                            {rt.tls_mode === "letsencrypt" ? "Disable TLS" : "Enable LE"}
                          </Button>
                          <Button
                            size="2xs"
                            variant="ghost"
                            color="#64748B"
                            _hover={{ color: "#FB7185", bg: "rgba(244,63,94,0.1)" }}
                            onClick={async () => {
                              await api.deleteIngressRoute(rt.id);
                              onRefresh();
                            }}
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
      </Box>

      {/* CoreDNS Records & Generated Caddyfile / Corefile / Caddy JSON */}
      <Box>
        <Flex justify="space-between" align="center" mb={3} wrap="wrap" gap={2}>
          <HStack gap={1}>
            {(
              [
                ["dns", `CoreDNS Records (${dnsRecords.length})`],
                ["caddyfile", "Caddyfile"],
                ["corefile", "Corefile & Hosts"],
                ["caddyjson", "Caddy Admin JSON"],
              ] as [InspectorTab, string][]
            ).map(([id, label]) => (
              <Button
                key={id}
                id={`ingress-tab-${id}`}
                size="xs"
                variant="ghost"
                bg={inspectorTab === id ? "#151D2E" : "transparent"}
                color={inspectorTab === id ? "#38BDF8" : "#7E8FA8"}
                onClick={() => setInspectorTab(id)}
              >
                {label}
              </Button>
            ))}
          </HStack>

          {inspectorTab !== "dns" && (
            <Button
              size="xs"
              variant="outline"
              borderColor="#263248"
              color="#CBD5E1"
              onClick={() => copyConfig(activeConfigText)}
            >
              {copied ? <Check size={13} color="#10B981" /> : <Copy size={13} />}
              {copied ? "Copied" : "Copy Config"}
            </Button>
          )}
        </Flex>

        {inspectorTab === "dns" ? (
          <Box overflowX="auto" borderTop="1px solid #1A2233">
            <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)" style={{ borderCollapse: "collapse" }}>
              <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase" letterSpacing="0.06em">
                <Box as="tr" borderBottom="1px solid #1A2233">
                  <Box as="th" py={2} pr={4} fontWeight="600">DNS Hostname</Box>
                  <Box as="th" py={2} px={3} fontWeight="600">Type</Box>
                  <Box as="th" py={2} px={3} fontWeight="600">Resolved Addresses (VXLAN / Ingress)</Box>
                  <Box as="th" py={2} pl={3} textAlign="right" fontWeight="600">Service</Box>
                </Box>
              </Box>
              <Box as="tbody">
                {dnsRecords.length === 0 ? (
                  <tr>
                    <td colSpan={4} style={{ padding: "16px", color: "#64748B" }}>
                      No DNS records yet. Deploy a service or add a domain route.
                    </td>
                  </tr>
                ) : (
                  dnsRecords.map((rec, idx) => (
                    <Box as="tr" key={idx} borderBottom="1px solid #151C2A">
                      <Box as="td" py={2.5} pr={4} color="#E2E8F0" fontWeight="600">
                        {rec.hostname}
                      </Box>
                      <Box as="td" py={2.5} px={3} color="#FBBF24">
                        {rec.type}
                      </Box>
                      <Box as="td" py={2.5} px={3} color="#34D399">
                        {rec.addresses.join(", ")}
                      </Box>
                      <Box as="td" py={2.5} pl={3} textAlign="right" color="#94A3B8">
                        {rec.service_name || "—"}
                        {rec.vni ? ` · VNI ${rec.vni}` : ""}
                      </Box>
                    </Box>
                  ))
                )}
              </Box>
            </Box>
          </Box>
        ) : (
          <Code
            display="block"
            whiteSpace="pre"
            overflowX="auto"
            maxH="380px"
            overflowY="auto"
            p={4}
            borderRadius="md"
            bg="#080B10"
            border="1px solid #1A2233"
            color="#CBD5E1"
            fontSize="xs"
          >
            {activeConfigText || "# Loading configuration..."}
          </Code>
        )}
      </Box>
    </VStack>
  );
}

function MetricCell({
  label,
  value,
  sub,
  accent,
  withDivider,
}: {
  label: string;
  value: string;
  sub: string;
  accent?: string;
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
      <Text fontSize="lg" fontWeight="700" color={accent || "#F8FAFC"} mt={1}>
        {value}
      </Text>
      <Text fontSize="11px" color="#64748B" mt={0.5} fontFamily="var(--font-mono)" truncate>
        {sub}
      </Text>
    </Box>
  );
}

function TLSBadge({ mode, email }: { mode: TLSMode; email?: string }) {
  if (mode === "letsencrypt") {
    return (
      <Box>
        <Text fontSize="xs" fontWeight="600" color="#34D399">
          Let&apos;s Encrypt (ACME)
        </Text>
        <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B" mt={0.5}>
          {email || "auto"}
        </Text>
      </Box>
    );
  }
  if (mode === "letsencrypt_staging") {
    return (
      <Box>
        <Text fontSize="xs" fontWeight="600" color="#FBBF24">
          Let&apos;s Encrypt Staging
        </Text>
        <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B" mt={0.5}>
          {email || "staging CA"}
        </Text>
      </Box>
    );
  }
  if (mode === "internal") {
    return (
      <Box>
        <Text fontSize="xs" fontWeight="600" color="#38BDF8">
          Caddy Internal CA
        </Text>
        <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B" mt={0.5}>
          self-signed TLS
        </Text>
      </Box>
    );
  }
  return (
    <Text fontSize="xs" color="#64748B" fontFamily="var(--font-mono)">
      HTTP only
    </Text>
  );
}
