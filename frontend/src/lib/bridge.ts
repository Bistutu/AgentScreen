import { isMyGo } from "mygo-runtime";
import {
  StudioService,
  events,
  type CreateDisplayRequest as GeneratedCreateDisplayRequest,
  type StudioState as GeneratedStudioState,
} from "../mygo.ts";
import type {
  Appearance,
  CreateDisplayRequest,
  DisplaySession,
  Language,
  LayoutMode,
  MovableWindow,
  PreviewFrameTick,
  ScreenshotResult,
  StreamSettings,
  StudioState,
} from "../types/studio.ts";
import type { BridgeMode, StudioBridge } from "./bridgeTypes.ts";
import { MockBridge } from "./mockBridge.ts";

export type { BridgeMode, StudioBridge } from "./bridgeTypes.ts";

function normalizeFps(raw: number): 15 | 30 | 60 {
  if (raw <= 15) return 15;
  if (raw >= 60) return 60;
  return 30;
}

function adaptState(raw: GeneratedStudioState): StudioState {
  return {
    ...raw,
    streamSettings: {
      ...raw.streamSettings,
      fps: normalizeFps(raw.streamSettings.fps),
    },
  };
}

function adaptCreateRequest(req: CreateDisplayRequest): GeneratedCreateDisplayRequest {
  return {
    name: req.name,
    width: req.width,
    height: req.height,
    hiDPI: req.hiDPI,
    ...(req.persist
      ? { persist: true }
      : typeof req.ttlSeconds === "number"
        ? { ttlSeconds: req.ttlSeconds }
        : {}),
  };
}

function buildFrameQuery(
  seq: number,
  options?: { fmt?: "aspf" | "jpeg"; base?: number },
  token?: string
): string {
  const params = new URLSearchParams();
  params.set("seq", String(seq));
  if (options?.fmt) params.set("fmt", options.fmt);
  if (typeof options?.base === "number" && options.base > 0) {
    params.set("base", String(options.base));
  }
  if (token) params.set("token", token);
  return params.toString();
}

function resolveHttpBridgeUrl(): string | null {
  const envUrl = (import.meta.env?.VITE_BRIDGE_HTTP_URL as string | undefined)?.trim();
  if (envUrl) return envUrl.replace(/\/+$/, "");

  if (typeof window !== "undefined") {
    if (typeof window.__AGENTSCREEN_BRIDGE_URL__ === "string" && window.__AGENTSCREEN_BRIDGE_URL__.trim()) {
      return window.__AGENTSCREEN_BRIDGE_URL__.trim().replace(/\/+$/, "");
    }
    try {
      const params = new URLSearchParams(window.location.search);
      const queryUrl = params.get("bridge")?.trim();
      if (queryUrl) return queryUrl.replace(/\/+$/, "");
    } catch {
      // Ignore URL parse error.
    }
  }
  return null;
}

function resolveHttpBridgeToken(): string {
  const envToken = (import.meta.env?.VITE_BRIDGE_HTTP_TOKEN as string | undefined)?.trim();
  if (envToken) return envToken;
  if (typeof window !== "undefined") {
    if (typeof window.__AGENTSCREEN_BRIDGE_TOKEN__ === "string" && window.__AGENTSCREEN_BRIDGE_TOKEN__.trim()) {
      return window.__AGENTSCREEN_BRIDGE_TOKEN__.trim();
    }
    try {
      const params = new URLSearchParams(window.location.search);
      const q = params.get("token")?.trim();
      if (q) return q;
    } catch {
      // Ignore.
    }
  }
  return "";
}

class MyGoBridge implements StudioBridge {
  readonly mode: BridgeMode = "mygo";

  async getState(): Promise<StudioState> {
    return adaptState(await StudioService.getState());
  }

  async refresh(startIfNeeded = true, includeDoctor = true): Promise<StudioState> {
    return adaptState(await StudioService.refresh(startIfNeeded, includeDoctor));
  }

  async reconnect(): Promise<StudioState> {
    return adaptState(await StudioService.reconnect());
  }

