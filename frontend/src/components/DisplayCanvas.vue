<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { DisplaySession } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import DisplayStageGlyph from "./DisplayStageGlyph.vue";
import StudioIcon from "./StudioIcon.vue";

const props = withDefaults(
  defineProps<{
    session: DisplaySession;
    bridge: StudioBridge;
    frameSeq: number;
    paused: boolean;
    showsCursor: boolean;
    screenRecordingGranted: boolean;
    shutterTick?: number;
    compact?: boolean;
    streamError?: string | null;
    creating?: boolean;
    t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
  }>(),
  {
    shutterTick: 0,
    compact: false,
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
let shutterTimer: ReturnType<typeof setTimeout> | null = null;
let loadingSeq = 0;
let disposed = false;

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

async function renderFrame(): Promise<void> {
  const canvas = canvasRef.value;
  if (!canvas || disposed) return;
  if (!props.session.online || !props.screenRecordingGranted || props.paused || props.streamError) {
    return;
  }

  const remoteUrl = props.bridge.getFrameUrl(props.session.id, props.frameSeq);
  if (remoteUrl) {
    const reqId = ++loadingSeq;
    try {
      const res = await fetch(remoteUrl, { cache: "no-store" });
      if (!res.ok || disposed || reqId !== loadingSeq) return;
      const blob = await res.blob();
      if (disposed || reqId !== loadingSeq) return;
      if (typeof createImageBitmap === "function") {
        const bitmap = await createImageBitmap(blob);
        if (disposed || reqId !== loadingSeq) {
          bitmap.close();
          return;
        }
        if (canvas.width !== bitmap.width || canvas.height !== bitmap.height) {
          canvas.width = bitmap.width;
          canvas.height = bitmap.height;
        }
        const ctx = canvas.getContext("2d");
        ctx?.drawImage(bitmap, 0, 0);
        bitmap.close();
        hasFrame.value = true;
      } else {
        const imgUrl = URL.createObjectURL(blob);
        const img = new Image();
        img.onload = () => {
          if (!disposed && reqId === loadingSeq) {
            canvas.width = img.naturalWidth;
            canvas.height = img.naturalHeight;
            canvas.getContext("2d")?.drawImage(img, 0, 0);
            hasFrame.value = true;
          }
          URL.revokeObjectURL(imgUrl);
        };
        img.onerror = () => URL.revokeObjectURL(imgUrl);
        img.src = imgUrl;
      }
    } catch {
      // Transient frame miss; keep previous frame painted.
    }
    return;
  }

  if (props.bridge.renderSyntheticFrame) {
    ensureCanvasSize(canvas, props.session.size.width, props.session.size.height);
    props.bridge.renderSyntheticFrame(canvas, props.session, props.frameSeq, {
      showsCursor: props.showsCursor,
    });
    hasFrame.value = true;
  }
}

watch(
  () => [props.session.id, props.frameSeq, props.paused, props.showsCursor, props.session.online, props.screenRecordingGranted],
  () => {
    void renderFrame();
  }
);

watch(
  () => props.session.id,
  () => {
    hasFrame.value = false;
    void renderFrame();
  }
);

watch(
  () => props.shutterTick,
  (val, prev) => {
    if (!val || val === prev) return;
    shutterActive.value = false;
    requestAnimationFrame(() => {
      shutterActive.value = true;
      if (shutterTimer) clearTimeout(shutterTimer);
      shutterTimer = setTimeout(() => {
        shutterActive.value = false;
      }, 240);
    });
  }
);

onMounted(() => {
  void renderFrame();
});

onBeforeUnmount(() => {
  disposed = true;
  if (shutterTimer) clearTimeout(shutterTimer);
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
