import type { DisplayRect, DisplaySession, PixelSize } from "../types/studio.ts";

export const MAXIMUM_DISPLAYS = 6;
export const MIN_DIMENSION = 640;
export const MAX_DIMENSION = 3840;
export const MAX_PIXELS = 8_294_400; // 3840 * 2160
export const MAX_TTL_SECONDS = 86_400; // 24h

export interface DisplayPresetSpec {
  id: "fhd1080" | "qhd1440" | "uhd4k" | "hd720" | "portrait";
  shortTitle: string;
  labelKey: string;
  subtitleKey: string;
  size: PixelSize;
}

export const DISPLAY_PRESETS: readonly DisplayPresetSpec[] = [
  {
    id: "fhd1080",
    shortTitle: "1080p",
    labelKey: "1080p",
    subtitleKey: "Full HD · 16:9",
    size: { width: 1920, height: 1080 },
  },
  {
    id: "qhd1440",
    shortTitle: "1440p",
    labelKey: "1440p",
    subtitleKey: "QHD · 16:9",
    size: { width: 2560, height: 1440 },
  },
  {
    id: "uhd4k",
    shortTitle: "4K",
    labelKey: "4K",
    subtitleKey: "4K · 16:9",
    size: { width: 3840, height: 2160 },
  },
  {
    id: "hd720",
    shortTitle: "720p",
    labelKey: "720p",
    subtitleKey: "HD · 16:9",
    size: { width: 1280, height: 720 },
  },
  {
    id: "portrait",
    shortTitle: "Portrait",
    labelKey: "Portrait",
    subtitleKey: "Portrait · 9:16",
    size: { width: 1080, height: 1920 },
  },
] as const;

export const QUICK_CREATE_PRESETS: readonly DisplayPresetSpec[] = [
  DISPLAY_PRESETS[0], // 1080p
  DISPLAY_PRESETS[1], // 1440p
  DISPLAY_PRESETS[3], // 720p
  DISPLAY_PRESETS[4], // Portrait
] as const;

export type LeaseOptionId = "none" | "minutes30" | "hour1" | "hours4";

export interface LeaseOptionSpec {
  id: LeaseOptionId;
  seconds: number | null;
  labelKey: string;
}

export const LEASE_OPTIONS: readonly LeaseOptionSpec[] = [
  { id: "none", seconds: null, labelKey: "No limit" },
  { id: "minutes30", seconds: 1800, labelKey: "30m" },
  { id: "hour1", seconds: 3600, labelKey: "1h" },
  { id: "hours4", seconds: 14400, labelKey: "4h" },
] as const;

export function formatResolution(size: PixelSize): string {
  return `${size.width} × ${size.height}`;
}

export function findPresetBySize(size: PixelSize): DisplayPresetSpec | null {
  return (
    DISPLAY_PRESETS.find((p) => p.size.width === size.width && p.size.height === size.height) ??
    null
  );
}

export function validatePixelSize(widthRaw: string | number, heightRaw: string | number): {
  valid: boolean;
  size: PixelSize | null;
  errorKey: string | null;
} {
  const wStr = String(widthRaw).trim();
  const hStr = String(heightRaw).trim();
  if (!/^\d+$/.test(wStr) || !/^\d+$/.test(hStr)) {
    return {
      valid: false,
      size: null,
      errorKey: "Enter numeric width and height values.",
    };
  }
  const width = Number.parseInt(wStr, 10);
  const height = Number.parseInt(hStr, 10);
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) {
    return {
      valid: false,
      size: null,
      errorKey: "Enter numeric width and height values.",
    };
  }
  if (
    width < MIN_DIMENSION ||
    width > MAX_DIMENSION ||
    height < MIN_DIMENSION ||
    height > MAX_DIMENSION
  ) {
    return {
      valid: false,
      size: { width, height },
      errorKey: "Each side must be between 640 and 3840 pixels.",
    };
  }
  if (width * height > MAX_PIXELS) {
    return {
      valid: false,
      size: { width, height },
      errorKey: "Total area cannot exceed 8.3 million pixels (3840 × 2160).",
    };
  }
  return { valid: true, size: { width, height }, errorKey: null };
}

export function computeMegapixels(size: PixelSize): number {
  return (size.width * size.height) / 1_000_000;
}

export function formatMegapixels(size: PixelSize): string {
  return computeMegapixels(size).toFixed(1);
}

function gcd(a: number, b: number): number {
  let x = Math.abs(Math.trunc(a));
  let y = Math.abs(Math.trunc(b));
  while (y !== 0) {
    const r = x % y;
    x = y;
    y = r;
  }
  return Math.max(1, x);
}

export function aspectRatioLabel(size: PixelSize): string {
  if (size.width <= 0 || size.height <= 0) return "—";
  const ratio = size.width / size.height;
  const known: readonly [number, string, number][] = [
    [16 / 9, "16:9", 0.025],
    [9 / 16, "9:16", 0.025],
    [16 / 10, "16:10", 0.025],
    [10 / 16, "10:16", 0.025],
    [21 / 9, "21:9", 0.06],
    [32 / 9, "32:9", 0.03],
    [4 / 3, "4:3", 0.025],
    [3 / 4, "3:4", 0.025],
    [3 / 2, "3:2", 0.025],
    [2 / 3, "2:3", 0.025],
    [1, "1:1", 0.025],
  ];
  for (const [target, label, tolerance] of known) {
    if (Math.abs(ratio - target) < tolerance) {
      return label;
    }
  }
  const d = gcd(size.width, size.height);
  const w = size.width / d;
  const h = size.height / d;
  if (w <= 32 && h <= 32) {
    return `${w}:${h}`;
  }
  return `${ratio.toFixed(2)}:1`;
}

