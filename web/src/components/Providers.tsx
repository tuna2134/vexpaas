"use client";

import { ChakraProvider, createSystem, defaultConfig, defineConfig } from "@chakra-ui/react";
import type { ReactNode } from "react";

const config = defineConfig({
  globalCss: {
    "html, body": {
      bg: "#0B0E14",
      color: "#E6ECF5",
      fontFamily: "var(--font-sans), 'Inter', -apple-system, BlinkMacSystemFont, sans-serif",
      minHeight: "100vh",
    },
    "code, pre, .mono": {
      fontFamily: "var(--font-mono), 'JetBrains Mono', ui-monospace, SFMono-Regular, monospace",
    },
    "::-webkit-scrollbar": {
      width: "6px",
      height: "6px",
    },
    "::-webkit-scrollbar-track": {
      background: "#0B0E14",
    },
    "::-webkit-scrollbar-thumb": {
      background: "#263147",
      borderRadius: "3px",
    },
  },
  theme: {
    tokens: {
      colors: {
        canvas: { value: "#0B0E14" },
        surface: { value: "#111622" },
        surfaceHover: { value: "#171E2E" },
        borderSubtle: { value: "#1F293D" },
        borderStrong: { value: "#2E3C56" },
      },
    },
  },
});

const system = createSystem(defaultConfig, config);

export function Providers({ children }: { children: ReactNode }) {
  return <ChakraProvider value={system}>{children}</ChakraProvider>;
}
