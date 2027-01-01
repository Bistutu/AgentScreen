/// <reference types="vite/client" />

declare global {
  interface Window {
    __AGENTSCREEN_BRIDGE_URL__?: string;
    __AGENTSCREEN_BRIDGE_TOKEN__?: string;
  }
}

export {};