  async createDisplay(req: CreateDisplayRequest): Promise<DisplaySession> {
    return StudioService.createDisplay(adaptCreateRequest(req));
  }

  async closeDisplay(sessionId: string): Promise<StudioState> {
    return adaptState(await StudioService.closeDisplay(sessionId));
  }

  async recreateDisplay(sessionId: string): Promise<DisplaySession> {
    return StudioService.recreateDisplay(sessionId);
  }

  async renewDisplay(sessionId: string, addSeconds: number): Promise<DisplaySession> {
    return StudioService.renewDisplay(sessionId, addSeconds);
  }

  async setStreamSettings(settings: StreamSettings): Promise<StudioState> {
    return adaptState(await StudioService.setStreamSettings(settings));
  }

  async setPaused(sessionId: string, paused: boolean): Promise<StudioState> {
    return adaptState(await StudioService.setPaused(sessionId, paused));
  }

  async saveScreenshot(sessionId: string): Promise<ScreenshotResult> {
    return StudioService.saveScreenshot(sessionId);
  }

  async copyScreenshot(sessionId: string): Promise<ScreenshotResult> {
    return StudioService.copyScreenshot(sessionId);
  }

  async listMovableWindows(sessionId: string): Promise<MovableWindow[]> {
    return StudioService.listMovableWindows(sessionId);
  }

  async moveWindow(windowId: number, pid: number, sessionId: string): Promise<StudioState> {
    return adaptState(await StudioService.moveWindow(windowId, pid, sessionId));
  }

  async openPopout(sessionId: string): Promise<StudioState> {
    return adaptState(await StudioService.openPopout(sessionId));
  }

  async setPopoutFloating(sessionId: string, floating: boolean): Promise<void> {
    return StudioService.setPopoutFloating(sessionId, floating);
  }

  async focusStudio(sessionId = ""): Promise<void> {
    return StudioService.focusStudio(sessionId);
  }

  async setAppearance(appearance: Appearance): Promise<StudioState> {
    return adaptState(await StudioService.setAppearance(appearance));
  }

  async setLanguage(language: Language): Promise<StudioState> {
    return adaptState(await StudioService.setLanguage(language));
  }

  async requestPermission(kind: "screen_recording" | "accessibility"): Promise<StudioState> {
    return adaptState(await StudioService.requestPermission(kind));
  }

  async openSystemSettings(kind: "screen_recording" | "accessibility"): Promise<void> {
    return StudioService.openSystemSettings(kind);
  }

  async restartService(): Promise<StudioState> {
    return adaptState(await StudioService.restartService());
  }

  async copyText(text: string): Promise<void> {
    return StudioService.copyText(text);
  }

  async setActiveView(mode: LayoutMode, selectedSessionId: string, sidebarOpen: boolean): Promise<void> {
    return StudioService.setActiveView(mode, selectedSessionId, sidebarOpen);
  }

  getFrameUrl(
    sessionId: string,
    seq: number,
    options?: { fmt?: "aspf" | "jpeg"; base?: number }
  ): string {
    return `preview://localhost/frame/${encodeURIComponent(sessionId)}?${buildFrameQuery(seq, options)}`;
  }

  onStateUpdated(handler: (state: StudioState) => void): () => void {
    return events.stateUpdated.on((raw) => handler(adaptState(raw)));
  }

  onPreviewFrame(handler: (tick: PreviewFrameTick) => void): () => void {
    return events.previewFrame.on(handler);
  }
}

class HttpBridge implements StudioBridge {
  readonly mode: BridgeMode = "http";
  private readonly baseUrl: string;
  private readonly token: string;
  private eventSource: EventSource | null = null;
  private stateListeners = new Set<(state: StudioState) => void>();
  private frameListeners = new Set<(tick: PreviewFrameTick) => void>();

  constructor(baseUrl: string, token = "") {
    this.baseUrl = baseUrl.replace(/\/+$/, "");
    this.token = token;
    this.ensureEventStream();
  }

