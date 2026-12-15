"use client";

import { Box, HStack, Text } from "@chakra-ui/react";

const STATUS_STYLES: Record<string, { bg: string; border: string; dot: string; color: string; label: string; pulse?: boolean }> = {
  running: { bg: "rgba(16, 185, 129, 0.12)", border: "rgba(16, 185, 129, 0.35)", dot: "#10B981", color: "#34D399", label: "Running" },
  online: { bg: "rgba(16, 185, 129, 0.12)", border: "rgba(16, 185, 129, 0.35)", dot: "#10B981", color: "#34D399", label: "Online" },
  succeeded: { bg: "rgba(16, 185, 129, 0.12)", border: "rgba(16, 185, 129, 0.35)", dot: "#10B981", color: "#34D399", label: "Succeeded" },
  building: { bg: "rgba(245, 158, 11, 0.12)", border: "rgba(245, 158, 11, 0.35)", dot: "#F59E0B", color: "#FBBF24", label: "Building", pulse: true },
  deploying: { bg: "rgba(14, 165, 233, 0.12)", border: "rgba(14, 165, 233, 0.35)", dot: "#0EA5E9", color: "#38BDF8", label: "Deploying", pulse: true },
  pulling: { bg: "rgba(14, 165, 233, 0.12)", border: "rgba(14, 165, 233, 0.35)", dot: "#0EA5E9", color: "#38BDF8", label: "Pulling", pulse: true },
  starting: { bg: "rgba(14, 165, 233, 0.12)", border: "rgba(14, 165, 233, 0.35)", dot: "#0EA5E9", color: "#38BDF8", label: "Starting", pulse: true },
  degraded: { bg: "rgba(245, 158, 11, 0.12)", border: "rgba(245, 158, 11, 0.35)", dot: "#F59E0B", color: "#FBBF24", label: "Degraded" },
  pending: { bg: "rgba(148, 163, 184, 0.12)", border: "rgba(148, 163, 184, 0.25)", dot: "#94A3B8", color: "#CBD5E1", label: "Pending" },
  stopped: { bg: "rgba(148, 163, 184, 0.1)", border: "rgba(148, 163, 184, 0.22)", dot: "#64748B", color: "#94A3B8", label: "Stopped" },
  offline: { bg: "rgba(244, 63, 94, 0.12)", border: "rgba(244, 63, 94, 0.35)", dot: "#F43F5E", color: "#FB7185", label: "Offline" },
  failed: { bg: "rgba(244, 63, 94, 0.12)", border: "rgba(244, 63, 94, 0.35)", dot: "#F43F5E", color: "#FB7185", label: "Failed" },
};

export function StatusBadge({ status }: { status: string }) {
  const s = STATUS_STYLES[status?.toLowerCase()] || STATUS_STYLES.pending;
  return (
    <HStack
      gap={1.5}
      px={2.5}
      py={0.5}
      borderRadius="full"
      bg={s.bg}
      border="1px solid"
      borderColor={s.border}
      display="inline-flex"
      alignItems="center"
    >
      <Box
        w="6px"
        h="6px"
        borderRadius="full"
        bg={s.dot}
        className={s.pulse ? "status-pulse" : undefined}
      />
      <Text fontSize="xs" fontWeight="600" color={s.color} letterSpacing="0.01em">
        {s.label}
      </Text>
    </HStack>
  );
}