export function fitGlyphFrame(
  size: PixelSize,
  maxWidth: number,
  maxHeight: number,
  showCenterTelemetry = false
): { width: number; height: number } {
  const w = Math.max(size.width, 1);
  const h = Math.max(size.height, 1);
  const ratio = w / h;
  const minW = showCenterTelemetry ? 64 : 18;
  const minH = showCenterTelemetry ? 40 : 20;
  const widthByHeight = maxHeight * ratio;
  if (widthByHeight <= maxWidth) {
    return {
      width: Math.max(minW, Math.round(widthByHeight)),
      height: Math.max(minH, Math.round(maxHeight)),
    };
  }
  return {
    width: Math.max(minW, Math.round(maxWidth)),
    height: Math.max(minH, Math.round(maxWidth / ratio)),
  };
}

export interface LeaseCountdown {
  text: string;
  isExpiring: boolean;
  isWarning: boolean;
}

export function remainingLeaseLabel(
  expiresAt: string | number | Date,
  nowMs: number = Date.now()
): LeaseCountdown {
  const targetMs =
    expiresAt instanceof Date
      ? expiresAt.getTime()
      : typeof expiresAt === "number"
        ? expiresAt
        : Date.parse(expiresAt);
  if (!Number.isFinite(targetMs)) {
    return { text: "", isExpiring: false, isWarning: false };
  }
  const diffSec = Math.ceil((targetMs - nowMs) / 1000);
  if (diffSec <= 0) {
    return { text: "", isExpiring: true, isWarning: true };
  }
  const isWarning = diffSec < 300;
  const hours = Math.floor(diffSec / 3600);
  const minutes = Math.floor((diffSec % 3600) / 60);
  const seconds = diffSec % 60;
  const two = (n: number) => (n < 10 ? `0${n}` : String(n));
  if (diffSec >= 3600) {
    return { text: `${hours}:${two(minutes)}:${two(seconds)}`, isExpiring: false, isWarning };
  }
  return { text: `${minutes}:${two(seconds)}`, isExpiring: false, isWarning };
}

export type RelativePlacement = "right" | "left" | "above" | "below" | "secondary";

export function relativePlacement(
  display: DisplayRect,
  reference: DisplayRect = { x: 0, y: 0, width: 1440, height: 900 }
): RelativePlacement {
  if (display.x >= reference.x + reference.width - 2) return "right";
  if (display.x + display.width <= reference.x + 2) return "left";
  if (display.y + display.height <= reference.y + 2) return "above";
  if (display.y >= reference.y + reference.height - 2) return "below";
  const dx = display.x + display.width / 2 - (reference.x + reference.width / 2);
  const dy = display.y + display.height / 2 - (reference.y + reference.height / 2);
  if (dx === 0 && dy === 0) return "secondary";
  if (Math.abs(dx) >= Math.abs(dy)) return dx >= 0 ? "right" : "left";
  return dy >= 0 ? "below" : "above";
}

export function relativePlacementKey(placement: RelativePlacement): string {
  switch (placement) {
    case "right":
      return "Right of main screen";
    case "left":
      return "Left of main screen";
    case "above":
      return "Above main screen";
    case "below":
      return "Below main screen";
    default:
      return "Secondary display";
  }
}

export function gridColumnCount(displayCount: number, containerWidth: number): number {
  if (displayCount <= 1) return 1;
  if (displayCount <= 4) return containerWidth >= 600 ? 2 : 1;
  if (containerWidth >= 900) return 3;
  return containerWidth >= 600 ? 2 : 1;
}

export function suggestedDisplayName(sessions: readonly DisplaySession[]): string | null {
  const taken = new Set(sessions.map((s) => s.name.toLowerCase()));
  for (let i = 1; i <= MAXIMUM_DISPLAYS; i += 1) {
    const candidate = `AgentScreen ${i}`;
    if (!taken.has(candidate.toLowerCase())) {
      return candidate;
    }
  }
  return null;
}

export function sanitizedFilename(name: string, fallback = "AgentScreen"): string {
  const cleaned = name
    // eslint-disable-next-line no-control-regex
    .replace(/[/:\\\u0000-\u001f\u007f\r\n]+/g, "-")
    .replace(/\s+/g, " ")
    .replace(/^[.\s]+|[.\s]+$/g, "");
  return cleaned || fallback;
}

export function windowKey(win: { pid: number; id: number }): string {
  return `${win.pid}-${win.id}`;
}

export function windowFitsInRect(winBounds: DisplayRect, target: DisplayRect): boolean {
  return winBounds.width <= target.width && winBounds.height <= target.height;
}

export function windowIsOnDisplay(winBounds: DisplayRect, displayBounds: DisplayRect): boolean {
  const cx = winBounds.x + winBounds.width / 2;
  const cy = winBounds.y + winBounds.height / 2;
  return (
    cx >= displayBounds.x &&
    cx < displayBounds.x + displayBounds.width &&
    cy >= displayBounds.y &&
    cy < displayBounds.y + displayBounds.height
  );
}

export function shortSessionId(id: string): string {
  return id.length > 8 ? `${id.slice(0, 8)}…` : id;
}

export function nextSelectedSessionId(
  current: string | null,
  sessions: readonly DisplaySession[],
  preferred?: string | null
): string | null {
  if (preferred && sessions.some((s) => s.id === preferred)) return preferred;
  if (current && sessions.some((s) => s.id === current)) return current;
  return sessions.find((s) => s.online)?.id ?? sessions[0]?.id ?? null;
}
