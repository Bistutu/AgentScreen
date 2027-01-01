<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { DisplaySession } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import { paintAspfFrame, parseAspfFrame } from "../lib/aspf.ts";
import { frameBus } from "../lib/frameBus.ts";
import DisplayStageGlyph from "./DisplayStageGlyph.vue";
import StudioIcon from "./StudioIcon.vue";

const COMPACT_MIN_INTERVAL_MS = 280; // ~3.5 FPS cap for sidebar/wall thumbnails

const props = withDefaults(
  defineProps<{
    session: DisplaySession;
    bridge: StudioBridge;
    paused: boolean;
    showsCursor: boolean;
    screenRecordingGranted: boolean;
    shutterTick?: number;
    compact?: boolean;
    mirrorSelected?: boolean;
    streamError?: string | null;
    creating?: boolean;
    t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
  }>(),
  {
    shutterTick: 0,
    compact: false,
    mirrorSelected: false,
    streamError: null,
    creating: false,
  }
);

const emit = defineEmits<{
  (e: "recreate"): void;
  (e: "close"): void;
  (e: "request-permission"): void;
  (e: "open-settings"): void;
  (e: "retry"): void;
  (e: "resume"): void;
}>();

const canvasRef = ref<HTMLCanvasElement | null>(null);
const hasFrame = ref(false);
const shutterActive = ref(false);

let cachedCtx: CanvasRenderingContext2D | null = null;
let cachedCanvas: HTMLCanvasElement | null = null;
let shutterTimer: ReturnType<typeof setTimeout> | null = null;
let shutterRafId: number | null = null;
let compactTimer: ReturnType<typeof setTimeout> | null = null;
let abortController: AbortController | null = null;
let unsubBus: (() => void) | null = null;
let registeredStageSessionId = "";

let inFlight = false;
let pendingSeq: number | null = null;
let lastRenderedSeq = 0;
let lastCompactPaintAt = 0;
let disposed = false;

function getContext(canvas: HTMLCanvasElement): CanvasRenderingContext2D | null {
  if (cachedCanvas === canvas && cachedCtx) return cachedCtx;
  cachedCanvas = canvas;
  try {
    cachedCtx = canvas.getContext("2d", { alpha: false, desynchronized: true });
  } catch {
    cachedCtx = null;
  }
  if (!cachedCtx) {
    cachedCtx = canvas.getContext("2d");
  }
  return cachedCtx;
}

function abortInFlight(): void {
  if (abortController) {
    abortController.abort();
    abortController = null;
  }
  pendingSeq = null;
}

function clearCompactTimer(): void {
  if (compactTimer !== null) {
    clearTimeout(compactTimer);
    compactTimer = null;
  }
}

function unregisterStageCanvas(): void {
  if (registeredStageSessionId) {
    frameBus.registerStageCanvas(registeredStageSessionId, null);
    registeredStageSessionId = "";
  }
}

function syncStageRegistration(): void {
  const canvas = canvasRef.value;
  if (!props.compact && !props.mirrorSelected && canvas && props.session.id) {
    if (registeredStageSessionId && registeredStageSessionId !== props.session.id) {
      frameBus.registerStageCanvas(registeredStageSessionId, null);
    }
    frameBus.registerStageCanvas(props.session.id, canvas);
    registeredStageSessionId = props.session.id;
  } else {
    unregisterStageCanvas();
  }
}

function canRender(): boolean {
  return (
    !disposed &&
    canvasRef.value !== null &&
    props.session.online &&
    props.screenRecordingGranted &&
    !props.paused &&
    !props.streamError
  );
}

function ensureCanvasSize(canvas: HTMLCanvasElement, w: number, h: number): void {
  const maxDim = props.compact ? 640 : 1920;
  const scale = Math.min(1, maxDim / Math.max(w, h, 1));
  const targetW = Math.max(2, Math.round(w * scale));
  const targetH = Math.max(2, Math.round(h * scale));
  if (canvas.width !== targetW || canvas.height !== targetH) {
    canvas.width = targetW;
    canvas.height = targetH;
  }
}

