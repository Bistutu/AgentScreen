<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import type { DisplaySession, StreamSettings, ToastNotice } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import {
  relativePlacement,
  relativePlacementKey,
  remainingLeaseLabel,
} from "../lib/format.ts";
import DisplayCanvas from "./DisplayCanvas.vue";
import StudioIcon from "./StudioIcon.vue";
import StreamSettingsPopover from "./StreamSettingsPopover.vue";

const props = defineProps<{
  session: DisplaySession;
  bridge: StudioBridge;
  settings: StreamSettings;
  paused: boolean;
  screenRecordingGranted: boolean;
  hasDaemonRecordingMismatch: boolean;
  shutterTick: number;
  creating: boolean;
  toast: ToastNotice | null;
  nowMs: number;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "update-settings", next: StreamSettings): void;
  (e: "toggle-pause"): void;
  (e: "renew", seconds: number): void;
  (e: "copy-id"): void;
  (e: "copy-screenshot-cmd"): void;
  (e: "copy-move-cmd"): void;
  (e: "close-display"): void;
  (e: "recreate"): void;
  (e: "request-permission"): void;
  (e: "open-settings"): void;
  (e: "retry"): void;
}>();

const dismissedMismatch = ref(false);
const showLocalPopover = ref(false);
const copiedId = ref(false);
let copyTimer: ReturnType<typeof setTimeout> | null = null;

const aspectRatioStyle = computed(() => {
  const w = Math.max(1, props.session.size.width);
  const h = Math.max(1, props.session.size.height);
  return `${w} / ${h}`;
});

const statusColor = computed(() => {
  if (!props.session.online || !props.screenRecordingGranted) return "var(--status-warning)";
  if (props.paused) return "var(--ink-secondary)";
  return "var(--status-live)";
});

const streamSummary = computed(() => {
  if (!props.session.online) return props.t("Offline");
  if (props.paused) return props.t("Paused");
  if (!props.screenRecordingGranted) return props.t("Stream unavailable");
  const mode = props.t(props.settings.nativeSize ? "Native" : "Auto");
  return `${props.t("Live")} · ${props.settings.fps} FPS · ${mode}`;
});

const placementLabel = computed(() => {
  if (!props.session.bounds) return null;
  const p = relativePlacement(props.session.bounds);
  return props.t(relativePlacementKey(p));
});

const leaseCountdown = computed(() => {
  if (!props.session.expiresAt) return null;
  return remainingLeaseLabel(props.session.expiresAt, props.nowMs);
});

function onCopyId(): void {
  emit("copy-id");
  copiedId.value = true;
  if (copyTimer) clearTimeout(copyTimer);
  copyTimer = setTimeout(() => {
    copiedId.value = false;
  }, 1400);
}

function handleWindowClick(): void {
  showLocalPopover.value = false;
}

function handleWindowKeyDown(evt: KeyboardEvent): void {
  if (evt.key === "Escape") {
    showLocalPopover.value = false;
  }
}

onMounted(() => {
  if (typeof window !== "undefined") {
    window.addEventListener("click", handleWindowClick);
    window.addEventListener("keydown", handleWindowKeyDown);
  }
});

onBeforeUnmount(() => {
  if (copyTimer) clearTimeout(copyTimer);
  if (typeof window !== "undefined") {
    window.removeEventListener("click", handleWindowClick);
    window.removeEventListener("keydown", handleWindowKeyDown);
  }
});
</script>

