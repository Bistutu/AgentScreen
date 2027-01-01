import type {
  Appearance,
  CreateDisplayRequest,
  DisplayRect,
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
import {
  MAXIMUM_DISPLAYS,
  MAX_TTL_SECONDS,
  suggestedDisplayName,
  validatePixelSize,
  windowIsOnDisplay,
} from "./format.ts";

function makeUUID(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID().toUpperCase();
  }
  const hex = () => Math.floor(Math.random() * 0x10000).toString(16).padStart(4, "0");
  return `${hex()}${hex()}-${hex()}-4${hex().slice(1)}-a${hex().slice(1)}-${hex()}${hex()}${hex()}`.toUpperCase();
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function readStoredAppearance(): Appearance {
  try {
    const raw = localStorage.getItem("agentscreen.appearance");
    if (raw === "light" || raw === "dark" || raw === "system") return raw;
  } catch {
    // Ignore storage access failures (e.g., Node unit tests).
  }
  return "system";
}

function readStoredLanguage(): Language {
  try {
    const raw = localStorage.getItem("agentscreen.language");
    if (raw === "en" || raw === "zh-Hans" || raw === "system") return raw;
  } catch {
    // Ignore storage access failures.
  }
  return "system";
}

export function drawSyntheticDisplayFrame(
  canvas: HTMLCanvasElement,
  session: DisplaySession,
  windows: readonly MovableWindow[],
  seq: number,
  options: { showsCursor: boolean }
): void {
  const ctx = canvas.getContext("2d");
  if (!ctx) return;

  const w = canvas.width;
  const h = canvas.height;
  if (w <= 0 || h <= 0) return;

  // Stage background (#0E161C) matching MockEngine SyntheticFrameGenerator
  ctx.fillStyle = "#0E161C";
  ctx.fillRect(0, 0, w, h);

  // Subtle architectural 64px grid (#1A252D)
  const gridStep = Math.max(24, Math.round((Math.min(w, h) / 720) * 64));
  ctx.strokeStyle = "#1A252D";
  ctx.lineWidth = 1;
  ctx.beginPath();
  for (let x = gridStep; x < w; x += gridStep) {
    ctx.moveTo(x + 0.5, 0);
    ctx.lineTo(x + 0.5, h);
  }
  for (let y = gridStep; y < h; y += gridStep) {
    ctx.moveTo(0, y + 0.5);
    ctx.lineTo(w, y + 0.5);
  }
  ctx.stroke();

  // Studio Mint (#94F0C2) 28px corner reticles
  const pad = Math.max(12, Math.round(Math.min(w, h) * 0.032));
  const arm = Math.max(14, Math.round(Math.min(w, h) * 0.048));
  ctx.strokeStyle = "#94F0C2";
  ctx.lineWidth = Math.max(1.5, w / 480);
  ctx.beginPath();
  // TL
  ctx.moveTo(pad, pad + arm);
  ctx.lineTo(pad, pad);
  ctx.lineTo(pad + arm, pad);
  // TR
  ctx.moveTo(w - pad - arm, pad);
  ctx.lineTo(w - pad, pad);
  ctx.lineTo(w - pad, pad + arm);
  // BL
  ctx.moveTo(pad, h - pad - arm);
  ctx.lineTo(pad, h - pad);
  ctx.lineTo(pad + arm, h - pad);
  // BR
  ctx.moveTo(w - pad - arm, h - pad);
  ctx.lineTo(w - pad, h - pad);
  ctx.lineTo(w - pad, h - pad - arm);
  ctx.stroke();

  // Subtle center crosshair
  const cx = Math.round(w / 2);
  const cy = Math.round(h / 2);
  ctx.strokeStyle = "rgba(148, 240, 194, 0.25)";
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(cx - 18, cy + 0.5);
  ctx.lineTo(cx + 18, cy + 0.5);
  ctx.moveTo(cx + 0.5, cy - 18);
  ctx.lineTo(cx + 0.5, cy + 18);
  ctx.stroke();

  // Center watermark telemetry
  const scaleFont = Math.max(11, Math.min(28, Math.round(Math.min(w, h) * 0.046)));
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillStyle = "rgba(242, 244, 247, 0.88)";
  ctx.font = `600 ${scaleFont}px -apple-system, BlinkMacSystemFont, "SF Pro Text", sans-serif`;
  ctx.fillText(session.name, cx, cy - scaleFont * 0.85);

  ctx.fillStyle = "#94F0C2";
  ctx.font = `500 ${Math.max(10, Math.round(scaleFont * 0.62))}px ui-monospace, "SF Mono", Menlo, monospace`;
  ctx.fillText(
    `${session.size.width} × ${session.size.height}${session.hiDPI ? " · HiDPI" : ""}`,
    cx,
    cy + scaleFont * 0.25
  );

  // Render simulated windows located on this display
  const bounds = session.bounds;
  if (bounds) {
    const sx = w / bounds.width;
    const sy = h / bounds.height;
    for (const win of windows) {
      if (!windowIsOnDisplay(win.bounds, bounds)) continue;
      const wx = Math.round((win.bounds.x - bounds.x) * sx);
      const wy = Math.round((win.bounds.y - bounds.y) * sy);
      const ww = Math.max(48, Math.round(win.bounds.width * sx));
      const wh = Math.max(36, Math.round(win.bounds.height * sy));
      const barH = Math.max(14, Math.min(26, Math.round(28 * sy)));
      const rad = Math.max(4, Math.round(8 * sx));

      ctx.save();
      ctx.beginPath();
      ctx.roundRect(wx, wy, ww, wh, rad);
      ctx.fillStyle = "rgba(22, 29, 36, 0.92)";
      ctx.fill();
      ctx.strokeStyle = "rgba(148, 240, 194, 0.45)";
      ctx.lineWidth = 1;
      ctx.stroke();
      ctx.clip();

      // Title bar
      ctx.fillStyle = "rgba(32, 41, 50, 0.96)";
      ctx.fillRect(wx, wy, ww, barH);
      const dotR = Math.max(2, Math.min(4.5, barH * 0.22));
      const dotColors = ["#FF5F57", "#FEBC2E", "#28C840"];
      for (let i = 0; i < 3; i += 1) {
        ctx.fillStyle = dotColors[i];
        ctx.beginPath();
        ctx.arc(wx + barH * 0.55 + i * dotR * 2.8, wy + barH / 2, dotR, 0, Math.PI * 2);
        ctx.fill();
      }

      if (ww > 90) {
        ctx.fillStyle = "#E5E8EE";
        ctx.textAlign = "left";
        ctx.textBaseline = "middle";
        ctx.font = `500 ${Math.max(8, Math.round(barH * 0.44))}px -apple-system, sans-serif`;
        ctx.fillText(
          win.title ? `${win.appName} — ${win.title}` : win.appName,
          wx + barH * 0.55 + dotR * 9.5,
          wy + barH / 2
        );
      }

      // Faux code/content lines
      ctx.fillStyle = "rgba(155, 161, 174, 0.22)";
      const lineH = Math.max(3, Math.round(5 * sy));
      for (let i = 0; i < 5; i += 1) {
        const ly = wy + barH + pad * 0.65 + i * lineH * 2.6;
        if (ly + lineH > wy + wh - 8) break;
        const lw = (ww - pad * 1.4) * (0.35 + ((i * 29 + win.id) % 55) / 100);
        ctx.fillRect(wx + pad * 0.7, ly, Math.max(16, lw), lineH);
      }
      ctx.restore();
    }
  }

  // Bottom progress bar + live pulse indicator
  const barW = Math.max(60, w - pad * 2);
  const barY = h - pad - 5;
  ctx.fillStyle = "rgba(255, 255, 255, 0.08)";
  ctx.fillRect(pad, barY, barW, 3);
  const progress = ((seq * 3) % 100) / 100;
  ctx.fillStyle = "#94F0C2";
  ctx.fillRect(pad, barY, Math.round(barW * progress), 3);

  // Live pulse dot (top-left inside reticle)
  const pulseAlpha = 0.5 + 0.5 * Math.sin(seq * 0.35);
  ctx.fillStyle = `rgba(52, 211, 153, ${pulseAlpha.toFixed(2)})`;
  ctx.beginPath();
  ctx.arc(pad + 10, pad + 10, Math.max(2.5, Math.min(5, w * 0.006)), 0, Math.PI * 2);
  ctx.fill();

  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  ctx.fillStyle = "rgba(244, 246, 250, 0.72)";
  ctx.font = `500 ${Math.max(9, Math.round(Math.min(w, h) * 0.018))}px ui-monospace, Menlo, monospace`;
  ctx.fillText(`SIM · #${seq}`, pad + 20, pad + 10);

  // Optional synthetic cursor
  if (options.showsCursor) {
    const mx = w * (0.5 + 0.24 * Math.cos(seq * 0.08));
    const my = h * (0.5 + 0.2 * Math.sin(seq * 0.11));
    ctx.save();
    ctx.translate(mx, my);
    ctx.fillStyle = "#FFFFFF";
    ctx.strokeStyle = "#0B0C0F";
    ctx.lineWidth = 1.5;
    ctx.beginPath();
    ctx.moveTo(0, 0);
    ctx.lineTo(0, 16);
    ctx.lineTo(4.5, 12.5);
    ctx.lineTo(9, 19);
    ctx.lineTo(11.5, 17.5);
    ctx.lineTo(7, 11);
    ctx.lineTo(12, 10.5);
    ctx.closePath();
    ctx.fill();
    ctx.stroke();
    ctx.restore();
  }
}

export class MockBridge implements StudioBridge {
  readonly mode: BridgeMode = "mock";

  private state: StudioState;
  private windows: MovableWindow[];
  private stateListeners = new Set<(state: StudioState) => void>();
  private frameListeners = new Set<(tick: PreviewFrameTick) => void>();
  private nextDisplayID = 0x5f000001;
  private timer: ReturnType<typeof setInterval> | null = null;
  private seqCounter = 1;
  private revision = 1;
  private channel: BroadcastChannel | null = null;
  private readonly instanceId = makeUUID();

  constructor(
    options: { seedSampleDisplays?: boolean; autoTick?: boolean; channelName?: string } = {}
  ) {
    const appearance = readStoredAppearance();
    const language = readStoredLanguage();

    this.state = {
      connected: true,
      sessions: [],
      doctor: {
        pid: 4242,
        backend: "mock",
        virtualDisplayAvailable: true,
        screenRecording: "simulated",
        accessibility: "simulated",
        screenRecordingGranted: true,
        accessibilityGranted: true,
        daemonVersion: "0.2.0",
        runtimeDir: "/tmp/agentscreen-mock",
        activeCount: 0,
      },
      localScreenRecordingGranted: true,
      localAccessibilityGranted: true,
      hasDaemonRecordingMismatch: false,
      hasDaemonAccessibilityMismatch: false,
      streamSettings: {
        fps: 30,
        nativeSize: false,
        showsCursor: true,
        paused: false,
      },
      pausedSessionIds: [],
      popoutSessionIds: [],
      frameSeqs: {},
      selectedSessionId: "",
      layoutMode: "stage",
      sidebarOpen: true,
      appearance,
      language,
      connectionError: null,
      version: "0.2.0",
      revision: this.revision,
    };

    this.windows = [
      {
        id: 9101,
        pid: 1001,
        appName: "Browser QA",
        title: "DevTools — Localhost",
        bounds: { x: 140, y: 120, width: 1020, height: 680 },
      },
      {
        id: 9102,
        pid: 1002,
        appName: "Studio Editor",
        title: "App.vue",
        bounds: { x: 260, y: 160, width: 960, height: 640 },
      },
      {
        id: 9103,
        pid: 1003,
        appName: "Terminal",
        title: "zsh — agentscreen",
        bounds: { x: 80, y: 80, width: 1980, height: 1120 },
      },
    ];

    if (options.seedSampleDisplays) {
      this.seedDisplays();
    }

    if (options.autoTick !== false && typeof window !== "undefined") {
      this.startTickLoop();
      if (typeof BroadcastChannel !== "undefined") {
        try {
          const ch = new BroadcastChannel(options.channelName ?? "agentscreen-mock-state");
          ch.onmessage = (evt) => {
            const msg = evt.data as { sender?: string; type?: string; state?: StudioState } | null;
            if (!msg || msg.sender === this.instanceId || msg.type !== "state" || !msg.state) {
              return;
            }
            if ((msg.state.revision ?? 0) <= this.revision) return;
            this.state = clone(msg.state);
            this.revision = msg.state.revision ?? this.revision;
            const snap = clone(this.state);
            for (const listener of this.stateListeners) listener(snap);
          };
          this.channel = ch;
        } catch {
          // Ignore BroadcastChannel unavailability.
        }
      }
    }
  }

  private seedDisplays(): void {
    const now = Date.now();
    const s1: DisplaySession = {
      id: makeUUID(),
      name: "AgentScreen 1",
      displayID: this.nextDisplayID++,
      size: { width: 1920, height: 1080 },
      bounds: { x: 1440, y: 0, width: 1920, height: 1080 },
      visibleBounds: { x: 1440, y: 25, width: 1920, height: 1055 },
      expiresAt: new Date(now + 24 * 60 * 1000).toISOString(),
      state: "online",
      scaleFactor: 1,
      createdAt: new Date(now).toISOString(),
      backend: "mock",
      online: true,
      hiDPI: false,
    };
    this.state.sessions.push(s1);
    this.state.frameSeqs[s1.id] = 1;
    this.syncDoctorCount();
  }

  private nextOriginX(): number {
    let maxRight = 1440;
    for (const s of this.state.sessions) {
      if (s.bounds) {
        maxRight = Math.max(maxRight, s.bounds.x + s.bounds.width);
      }
    }
    return maxRight;
  }

  private syncDoctorCount(): void {
    if (this.state.doctor) {
      this.state.doctor.activeCount = this.state.sessions.filter((s) => s.online).length;
    }
  }

  private emitState(): void {
    this.revision += 1;
    this.state.revision = this.revision;
    const snap = clone(this.state);
    try {
      this.channel?.postMessage({ sender: this.instanceId, type: "state", state: snap });
    } catch {
      // Ignore postMessage failures.
    }
    for (const listener of this.stateListeners) {
      listener(snap);
    }
  }

  private startTickLoop(): void {
    if (this.timer) return;
    this.timer = setInterval(() => {
      if (this.state.sessions.length === 0) return;
      for (const s of this.state.sessions) {
        if (!s.online || this.state.pausedSessionIds.includes(s.id)) continue;
        this.seqCounter += 1;
        this.state.frameSeqs[s.id] = this.seqCounter;
        const tick: PreviewFrameTick = {
          sessionId: s.id,
          seq: this.seqCounter,
          width: s.size.width,
          height: s.size.height,
          timestampMs: Date.now(),
          contentType: "synthetic",
        };
        for (const listener of this.frameListeners) {
          listener(tick);
        }
      }
    }, 250);
  }

  async getState(): Promise<StudioState> {
    return clone(this.state);
  }

  async refresh(): Promise<StudioState> {
    this.emitState();
    return clone(this.state);
  }

  async reconnect(): Promise<StudioState> {
    this.state.connected = true;
    this.state.connectionError = null;
    this.emitState();
    return clone(this.state);
  }

  async createDisplay(req: CreateDisplayRequest): Promise<DisplaySession> {
    if (this.state.sessions.length >= MAXIMUM_DISPLAYS) {
      throw new Error(`Maximum ${MAXIMUM_DISPLAYS} virtual displays reached.`);
    }
    const validation = validatePixelSize(req.width, req.height);
    if (!validation.valid || !validation.size) {
      throw new Error(validation.errorKey ?? "Invalid resolution.");
    }
    const trimmed = req.name.trim();
    const resolvedName = trimmed || suggestedDisplayName(this.state.sessions) || `AgentScreen ${this.state.sessions.length + 1}`;
    if (this.state.sessions.some((s) => s.name.toLowerCase() === resolvedName.toLowerCase())) {
      throw new Error(`A display named "${resolvedName}" already exists.`);
    }

    const originX = this.nextOriginX();
    const bounds: DisplayRect = {
      x: originX,
      y: 0,
      width: validation.size.width,
      height: validation.size.height,
    };
    const now = Date.now();
    let ttl: number | null;
    if (req.persist === true) {
      ttl = null;
    } else if (req.ttlSeconds !== undefined && req.ttlSeconds !== null) {
      if (typeof req.ttlSeconds !== "number" || !Number.isFinite(req.ttlSeconds) || req.ttlSeconds <= 0) {
        throw new Error("ttlSeconds must be a positive number.");
      }
      ttl = Math.min(req.ttlSeconds, MAX_TTL_SECONDS);
    } else {
      ttl = 1800;
    }
    const session: DisplaySession = {
      id: makeUUID(),
      name: resolvedName,
      displayID: this.nextDisplayID++,
      size: validation.size,
      bounds,
      visibleBounds: { x: bounds.x, y: 25, width: bounds.width, height: bounds.height - 25 },
      expiresAt: ttl ? new Date(now + ttl * 1000).toISOString() : null,
      state: "online",
      scaleFactor: req.hiDPI ? 2 : 1,
      createdAt: new Date(now).toISOString(),
      backend: "mock",
      online: true,
      hiDPI: Boolean(req.hiDPI),
    };
    this.state.sessions.push(session);
    this.seqCounter += 1;
    this.state.frameSeqs[session.id] = this.seqCounter;
    this.syncDoctorCount();
    this.emitState();
    return clone(session);
  }

  async closeDisplay(sessionId: string): Promise<StudioState> {
    this.state.sessions = this.state.sessions.filter((s) => s.id !== sessionId);
    this.state.pausedSessionIds = this.state.pausedSessionIds.filter((id) => id !== sessionId);
    this.state.popoutSessionIds = this.state.popoutSessionIds.filter((id) => id !== sessionId);
    delete this.state.frameSeqs[sessionId];
    this.syncDoctorCount();
    this.emitState();
    return clone(this.state);
  }

  async recreateDisplay(sessionId: string): Promise<DisplaySession> {
    const existing = this.state.sessions.find((s) => s.id === sessionId);
    if (!existing) {
      throw new Error("Display session not found.");
    }
    await this.closeDisplay(sessionId);
    return this.createDisplay({
      name: existing.name,
      width: existing.size.width,
      height: existing.size.height,
      hiDPI: existing.hiDPI,
      ...(existing.expiresAt ? { ttlSeconds: 1800 } : { persist: true }),
    });
  }

  async renewDisplay(sessionId: string, addSeconds: number): Promise<DisplaySession> {
    const session = this.state.sessions.find((s) => s.id === sessionId);
    if (!session) throw new Error("Display session not found.");
    const now = Date.now();
    const baseMs = session.expiresAt ? Math.max(now, Date.parse(session.expiresAt)) : now;
    const nextMs = Math.min(now + MAX_TTL_SECONDS * 1000, baseMs + Math.max(1, addSeconds) * 1000);
    session.expiresAt = new Date(nextMs).toISOString();
    this.emitState();
    return clone(session);
  }

  async setStreamSettings(settings: StreamSettings): Promise<StudioState> {
    this.state.streamSettings = { ...settings };
    this.emitState();
    return clone(this.state);
  }

  async setPaused(sessionId: string, paused: boolean): Promise<StudioState> {
    const set = new Set(this.state.pausedSessionIds);
    if (paused) set.add(sessionId);
    else set.delete(sessionId);
    this.state.pausedSessionIds = [...set];
    this.emitState();
    return clone(this.state);
  }

  async saveScreenshot(sessionId: string): Promise<ScreenshotResult> {
    const session = this.state.sessions.find((s) => s.id === sessionId);
    if (!session) throw new Error("Display session not found.");
    const filename = `${session.name.replace(/[^\w.-]+/g, "-")}.png`;
    return {
      savedPath: `/tmp/${filename}`,
      filename,
      width: session.size.width,
      height: session.size.height,
      bytes: 184_320,
      copied: false,
    };
  }

  async copyScreenshot(sessionId: string): Promise<ScreenshotResult> {
    const session = this.state.sessions.find((s) => s.id === sessionId);
    if (!session) throw new Error("Display session not found.");
    return {
      width: session.size.width,
      height: session.size.height,
      bytes: 184_320,
      copied: true,
    };
  }

  async listMovableWindows(sessionId: string): Promise<MovableWindow[]> {
    const session = this.state.sessions.find((s) => s.id === sessionId);
    return this.windows.map((w) => ({
      ...clone(w),
      onDisplay: session?.bounds ? windowIsOnDisplay(w.bounds, session.bounds) : false,
    }));
  }

  async moveWindow(windowId: number, pid: number, sessionId: string): Promise<StudioState> {
    const session = this.state.sessions.find((s) => s.id === sessionId);
    const win = this.windows.find((w) => w.id === windowId && w.pid === pid);
    if (!session || !session.bounds) throw new Error("Target display is offline.");
    if (!win) throw new Error("Window not found.");
    const dest = session.visibleBounds ?? session.bounds;
    win.bounds = {
      x: dest.x + Math.max(0, Math.round((dest.width - win.bounds.width) / 2)),
      y: dest.y + Math.max(0, Math.round((dest.height - win.bounds.height) / 2)),
      width: win.bounds.width,
      height: win.bounds.height,
    };
    this.seqCounter += 1;
    this.state.frameSeqs[session.id] = this.seqCounter;
    this.emitState();
    return clone(this.state);
  }

  async openPopout(sessionId: string): Promise<StudioState> {
    const set = new Set(this.state.popoutSessionIds);
    set.add(sessionId);
    this.state.popoutSessionIds = [...set];
    this.emitState();
    if (typeof window !== "undefined") {
      const url = new URL(window.location.href);
      url.searchParams.set("mode", "popout");
      url.searchParams.set("sessionId", sessionId);
      window.open(url.toString(), `agentscreen-popout-${sessionId}`, "width=820,height=520");
    }
    return clone(this.state);
  }

  async setPopoutFloating(): Promise<void> {
    // No-op in standalone mock browser mode.
  }

  async focusStudio(): Promise<void> {
    if (typeof window !== "undefined") {
      window.focus();
    }
  }

  async setAppearance(appearance: Appearance): Promise<StudioState> {
    this.state.appearance = appearance;
    try {
      localStorage.setItem("agentscreen.appearance", appearance);
    } catch {
      // Ignore.
    }
    this.emitState();
    return clone(this.state);
  }

  async setLanguage(language: Language): Promise<StudioState> {
    this.state.language = language;
    try {
      localStorage.setItem("agentscreen.language", language);
    } catch {
      // Ignore.
    }
    this.emitState();
    return clone(this.state);
  }

  async requestPermission(): Promise<StudioState> {
    this.state.localScreenRecordingGranted = true;
    this.state.localAccessibilityGranted = true;
    this.emitState();
    return clone(this.state);
  }

  async openSystemSettings(): Promise<void> {
    // No-op in mock mode.
  }

  async restartService(): Promise<StudioState> {
    this.state.hasDaemonRecordingMismatch = false;
    this.state.hasDaemonAccessibilityMismatch = false;
    if (this.state.doctor) {
      this.state.doctor.pid = 4300 + Math.floor(Math.random() * 500);
    }
    this.emitState();
    return clone(this.state);
  }

  async copyText(text: string): Promise<void> {
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(text);
      } catch {
        // Ignore clipboard denial in headless contexts.
      }
    }
  }

  async setActiveView(mode: LayoutMode, selectedSessionId: string, sidebarOpen: boolean): Promise<void> {
    this.state.layoutMode = mode;
    this.state.selectedSessionId = selectedSessionId;
    this.state.sidebarOpen = sidebarOpen;
  }

  getFrameUrl(): string | null {
    return null;
  }

  renderSyntheticFrame(
    canvas: HTMLCanvasElement,
    session: DisplaySession,
    seq: number,
    options: { showsCursor: boolean }
  ): void {
    drawSyntheticDisplayFrame(canvas, session, this.windows, seq, options);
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
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
    if (this.channel) {
      this.channel.close();
      this.channel = null;
    }
    this.stateListeners.clear();
    this.frameListeners.clear();
  }
}
