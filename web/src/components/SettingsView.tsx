"use client";

import { useCallback, useEffect, useState } from "react";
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
import { Check, Copy, LogOut, Plus, RefreshCw, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import type { ClusterSummary, SessionPublic, UserPublic } from "@/lib/types";

interface SettingsViewProps {
  cluster: ClusterSummary | null;
  currentUser: UserPublic | null;
  onRefresh: () => void;
  onLoggedOut: () => void;
}

export function SettingsView({
  cluster,
  currentUser,
  onRefresh,
  onLoggedOut,
}: SettingsViewProps) {
  const [name, setName] = useState(cluster?.config.cluster_name || "vexpaas-cluster");
  const [saving, setSaving] = useState(false);
  const [rotating, setRotating] = useState(false);
  const [copied, setCopied] = useState(false);

  // Change password (OWASP re-authentication + 15+ char passphrase)
  const [currentPw, setCurrentPw] = useState("");
  const [newPw, setNewPw] = useState("");
  const [pwMsg, setPwMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [changingPw, setChangingPw] = useState(false);

  // Sessions & Admin Users
  const [sessions, setSessions] = useState<SessionPublic[]>([]);
  const [users, setUsers] = useState<UserPublic[]>([]);
  const [newUsername, setNewUsername] = useState("");
  const [newEmail, setNewEmail] = useState("");
  const [newUserPw, setNewUserPw] = useState("");
  const [newRole, setNewRole] = useState("member");
  const [userMsg, setUserMsg] = useState<string | null>(null);
  const [creatingUser, setCreatingUser] = useState(false);

  const loadSecurityData = useCallback(async () => {
    try {
      const sess = await api.listSessions();
      setSessions(sess || []);
    } catch {
      // ignore
    }
    if (currentUser?.role === "admin") {
      try {
        const list = await api.listUsers();
        setUsers(list || []);
      } catch {
        // ignore
      }
    }
  }, [currentUser?.role]);

  useEffect(() => {
    loadSecurityData();
  }, [loadSecurityData]);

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

  const handleChangePassword = async () => {
    setPwMsg(null);
    setChangingPw(true);
    try {
      await api.changePassword(currentPw, newPw);
      setCurrentPw("");
      setNewPw("");
      setPwMsg({
        ok: true,
        text: "Password updated. All other sessions revoked and current session rotated.",
      });
      loadSecurityData();
    } catch (e) {
      setPwMsg({ ok: false, text: e instanceof Error ? e.message : "Failed to update password" });
    } finally {
      setChangingPw(false);
    }
  };

  const handleCreateUser = async () => {
    setUserMsg(null);
    setCreatingUser(true);
    try {
      await api.createUser({
        username: newUsername,
        email: newEmail,
        password: newUserPw,
        role: newRole,
      });
      setNewUsername("");
      setNewEmail("");
      setNewUserPw("");
      loadSecurityData();
    } catch (e) {
      setUserMsg(e instanceof Error ? e.message : "Failed to create user");
    } finally {
      setCreatingUser(false);
    }
  };

  return (
    <VStack align="stretch" gap={0} maxW="920px">
      <Box pb={5} borderBottom="1px solid #1A2233">
        <Heading as="h1" size="xl" fontWeight="700" letterSpacing="-0.02em" color="#F8FAFC">
          Settings &amp; Security
        </Heading>
        <Text fontSize="sm" color="#7E8FA8" mt={1}>
          Cluster identity, bbolt-backed user accounts, OWASP session controls, and VXLAN join token.
        </Text>
      </Box>

      {/* Cluster Name */}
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
          <Text fontSize="xs" color="#64748B" mt={0.5}>Persisted in bbolt (vexpaas.db).</Text>
        </Box>
        <HStack gap={2} flex="1" maxW="460px">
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

      {/* Change Password (OWASP Re-authentication + Session Rotation) */}
      <Flex
        py={6}
        borderBottom="1px solid #1A2233"
        direction={{ base: "column", md: "row" }}
        justify="space-between"
        align="flex-start"
        gap={4}
      >
        <Box maxW="300px">
          <Text fontSize="sm" fontWeight="600" color="#F8FAFC">Change Password</Text>
          <Text fontSize="xs" color="#64748B" mt={0.5}>
            Requires current password verification. Minimum 15 characters (all characters &amp; spaces allowed). Automatically rotates your session and logs out other devices.
          </Text>
        </Box>
        <VStack align="stretch" flex="1" maxW="460px" gap={2.5}>
          <Input
            type="password"
            autoComplete="current-password"
            size="sm"
            bg="#080B10"
            borderColor="#222D42"
            color="#F8FAFC"
            placeholder="Current password"
            value={currentPw}
            onChange={(e) => setCurrentPw(e.target.value)}
          />
          <Input
            type="password"
            autoComplete="new-password"
            maxLength={128}
            size="sm"
            bg="#080B10"
            borderColor="#222D42"
            color="#F8FAFC"
            placeholder="New passphrase (15–128 chars)"
            value={newPw}
            onChange={(e) => setNewPw(e.target.value)}
          />
          <Flex justify="space-between" align="center">
            <Text fontSize="11px" fontFamily="var(--font-mono)" color={newPw.length >= 15 ? "#34D399" : "#64748B"}>
              Length: {newPw.length} / 15+ chars
            </Text>
            <Button
              size="xs"
              bg="#0284C7"
              color="white"
              _hover={{ bg: "#0369A1" }}
              loading={changingPw}
              onClick={handleChangePassword}
            >
              Update Password
            </Button>
          </Flex>
          {pwMsg && (
            <Text fontSize="xs" color={pwMsg.ok ? "#34D399" : "#FB7185"}>
              {pwMsg.text}
            </Text>
          )}
        </VStack>
      </Flex>

      {/* Active Sessions (OWASP Session Management) */}
      <Box py={6} borderBottom="1px solid #1A2233">
        <Flex justify="space-between" align="center" mb={3} wrap="wrap" gap={2}>
          <Box>
            <Text fontSize="sm" fontWeight="600" color="#F8FAFC">Active Sessions ({sessions.length})</Text>
            <Text fontSize="xs" color="#64748B" mt={0.5}>
              Opaque 256-bit HttpOnly sessions stored as SHA-256 hashes in bbolt (30m idle · 12h absolute · 2h rotation).
            </Text>
          </Box>
          <Button
            size="xs"
            variant="outline"
            borderColor="#3B2028"
            color="#FB7185"
            onClick={async () => {
              await api.logoutAll();
              onLoggedOut();
            }}
          >
            <LogOut size={13} />
            Logout All Devices
          </Button>
        </Flex>

        <Box overflowX="auto" borderTop="1px solid #1A2233">
          <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)" style={{ borderCollapse: "collapse" }}>
            <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase">
              <Box as="tr" borderBottom="1px solid #1A2233">
                <Box as="th" py={2} pr={3}>Session</Box>
                <Box as="th" py={2} px={3}>IP Address</Box>
                <Box as="th" py={2} px={3}>Last Active</Box>
                <Box as="th" py={2} px={3}>Expires</Box>
                <Box as="th" py={2} pl={3} textAlign="right">Action</Box>
              </Box>
            </Box>
            <Box as="tbody">
              {sessions.map((s) => (
                <Box as="tr" key={s.id} borderBottom="1px solid #151C2A">
                  <Box as="td" py={2.5} pr={3} color="#E2E8F0">
                    {s.id.slice(0, 14)}
                    {s.current && (
                      <Box as="span" ml={2} color="#34D399" fontWeight="600">
                        (current)
                      </Box>
                    )}
                  </Box>
                  <Box as="td" py={2.5} px={3} color="#94A3B8">{s.ip_address}</Box>
                  <Box as="td" py={2.5} px={3} color="#94A3B8">{new Date(s.last_activity_at).toLocaleTimeString()}</Box>
                  <Box as="td" py={2.5} px={3} color="#64748B">{new Date(s.expires_at).toLocaleTimeString()}</Box>
                  <Box as="td" py={2.5} pl={3} textAlign="right">
                    <Button
                      size="2xs"
                      variant="ghost"
                      color="#64748B"
                      _hover={{ color: "#FB7185" }}
                      onClick={async () => {
                        await api.revokeSession(s.id);
                        if (s.current) {
                          onLoggedOut();
                        } else {
                          loadSecurityData();
                        }
                      }}
                    >
                      Revoke
                    </Button>
                  </Box>
                </Box>
              ))}
            </Box>
          </Box>
        </Box>
      </Box>

      {/* Admin Users Management */}
      {currentUser?.role === "admin" && (
        <Box py={6} borderBottom="1px solid #1A2233">
          <Text fontSize="sm" fontWeight="600" color="#F8FAFC" mb={1}>
            Users ({users.length})
          </Text>
          <Text fontSize="xs" color="#64748B" mb={4}>
            Stored in bbolt with Argon2id password hashes and per-account brute-force lockout (5 attempts).
          </Text>

          <Flex gap={2} wrap="wrap" mb={4}>
            <Input
              size="xs"
              w="140px"
              bg="#080B10"
              borderColor="#222D42"
              color="#F8FAFC"
              placeholder="username"
              value={newUsername}
              onChange={(e) => setNewUsername(e.target.value)}
            />
            <Input
              size="xs"
              w="170px"
              bg="#080B10"
              borderColor="#222D42"
              color="#F8FAFC"
              placeholder="email (optional)"
              value={newEmail}
              onChange={(e) => setNewEmail(e.target.value)}
            />
            <Input
              size="xs"
              type="password"
              w="210px"
              bg="#080B10"
              borderColor="#222D42"
              color="#F8FAFC"
              placeholder="passphrase (15+ chars)"
              value={newUserPw}
              onChange={(e) => setNewUserPw(e.target.value)}
            />
            <Box w="110px">
              <NativeSelect.Root size="xs">
                <NativeSelect.Field
                  bg="#080B10"
                  color="#F8FAFC"
                  borderColor="#222D42"
                  value={newRole}
                  onChange={(e) => setNewRole(e.target.value)}
                >
                  <option value="member" style={{ background: "#080B10" }}>member</option>
                  <option value="admin" style={{ background: "#080B10" }}>admin</option>
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Box>
            <Button
              size="xs"
              bg="#0284C7"
              color="white"
              _hover={{ bg: "#0369A1" }}
              loading={creatingUser}
              onClick={handleCreateUser}
            >
              <Plus size={13} />
              Add User
            </Button>
          </Flex>
          {userMsg && (
            <Text fontSize="xs" color="#FB7185" mb={3}>
              {userMsg}
            </Text>
          )}

          <Box overflowX="auto" borderTop="1px solid #1A2233">
            <Box as="table" w="full" fontSize="xs" fontFamily="var(--font-mono)" style={{ borderCollapse: "collapse" }}>
              <Box as="thead" color="#64748B" textAlign="left" fontSize="11px" textTransform="uppercase">
                <Box as="tr" borderBottom="1px solid #1A2233">
                  <Box as="th" py={2} pr={3}>Username</Box>
                  <Box as="th" py={2} px={3}>Role</Box>
                  <Box as="th" py={2} px={3}>Email</Box>
                  <Box as="th" py={2} px={3}>Last Login</Box>
                  <Box as="th" py={2} pl={3} textAlign="right">Action</Box>
                </Box>
              </Box>
              <Box as="tbody">
                {users.map((u) => (
                  <Box as="tr" key={u.id} borderBottom="1px solid #151C2A">
                    <Box as="td" py={2.5} pr={3} color="#F8FAFC" fontWeight="600">{u.username}</Box>
                    <Box as="td" py={2.5} px={3} color={u.role === "admin" ? "#38BDF8" : "#94A3B8"}>{u.role}</Box>
                    <Box as="td" py={2.5} px={3} color="#94A3B8">{u.email || "—"}</Box>
                    <Box as="td" py={2.5} px={3} color="#64748B">
                      {u.last_login_at ? new Date(u.last_login_at).toLocaleString() : "never"}
                    </Box>
                    <Box as="td" py={2.5} pl={3} textAlign="right">
                      {u.id !== currentUser.id ? (
                        <Button
                          size="2xs"
                          variant="ghost"
                          color="#64748B"
                          _hover={{ color: "#FB7185" }}
                          onClick={async () => {
                            await api.deleteUser(u.id);
                            loadSecurityData();
                          }}
                        >
                          <Trash2 size={13} />
                        </Button>
                      ) : (
                        <Text color="#475569">you</Text>
                      )}
                    </Box>
                  </Box>
                ))}
              </Box>
            </Box>
          </Box>
        </Box>
      )}

      {/* Worker Join Token */}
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
        <VStack align="stretch" flex="1" maxW="460px" gap={2.5}>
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