  private headers(hasJsonBody = false): Record<string, string> {
    const out: Record<string, string> = {};
    if (hasJsonBody) out["Content-Type"] = "application/json";
    if (this.token) out["Authorization"] = `Bearer ${this.token}`;
    return out;
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const res = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers: this.headers(body !== undefined),
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    if (!res.ok) {
      let message = `HTTP ${res.status}`;
      try {
        const err = (await res.json()) as { error?: string; message?: string };
        message = err.message ?? err.error ?? message;
      } catch {
        const text = await res.text().catch(() => "");
        if (text) message = text;
      }
      throw new Error(message);
    }
    if (res.status === 204) return undefined as T;
    const text = await res.text();
    if (!text) return undefined as T;
    return JSON.parse(text) as T;
  }

  private ensureEventStream(): void {
    if (typeof EventSource === "undefined" || this.eventSource) return;
    const url = this.token
      ? `${this.baseUrl}/api/events?token=${encodeURIComponent(this.token)}`
      : `${this.baseUrl}/api/events`;
    const es = new EventSource(url);
    es.addEventListener("stateUpdated", (evt) => {
      try {
        const state = adaptState(JSON.parse((evt as MessageEvent).data) as GeneratedStudioState);
        for (const fn of this.stateListeners) fn(state);
      } catch {
        // Ignore malformed SSE payload.
      }
    });
    es.addEventListener("previewFrame", (evt) => {
      try {
        const tick = JSON.parse((evt as MessageEvent).data) as PreviewFrameTick;
        for (const fn of this.frameListeners) fn(tick);
      } catch {
        // Ignore malformed SSE payload.
      }
    });
    es.onmessage = (evt) => {
      try {
        const parsed = JSON.parse(evt.data) as { type?: string; data?: unknown };
        if (parsed.type === "stateUpdated" && parsed.data) {
          const state = adaptState(parsed.data as GeneratedStudioState);
          for (const fn of this.stateListeners) fn(state);
        } else if (parsed.type === "previewFrame" && parsed.data) {
          for (const fn of this.frameListeners) fn(parsed.data as PreviewFrameTick);
        }
      } catch {
        // Ignore.
      }
    };
    this.eventSource = es;
  }

  async getState(): Promise<StudioState> {
    return adaptState(await this.request<GeneratedStudioState>("GET", "/api/state"));
  }

