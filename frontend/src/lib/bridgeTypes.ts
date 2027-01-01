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

export type BridgeMode = "mygo" | "http" | "mock";

export interface StudioBridge {
  readonly mode: BridgeMode;

  getState(): Promise<StudioState>;
  refresh(startIfNeeded?: boolean, includeDoctor?: boolean): Promise<StudioState>;
  reconnect(): Promise<StudioState>;

  createDisplay(req: CreateDisplayRequest): Promise<DisplaySession>;
  closeDisplay(sessionId: string): Promise<StudioState>;
  recreateDisplay(sessionId: string): Promise<DisplaySession>;
  renewDisplay(sessionId: string, addSeconds: number): Promise<DisplaySession>;

  setStreamSettings(settings: StreamSettings): Promise<StudioState>;
  setPaused(sessionId: string, paused: boolean): Promise<StudioState>;

  saveScreenshot(sessionId: string): Promise<ScreenshotResult>;
  copyScreenshot(sessionId: string): Promise<ScreenshotResult>;

  listMovableWindows(sessionId: string): Promise<MovableWindow[]>;
  moveWindow(windowId: number, pid: number, sessionId: string): Promise<StudioState>;

  openPopout(sessionId: string): Promise<StudioState>;
  setPopoutFloating(sessionId: string, floating: boolean): Promise<void>;
  focusStudio(sessionId?: string): Promise<void>;

  setAppearance(appearance: Appearance): Promise<StudioState>;
  setLanguage(language: Language): Promise<StudioState>;

  requestPermission(kind: "screen_recording" | "accessibility"): Promise<StudioState>;
  openSystemSettings(kind: "screen_recording" | "accessibility"): Promise<void>;
  restartService(): Promise<StudioState>;
  copyText(text: string): Promise<void>;
  setActiveView(mode: LayoutMode, selectedSessionId: string, sidebarOpen: boolean): Promise<void>;

  getFrameUrl(
    sessionId: string,
    seq: number,
    options?: { fmt?: "aspf" | "jpeg"; base?: number }
  ): string | null;
  renderSyntheticFrame?(
    canvas: HTMLCanvasElement,
    session: DisplaySession,
    seq: number,
    options: { showsCursor: boolean }
  ): void;

  onStateUpdated(handler: (state: StudioState) => void): () => void;
  onPreviewFrame(handler: (tick: PreviewFrameTick) => void): () => void;
  dispose?(): void;
}
