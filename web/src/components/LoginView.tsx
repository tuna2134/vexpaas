"use client";

import { useState, type FormEvent } from "react";
import { Box, Button, Code, Flex, Heading, HStack, Input, Text, VStack } from "@chakra-ui/react";
import { Lock, Network } from "lucide-react";
import { api } from "@/lib/api";
import type { AuthState } from "@/lib/types";

interface LoginViewProps {
  onSuccess: (auth: AuthState) => void;
}

export function LoginView({ onSuccess }: LoginViewProps) {
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const res = await api.login(username, password);
      setPassword("");
      onSuccess(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Invalid username or password.");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Flex minH="100vh" bg="#0B0E14" align="center" justify="center" px={4}>
      <Box w="full" maxW="380px">
        <HStack gap={2.5} mb={8}>
          <Flex w={8} h={8} borderRadius="md" bg="#0284C7" align="center" justify="center">
            <Network size={16} color="#FFFFFF" strokeWidth={2.2} />
          </Flex>
          <Box>
            <Text fontWeight="700" fontSize="md" color="#F8FAFC" lineHeight="1.1">
              VexPaaS
            </Text>
            <Text fontSize="11px" fontFamily="var(--font-mono)" color="#64748B">
              VXLAN · containerd · CoreDNS · Caddy
            </Text>
          </Box>
        </HStack>

        <Heading as="h1" size="lg" fontWeight="700" color="#F8FAFC" letterSpacing="-0.02em">
          Sign in to Control Plane
        </Heading>
        <Text fontSize="xs" color="#7E8FA8" mt={1.5} mb={6}>
          Protected by Argon2id, HttpOnly sessions, and CSRF verification.
        </Text>

        {/* Standard HTML form for password managers (OWASP Authentication Cheat Sheet) */}
        <Box as="form" onSubmit={handleSubmit}>
          <VStack align="stretch" gap={4}>
            <Box>
              <label
                htmlFor="login-username"
                style={{ fontSize: "12px", fontWeight: 600, color: "#CBD5E1", display: "block", marginBottom: "6px" }}
              >
                Username
              </label>
              <Input
                id="login-username"
                name="username"
                type="text"
                autoComplete="username"
                autoFocus
                required
                size="sm"
                h="38px"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
              />
            </Box>

            <Box>
              <label
                htmlFor="login-password"
                style={{ fontSize: "12px", fontWeight: 600, color: "#CBD5E1", display: "block", marginBottom: "6px" }}
              >
                Password
              </label>
              <Input
                id="login-password"
                name="password"
                type="password"
                autoComplete="current-password"
                required
                maxLength={128}
                size="sm"
                h="38px"
                bg="#080B10"
                borderColor="#222D42"
                color="#F8FAFC"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </Box>

            {error && (
              <Box
                role="alert"
                py={2.5}
                px={3}
                borderLeft="2px solid #F43F5E"
                bg="rgba(244,63,94,0.08)"
                color="#FB7185"
                fontSize="xs"
              >
                {error}
              </Box>
            )}

            <Button
              id="login-submit-btn"
              type="submit"
              size="sm"
              h="38px"
              bg="#0284C7"
              color="white"
              _hover={{ bg: "#0369A1" }}
              fontWeight="600"
              loading={submitting}
            >
              <Lock size={14} />
              Sign In
            </Button>
          </VStack>
        </Box>

        <Box mt={8} pt={4} borderTop="1px solid #1A2233" fontSize="11px" color="#64748B">
          <Text>
            Initial <Code fontSize="11px" bg="transparent" color="#94A3B8">admin</Code> credentials are configured via{" "}
            <Code fontSize="11px" bg="transparent" color="#38BDF8">ADMIN_BOOTSTRAP_PASSWORD</Code> (or printed once on first boot).
          </Text>
        </Box>
      </Box>
    </Flex>
  );
}
