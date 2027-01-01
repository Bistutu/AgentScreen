export type BackendKind = "macos" | "mock";

export type DisplayState = "creating" | "online" | "offline" | "expiring" | "closing";

export type PermissionStatus = "granted" | "denied" | "needs_restart" | "simulated";

export type LayoutMode = "stage" | "wall";

export type Appearance = "system" | "light" | "dark";

export type Language = "system" | "en" | "zh-Hans";

export type ResolvedLanguage = "en" | "zh-Hans";

export type StatusTone = "live" | "accent" | "warning" | "danger" | "neutral";

export interface PixelSize {
  width: number;
  height: number;
}

export interface DisplayRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface DisplaySession {
  id: string;
  name: string;
  displayID: number;
  size: PixelSize;
  bounds?: DisplayRect | null;
  visibleBounds?: DisplayRect | null;
  expiresAt?: string | null;
  state?: DisplayState;
  scaleFactor?: number;
  createdAt?: string | null;
  backend?: BackendKind;
  online: boolean;
  hiDPI: boolean;
}

export interface DisplayDoctor {
  pid: number;
  backend: BackendKind;
  virtualDisplayAvailable: boolean;
  screenRecording: PermissionStatus;
  accessibility: PermissionStatus;
  screenRecordingGranted: boolean;
  accessibilityGranted: boolean;
  daemonVersion?: string;
  runtimeDir?: string;
  activeCount: number;
}

export interface MovableWindow {
  id: number;
  pid: number;
  appName: string;
  title?: string | null;
  bounds: DisplayRect;
  onDisplay?: boolean;
}

export interface StreamSettings {
  fps: 15 | 30 | 60;
  nativeSize: boolean;
  showsCursor: boolean;
  paused: boolean;
}

export interface PreviewFrameTick {
  sessionId: string;
  seq: number;
  width: number;
  height: number;
  timestampMs: number;
  contentType?: string;
}

export interface ToastNotice {
  id: number;
  text: string;
  icon: "check" | "warning" | "copy" | "camera" | "info";
  isWarning: boolean;
}

export interface ConnectionError {
  code?: string;
  message: string;
  retryable?: boolean;
}

export interface CreateDisplayRequest {
  name: string;
  width: number;
  height: number;
  ttlSeconds?: number | null;
  persist?: boolean;
  hiDPI: boolean;
}

export interface ScreenshotResult {
  savedPath?: string;
  filename?: string;
  width: number;
  height: number;
  bytes: number;
  sha256?: string;
  copied?: boolean;
  cancelled?: boolean;
}

export interface StudioState {
  connected: boolean;
  sessions: DisplaySession[];
  doctor: DisplayDoctor | null;
  localScreenRecordingGranted: boolean;
  localAccessibilityGranted: boolean;
  hasDaemonRecordingMismatch: boolean;
  hasDaemonAccessibilityMismatch: boolean;
  streamSettings: StreamSettings;
  pausedSessionIds: string[];
  popoutSessionIds: string[];
  frameSeqs: Record<string, number>;
  selectedSessionId?: string;
  layoutMode?: LayoutMode;
  sidebarOpen?: boolean;
  appearance: Appearance;
  language: Language;
  connectionError: ConnectionError | null;
  version?: string;
  revision?: number;
}