<template>
  <section
    class="flex h-full min-w-0 flex-1 flex-col"
    data-testid="live-stage-view"
    @click="showLocalPopover = false"
  >
    <!-- Stage Canvas Well -->
    <div
      class="relative flex min-h-0 flex-1 items-center justify-center p-4"
      :style="{ background: 'var(--surface-canvas)' }"
    >
      <div
        class="relative max-h-full max-w-full overflow-hidden rounded-[10px]"
        :style="{
          aspectRatio: aspectRatioStyle,
          width: session.size.width >= session.size.height ? '100%' : 'auto',
          height: session.size.height > session.size.width ? '100%' : 'auto',
          background: 'var(--preview-backdrop)',
          border: '1px solid var(--border-strong)',
          boxShadow: 'var(--shadow-stage)',
        }"
      >
        <DisplayCanvas
          :session="session"
          :bridge="bridge"
          :paused="paused"
          :shows-cursor="settings.showsCursor"
          :screen-recording-granted="screenRecordingGranted"
          :shutter-tick="shutterTick"
          :creating="creating"
          :t="t"
          @recreate="emit('recreate')"
          @close="emit('close-display')"
          @request-permission="emit('request-permission')"
          @open-settings="emit('open-settings')"
          @retry="emit('retry')"
          @resume="emit('toggle-pause')"
        />
      </div>

      <!-- Daemon recording mismatch capsule -->
      <div
        v-if="hasDaemonRecordingMismatch && !dismissedMismatch && session.online && screenRecordingGranted"
        class="hud-pill absolute right-3.5 top-3.5 z-20 flex items-center gap-1.5 rounded-full px-2.5 py-1.5 text-[11.5px] font-medium"
        :style="{ borderColor: 'color-mix(in srgb, var(--hud-status-warning) 45%, transparent)' }"
        :title="t('The background service started before Screen Recording was granted. Close displays and restart the service if screenshots fail.')"
      >
        <StudioIcon name="warning" :size="11" :style="{ color: 'var(--hud-status-warning)' }" />
        <span>{{ t("Screenshots need service restart") }}</span>
        <button
          type="button"
          class="ml-0.5 opacity-75 hover:opacity-100"
          :aria-label="t('Dismiss')"
          @click="dismissedMismatch = true"
        >
          <StudioIcon name="xmark" :size="10" />
        </button>
      </div>

      <!-- Floating Toast Banner -->
      <Transition name="toast">
        <div
          v-if="toast"
          class="hud-pill pointer-events-none absolute bottom-3.5 left-1/2 z-30 -translate-x-1/2 flex items-center gap-2 rounded-full px-3 py-[7px] shadow-xl"
          data-testid="studio-toast"
        >
          <StudioIcon
            :name="toast.isWarning ? 'warning' : toast.icon === 'camera' ? 'camera' : toast.icon === 'copy' ? 'copy' : 'checkCircle'"
            :size="12"
            :style="{ color: toast.isWarning ? 'var(--hud-status-warning)' : 'var(--hud-status-live)' }"
          />
          <span class="whitespace-nowrap text-[11.5px] font-medium" :style="{ color: 'var(--hud-ink-primary)' }">
            {{ toast.text }}
          </span>
        </div>
      </Transition>
    </div>

    <!-- Bottom 34px Stage Status Strip -->
    <footer
      class="relative z-20 flex h-[34px] shrink-0 items-center justify-between gap-2 px-3 select-none"
      :style="{
        background: 'var(--surface-elevated)',
        borderTop: '1px solid var(--border-hairline)',
      }"
      data-testid="stage-status-strip"
    >
      <!-- Left Status Pill + Relative Placement -->
      <div class="flex min-w-0 items-center gap-2">
        <div class="relative">
          <button
            type="button"
            class="flex items-center gap-1.5 rounded-full px-2 py-[3px] text-[11.5px] font-medium transition-colors hover:bg-[var(--surface-subtle)]"
            :style="{
              background: showLocalPopover ? 'var(--surface-subtle)' : 'var(--surface-stage)',
              border: `1px solid ${showLocalPopover ? 'var(--border-strong)' : 'var(--border-hairline)'}`,
              color: 'var(--ink-primary)',
            }"
            data-testid="stage-stream-pill"
            @click.stop="showLocalPopover = !showLocalPopover"
          >
            <span
              class="h-[5.5px] w-[5.5px] rounded-full"
              :class="session.online && !paused && screenRecordingGranted ? 'live-dot-pulse' : ''"
              :style="{ background: statusColor }"
            />
            <span class="font-mono-metric">{{ streamSummary }}</span>
          </button>

          <Transition name="popover">
            <div v-if="showLocalPopover" class="absolute bottom-[32px] left-0 z-40">
              <StreamSettingsPopover
                :session="session"
                :settings="settings"
                :paused="paused"
                :t="t"
                @update-settings="emit('update-settings', $event)"
                @toggle-pause="emit('toggle-pause')"
                @renew="emit('renew', $event)"
                @copy-id="onCopyId"
                @copy-screenshot-cmd="emit('copy-screenshot-cmd')"
                @copy-move-cmd="emit('copy-move-cmd')"
                @close-display="emit('close-display')"
                @dismiss="showLocalPopover = false"
              />
            </div>
          </Transition>
        </div>

        <template v-if="placementLabel">
          <span class="text-[11.5px] hidden sm:inline" :style="{ color: 'var(--ink-tertiary)' }">·</span>
          <span class="truncate text-[11.5px] hidden sm:inline" :style="{ color: 'var(--ink-secondary)' }">
            {{ placementLabel }}
          </span>
        </template>
      </div>

      <!-- Right Actions: Lease +30m, Copy ID, Close -->
      <div class="flex shrink-0 items-center gap-2">
        <template v-if="leaseCountdown">
          <div
            class="flex items-center gap-1 font-mono-metric text-[12px] font-medium"
            :style="{ color: leaseCountdown.isWarning ? 'var(--status-warning)' : 'var(--ink-secondary)' }"
            :aria-label="t('Time remaining')"
            data-testid="stage-lease-countdown"
          >
            <StudioIcon name="clock" :size="11" />
            <span>{{ leaseCountdown.isExpiring ? t("Expiring…") : leaseCountdown.text }}</span>
          </div>
          <button
            type="button"
            class="font-mono-metric rounded-full px-[7px] py-[2px] text-[10.5px] font-semibold transition-opacity hover:opacity-80"
            :style="{
              background: 'var(--accent-soft)',
              color: 'var(--accent-ink)',
              border: '1px solid var(--accent-border)',
            }"
            :title="t('Extend 30 min')"
            data-testid="stage-extend-30m"
            @click="emit('renew', 1800)"
          >
            {{ t("+30m") }}
          </button>
        </template>
        <span v-else class="text-[11.5px]" :style="{ color: 'var(--ink-tertiary)' }">
          {{ t("No limit") }}
        </span>

        <button
          type="button"
          class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] transition-all hover:bg-[var(--surface-subtle)]"
          :style="{
            color: copiedId ? 'var(--accent-ink)' : 'var(--ink-secondary)',
            transform: copiedId ? 'scale(1.06)' : 'scale(1)',
          }"
          :title="t('Copy session ID')"
          :aria-label="t('Copy session ID')"
          data-testid="stage-copy-id-btn"
          @click="onCopyId"
        >
          <StudioIcon :name="copiedId ? 'check' : 'copy'" :size="12" />
        </button>

        <button
          type="button"
          class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] transition-colors hover:bg-[var(--surface-subtle)] hover:text-[var(--status-danger)]"
          :style="{ color: 'var(--ink-secondary)' }"
          :title="t('Close display')"
          :aria-label="t('Close display')"
          data-testid="stage-close-btn"
          @click="emit('close-display')"
        >
          <StudioIcon name="trash" :size="12" />
        </button>
      </div>
    </footer>
  </section>
</template>