  async refresh(startIfNeeded = true, includeDoctor = true): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>("POST", "/api/refresh", {
        startIfNeeded,
        includeDoctor,
      })
    );
  }

  async reconnect(): Promise<StudioState> {
    return adaptState(await this.request<GeneratedStudioState>("POST", "/api/reconnect"));
  }

  async createDisplay(req: CreateDisplayRequest): Promise<DisplaySession> {
    return this.request<DisplaySession>("POST", "/api/displays", req);
  }

  async closeDisplay(sessionId: string): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>(
        "DELETE",
        `/api/displays/${encodeURIComponent(sessionId)}`
      )
    );
  }

  async recreateDisplay(sessionId: string): Promise<DisplaySession> {
    return this.request<DisplaySession>(
      "POST",
      `/api/displays/${encodeURIComponent(sessionId)}/recreate`
    );
  }

  async renewDisplay(sessionId: string, addSeconds: number): Promise<DisplaySession> {
    return this.request<DisplaySession>(
      "POST",
      `/api/displays/${encodeURIComponent(sessionId)}/renew`,
      { addSeconds }
    );
  }

  async setStreamSettings(settings: StreamSettings): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>("POST", "/api/stream/settings", settings)
    );
  }

  async setPaused(sessionId: string, paused: boolean): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>(
        "POST",
        `/api/displays/${encodeURIComponent(sessionId)}/pause`,
        { paused }
      )
    );
  }

  async saveScreenshot(sessionId: string): Promise<ScreenshotResult> {
    return this.request<ScreenshotResult>(
      "POST",
      `/api/displays/${encodeURIComponent(sessionId)}/screenshot`,
      { copy: false }
    );
  }

  async copyScreenshot(sessionId: string): Promise<ScreenshotResult> {
    return this.request<ScreenshotResult>(
      "POST",
      `/api/displays/${encodeURIComponent(sessionId)}/screenshot`,
      { copy: true }
    );
  }

  async listMovableWindows(sessionId: string): Promise<MovableWindow[]> {
    return this.request<MovableWindow[]>(
      "GET",
      `/api/displays/${encodeURIComponent(sessionId)}/windows`
    );
  }

  async moveWindow(windowId: number, pid: number, sessionId: string): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>(
        "POST",
        `/api/displays/${encodeURIComponent(sessionId)}/move`,
        { windowId, pid }
      )
    );
  }

  async openPopout(sessionId: string): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>(
        "POST",
        `/api/displays/${encodeURIComponent(sessionId)}/popout`
      )
    );
  }

  async setPopoutFloating(sessionId: string, floating: boolean): Promise<void> {
    await this.request<void>(
      "POST",
      `/api/displays/${encodeURIComponent(sessionId)}/popout/floating`,
      { floating }
    );
  }

  async focusStudio(sessionId = ""): Promise<void> {
    await this.request<void>("POST", "/api/focus", { sessionId });
  }

  async setAppearance(appearance: Appearance): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>("POST", "/api/settings/appearance", { appearance })
    );
  }

  async setLanguage(language: Language): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>("POST", "/api/settings/language", { language })
    );
  }

  async requestPermission(kind: "screen_recording" | "accessibility"): Promise<StudioState> {
    return adaptState(
      await this.request<GeneratedStudioState>("POST", "/api/permissions/request", { kind })
    );
  }

  async openSystemSettings(kind: "screen_recording" | "accessibility"): Promise<void> {
    await this.request<void>("POST", "/api/permissions/settings", { kind });
  }

  async restartService(): Promise<StudioState> {
    return adaptState(await this.request<GeneratedStudioState>("POST", "/api/service/restart"));
  }

  async copyText(text: string): Promise<void> {
    try {
      await this.request<void>("POST", "/api/clipboard", { text });
    } catch {
      if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text).catch(() => {});
      }
    }
  }

  async setActiveView(mode: LayoutMode, selectedSessionId: string, sidebarOpen: boolean): Promise<void> {
    await this.request<void>("POST", "/api/view", { mode, selectedSessionId, sidebarOpen });
  }

  getFrameUrl(
    sessionId: string,
    seq: number,
    options?: { fmt?: "aspf" | "jpeg"; base?: number }
  ): string {
    return `${this.baseUrl}/api/preview/frame/${encodeURIComponent(sessionId)}?${buildFrameQuery(seq, options, this.token)}`;
  }

  onStateUpdated(handler: (state: StudioState) => void): () => void {
    this.stateListeners.add(handler);
    return () => {
      this.stateListeners.delete(handler);
    };
  }

  onPreviewFrame(handler: (tick: PreviewFrameTick) => void): () => void {
    this.frameListeners.add(handler);
    return () => {
      this.frameListeners.delete(handler);
    };
  }

  dispose(): void {
    this.eventSource?.close();
    this.eventSource = null;
    this.stateListeners.clear();
    this.frameListeners.clear();
  }
}

export async function createStudioBridge(): Promise<StudioBridge> {
  if (typeof window !== "undefined" && isMyGo()) {
    return new MyGoBridge();
  }

  const explicitUrl = resolveHttpBridgeUrl();
  const token = resolveHttpBridgeToken();
  if (explicitUrl) {
    return new HttpBridge(explicitUrl, token);
  }

  // Probe same-origin `/api/state` when built `frontend/dist` is served directly by headless E2E bridge
  if (typeof window !== "undefined" && window.location.protocol.startsWith("http")) {
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 600);
    try {
      const res = await fetch(`${window.location.origin}/api/state`, {
        method: "GET",
        signal: controller.signal,
        headers: token ? { Authorization: `Bearer ${token}` } : undefined,
      });
      if (res.ok) {
        const contentType = res.headers.get("content-type") ?? "";
        if (contentType.includes("application/json")) {
          return new HttpBridge(window.location.origin, token);
        }
      }
    } catch {
      // Fall through to MockBridge.
    } finally {
      clearTimeout(timeout);
    }
  }

  return new MockBridge({ seedSampleDisplays: false });
}