function parseSeqHeader(res: Response, fallbackSeq: number): number {
  const raw = res.headers.get("X-Frame-Seq");
  if (!raw) return fallbackSeq;
  const parsed = Number.parseInt(raw, 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : fallbackSeq;
}

function tryMirrorStageCanvas(canvas: HTMLCanvasElement): boolean {
  if (!props.mirrorSelected) return false;
  const stageCanvas = frameBus.getStageCanvas(props.session.id);
  if (!stageCanvas || stageCanvas === canvas || stageCanvas.width === 0 || stageCanvas.height === 0) {
    return false;
  }
  ensureCanvasSize(canvas, stageCanvas.width, stageCanvas.height);
  const ctx = getContext(canvas);
  if (!ctx) return false;
  ctx.drawImage(stageCanvas, 0, 0, canvas.width, canvas.height);
  hasFrame.value = true;
  return true;
}

async function decodeImageFallback(
  canvas: HTMLCanvasElement,
  blob: Blob,
  sessionId: string
): Promise<boolean> {
  if (typeof createImageBitmap === "function") {
    const bitmap = await createImageBitmap(blob);
    try {
      if (disposed || props.session.id !== sessionId || props.paused || props.streamError) {
        return false;
      }
      if (canvas.width !== bitmap.width || canvas.height !== bitmap.height) {
        canvas.width = bitmap.width;
        canvas.height = bitmap.height;
      }
      const ctx = getContext(canvas);
      if (!ctx) return false;
      ctx.drawImage(bitmap, 0, 0);
      hasFrame.value = true;
      return true;
    } finally {
      bitmap.close();
    }
  }

  return new Promise<boolean>((resolve) => {
    const imgUrl = URL.createObjectURL(blob);
    const img = new Image();
    img.onload = () => {
      try {
        if (!disposed && props.session.id === sessionId && !props.paused && !props.streamError) {
          if (canvas.width !== img.naturalWidth || canvas.height !== img.naturalHeight) {
            canvas.width = img.naturalWidth;
            canvas.height = img.naturalHeight;
          }
          const ctx = getContext(canvas);
          if (ctx) {
            ctx.drawImage(img, 0, 0);
            hasFrame.value = true;
            resolve(true);
            return;
          }
        }
        resolve(false);
      } finally {
        URL.revokeObjectURL(imgUrl);
      }
    };
    img.onerror = () => {
      URL.revokeObjectURL(imgUrl);
      resolve(false);
    };
    img.src = imgUrl;
  });
}

function renderSynthetic(canvas: HTMLCanvasElement, seq: number): void {
  if (!props.bridge.renderSyntheticFrame) return;
  if (tryMirrorStageCanvas(canvas)) return;
  ensureCanvasSize(canvas, props.session.size.width, props.session.size.height);
  props.bridge.renderSyntheticFrame(canvas, props.session, seq, {
    showsCursor: props.showsCursor,
  });
  lastRenderedSeq = seq;
  hasFrame.value = true;
}

async function pumpFrames(): Promise<void> {
  if (inFlight) return;
  inFlight = true;
  try {
    while (pendingSeq !== null && canRender()) {
      const canvas = canvasRef.value;
      if (!canvas) break;
      const seq = pendingSeq;
      pendingSeq = null;
      const sessionId = props.session.id;

      // Mirror the live Stage canvas directly for the selected sidebar thumbnail (0 extra fetch/decode)
      if (tryMirrorStageCanvas(canvas)) {
        lastRenderedSeq = seq;
        lastCompactPaintAt = performance.now();
        continue;
      }

      const remoteUrl = props.bridge.getFrameUrl(sessionId, seq, {
        fmt: "aspf",
        base: lastRenderedSeq,
      });

      if (!remoteUrl) {
        renderSynthetic(canvas, seq);
        if (props.compact) {
          lastCompactPaintAt = performance.now();
        }
        continue;
      }

      const controller = new AbortController();
      abortController = controller;
      try {
        const res = await fetch(remoteUrl, {
          cache: "no-store",
          signal: controller.signal,
        });
        if (disposed || controller.signal.aborted || props.session.id !== sessionId) {
          continue;
        }
        if (res.status === 204) {
          const nextSeq = parseSeqHeader(res, seq);
          if (nextSeq > lastRenderedSeq) lastRenderedSeq = nextSeq;
          continue;
        }
        if (!res.ok) continue;

        const contentType = (res.headers.get("content-type") ?? "").toLowerCase();
        if (contentType.includes("application/octet-stream")) {
          const buf = await res.arrayBuffer();
          if (disposed || controller.signal.aborted || props.session.id !== sessionId) {
            continue;
          }
          const frame = parseAspfFrame(buf);
          if (!frame.isKeyframe && (canvas.width !== frame.width || canvas.height !== frame.height)) {
            // Dimension mismatch on delta: force a fresh keyframe on the next loop pass.
            lastRenderedSeq = 0;
            pendingSeq = seq;
            continue;
          }
          if (canvas.width !== frame.width || canvas.height !== frame.height) {
            canvas.width = frame.width;
            canvas.height = frame.height;
          }
          const ctx = getContext(canvas);
          if (ctx) {
            paintAspfFrame(ctx, frame);
            lastRenderedSeq = parseSeqHeader(res, seq);
            hasFrame.value = true;
            if (props.compact) {
              lastCompactPaintAt = performance.now();
            }
          }
        } else {
          const blob = await res.blob();
          if (disposed || controller.signal.aborted || props.session.id !== sessionId) {
            continue;
          }
          const painted = await decodeImageFallback(canvas, blob, sessionId);
          if (painted) {
            lastRenderedSeq = parseSeqHeader(res, seq);
            if (props.compact) {
              lastCompactPaintAt = performance.now();
            }
          }
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") {
          continue;
        }
        // Transient frame miss or decode error; reset base on parse error so next tick requests a keyframe.
        if (err instanceof RangeError) {
          lastRenderedSeq = 0;
        }
      } finally {
        if (abortController === controller) {
          abortController = null;
        }
      }
    }
  } finally {
    inFlight = false;
  }
}

function scheduleFrame(seq: number): void {
  if (!canRender()) return;
  if (props.compact) {
    const now = performance.now();
    const elapsed = now - lastCompactPaintAt;
    if (elapsed < COMPACT_MIN_INTERVAL_MS && lastCompactPaintAt > 0) {
      pendingSeq = seq;
      if (compactTimer === null) {
        const waitMs = Math.max(16, Math.ceil(COMPACT_MIN_INTERVAL_MS - elapsed));
        compactTimer = setTimeout(() => {
          compactTimer = null;
          if (pendingSeq !== null && canRender()) {
            void pumpFrames();
          }
        }, waitMs);
      }
      return;
    }
  }
  pendingSeq = seq;
  void pumpFrames();
}

function resubscribeBus(): void {
  unsubBus?.();
  unsubBus = null;
  if (disposed || !props.session.id) return;
  unsubBus = frameBus.subscribe(props.session.id, (seq) => {
    scheduleFrame(seq);
  });
}

function kickCurrentFrame(): void {
  if (!canRender()) return;
  const seq = frameBus.latest(props.session.id) || 1;
  scheduleFrame(seq);
}

watch(
  () => props.session.id,
  (nextId, prevId) => {
    if (prevId && nextId !== prevId) {
      abortInFlight();
      clearCompactTimer();
      lastRenderedSeq = 0;
      lastCompactPaintAt = 0;
      hasFrame.value = false;
    }
    syncStageRegistration();
    resubscribeBus();
    kickCurrentFrame();
  }
);

watch(
  () => [
    props.paused,
    props.showsCursor,
    props.session.online,
    props.screenRecordingGranted,
    props.streamError,
    props.mirrorSelected,
  ],
  () => {
    syncStageRegistration();
    if (props.paused || !props.session.online || !props.screenRecordingGranted || props.streamError) {
      abortInFlight();
      clearCompactTimer();
      return;
    }
    kickCurrentFrame();
  }
);

watch(
  () => props.shutterTick,
  (val, prev) => {
    if (!val || val === prev) return;
    shutterActive.value = false;
    if (shutterRafId !== null) {
      cancelAnimationFrame(shutterRafId);
      shutterRafId = null;
    }
    shutterRafId = requestAnimationFrame(() => {
      shutterRafId = null;
      if (disposed) return;
      shutterActive.value = true;
      if (shutterTimer) clearTimeout(shutterTimer);
      shutterTimer = setTimeout(() => {
        shutterActive.value = false;
      }, 240);
    });
  }
);

onMounted(() => {
  syncStageRegistration();
  resubscribeBus();
  kickCurrentFrame();
});

onBeforeUnmount(() => {
  disposed = true;
  unsubBus?.();
  unsubBus = null;
  abortInFlight();
  clearCompactTimer();
  unregisterStageCanvas();
  if (shutterRafId !== null) {
    cancelAnimationFrame(shutterRafId);
    shutterRafId = null;
  }
  if (shutterTimer) {
    clearTimeout(shutterTimer);
    shutterTimer = null;
  }
  cachedCtx = null;
  cachedCanvas = null;
});
</script>

<template>
  <div
    class="relative h-full w-full overflow-hidden flex items-center justify-center"
    :style="{ background: 'var(--preview-backdrop)' }"
    data-testid="display-canvas-wrapper"
  >
    <canvas
      v-show="session.online && screenRecordingGranted && !streamError"
      ref="canvasRef"
      class="absolute inset-0 block h-full w-full object-contain transition-opacity duration-150"
      :class="hasFrame ? 'opacity-100' : 'opacity-0'"
      :aria-label="t('Live virtual display')"
      data-testid="display-canvas"
    />

    <!-- Fallback glyph while connecting or offline -->
    <div
      v-if="!hasFrame && session.online && screenRecordingGranted && !streamError && !paused"
      class="pointer-events-none absolute inset-0 flex items-center justify-center"
    >
      <DisplayStageGlyph
        :size="session.size"
        :max-width="compact ? 96 : 160"
        :max-height="compact ? 56 : 96"
        class="opacity-55"
      />
    </div>

    <div
      v-if="!session.online"
      class="pointer-events-none absolute inset-0 flex items-center justify-center opacity-40"
    >
      <DisplayStageGlyph
        :size="session.size"
        :max-width="compact ? 96 : 160"
        :max-height="compact ? 56 : 96"
        :is-offline="true"
      />
    </div>

    <!-- Camera Shutter Flash -->
    <div
      v-if="shutterActive"
      class="shutter-flash-active pointer-events-none absolute inset-0 bg-white"
    />

    <!-- Offline Overlay -->
    <div
      v-if="!session.online"
      class="hud-pill absolute z-10 flex flex-col items-center text-center shadow-2xl"
      :class="compact ? 'rounded-[10px] px-3.5 py-2.5 gap-2' : 'rounded-[16px] p-[22px] gap-3 max-w-[340px] mx-5'"
      data-testid="overlay-offline"
    >
      <StudioIcon
        name="warning"
        :size="compact ? 14 : 24"
        :style="{ color: 'var(--hud-status-warning)' }"
      />
      <template v-if="compact">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--hud-ink-primary)' }">
          {{ t("Offline") }}
        </span>
        <button class="btn-hud" type="button" @click.stop="emit('recreate')">
          {{ t("Recreate") }}
        </button>
      </template>
      <template v-else>
        <div class="text-[15px] font-semibold" :style="{ color: 'var(--hud-ink-primary)' }">
          {{ t("This display is offline") }}
        </div>
        <p class="text-[11.5px] m-0" :style="{ color: 'var(--hud-ink-secondary)' }">
          {{ t("Recreate it with the same name and resolution, or close it.") }}
        </p>
        <div class="flex items-center gap-2">
          <button
            class="btn-primary btn-compact"
            type="button"
            :disabled="creating"
            @click.stop="emit('recreate')"
          >
            {{ t("Recreate") }}
          </button>
          <button class="btn-hud" type="button" @click.stop="emit('close')">
            {{ t("Close display") }}
          </button>
        </div>
      </template>
    </div>

    <!-- Screen Recording Permission Required Overlay -->
    <div
      v-else-if="!screenRecordingGranted"
      class="hud-pill absolute z-10 flex flex-col items-center text-center shadow-2xl"
      :class="compact ? 'rounded-[10px] px-3.5 py-2.5 gap-2' : 'rounded-[16px] p-[22px] gap-3 max-w-[380px] mx-5'"
      data-testid="overlay-permission"
    >
      <div
        v-if="!compact"
        class="flex h-11 w-11 items-center justify-center rounded-full"
        :style="{ background: 'var(--hud-status-warning-soft)', color: 'var(--hud-status-warning)' }"
      >
        <StudioIcon name="record" :size="18" />
      </div>
      <div
        :class="compact ? 'text-[11.5px] font-medium' : 'text-[15px] font-semibold'"
        :style="{ color: 'var(--hud-ink-primary)' }"
      >
        {{ t(compact ? "Screen Recording required" : "Screen Recording permission required") }}
      </div>
      <p v-if="!compact" class="text-[11.5px] m-0" :style="{ color: 'var(--hud-ink-secondary)' }">
        {{ t("Allow AgentScreen to display live virtual screens right here.") }}
      </p>
      <div class="flex flex-wrap items-center justify-center gap-2">
        <button
          :class="compact ? 'btn-hud' : 'btn-primary btn-compact'"
          type="button"
          @click.stop="emit('request-permission')"
        >
          {{ t("Allow screen recording") }}
        </button>
        <button class="btn-hud" type="button" @click.stop="emit('open-settings')">
          {{ t("Open System Settings") }}
        </button>
      </div>
      <template v-if="!compact">
        <button class="btn-hud" type="button" @click.stop="emit('retry')">
          {{ t("Check again") }}
        </button>
        <p class="text-[11px] m-0 opacity-80" :style="{ color: 'var(--hud-ink-secondary)' }">
          {{ t("You may need to quit and reopen AgentScreen after enabling access.") }}
        </p>
      </template>
    </div>

    <!-- Stream Error Overlay -->
    <div
      v-else-if="streamError"
      class="hud-pill absolute z-10 flex flex-col items-center text-center shadow-2xl"
      :class="compact ? 'rounded-[10px] px-3.5 py-2.5 gap-2' : 'rounded-[16px] p-5 gap-3 max-w-[340px] mx-5'"
      data-testid="overlay-error"
    >
      <StudioIcon
        name="warning"
        :size="compact ? 14 : 22"
        :style="{ color: 'var(--hud-status-warning)' }"
      />
      <div class="text-[12px]" :style="{ color: 'var(--hud-ink-secondary)' }">
        {{ streamError }}
      </div>
      <button class="btn-hud" type="button" @click.stop="emit('retry')">
        {{ t("Try again") }}
      </button>
    </div>

    <!-- Paused Overlay -->
    <div
      v-else-if="paused"
      class="hud-pill absolute z-10 flex flex-col items-center text-center shadow-2xl"
      :class="compact ? 'rounded-[10px] px-3.5 py-2.5 gap-2' : 'rounded-[16px] p-5 gap-3'"
      data-testid="overlay-paused"
    >
      <StudioIcon
        name="pause"
        :size="compact ? 14 : 20"
        :style="{ color: 'var(--hud-ink-secondary)' }"
      />
      <div
        :class="compact ? 'text-[11.5px] font-medium' : 'text-[14px] font-semibold'"
        :style="{ color: 'var(--hud-ink-primary)' }"
      >
        {{ t("Paused") }}
      </div>
      <button
        :class="compact ? 'btn-hud' : 'btn-primary btn-compact'"
        type="button"
        @click.stop="emit('resume')"
      >
        {{ t("Resume") }}
      </button>
    </div>

    <!-- Connecting Pill -->
    <div
      v-else-if="!hasFrame && !compact"
      class="hud-pill absolute z-10 flex items-center gap-2 rounded-full px-3.5 py-2"
      data-testid="overlay-connecting"
    >
      <span
        class="studio-spinner inline-block h-3.5 w-3.5 rounded-full border-2 border-white/25 border-t-white"
      />
      <span class="text-[11.5px] font-medium" :style="{ color: 'var(--hud-ink-primary)' }">
        {{ t("Connecting to display…") }}
      </span>
    </div>
  </div>
</template>
