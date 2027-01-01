<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import type { DisplaySession, ToastNotice } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import {
  formatResolution,
  gridColumnCount,
  remainingLeaseLabel,
  type LeaseCountdown,
} from "../lib/format.ts";
import DisplayCanvas from "./DisplayCanvas.vue";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  sessions: DisplaySession[];
  selectedId: string | null;
  bridge: StudioBridge;
  pausedIds: Set<string>;
  popoutIds: Set<string>;
  savingIds: Set<string>;
  showsCursor: boolean;
  screenRecordingGranted: boolean;
  toast: ToastNotice | null;
  nowMs: number;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "select", id: string): void;
  (e: "focus-stage", id: string): void;
  (e: "popout", session: DisplaySession): void;
  (e: "save-screenshot", session: DisplaySession): void;
  (e: "close", session: DisplaySession): void;
  (e: "recreate", session: DisplaySession): void;
  (e: "request-permission"): void;
  (e: "open-settings"): void;
  (e: "resume", session: DisplaySession): void;
}>();

const containerRef = ref<HTMLElement | null>(null);
const containerWidth = ref(1000);
let ro: ResizeObserver | null = null;

const columns = computed(() => gridColumnCount(props.sessions.length, containerWidth.value));
const rows = computed(() => Math.max(1, Math.ceil(props.sessions.length / Math.max(1, columns.value))));

function statusColor(session: DisplaySession): string {
  if (!session.online || session.state === "expiring") return "var(--status-warning)";
  if (props.pausedIds.has(session.id)) return "var(--ink-secondary)";
  return session.id === props.selectedId ? "var(--accent-ink)" : "var(--status-live)";
}

const leaseInfoMap = computed<Record<string, LeaseCountdown | null>>(() => {
  const out: Record<string, LeaseCountdown | null> = {};
  for (const session of props.sessions) {
    out[session.id] = session.expiresAt
      ? remainingLeaseLabel(session.expiresAt, props.nowMs)
      : null;
  }
  return out;
});

onMounted(() => {
  if (containerRef.value && typeof ResizeObserver !== "undefined") {
    containerWidth.value = containerRef.value.clientWidth || 1000;
    ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        containerWidth.value = entry.contentRect.width;
      }
    });
    ro.observe(containerRef.value);
  }
});

onBeforeUnmount(() => {
  ro?.disconnect();
});
</script>

<template>
  <section
    ref="containerRef"
    class="relative flex h-full min-h-0 w-full flex-1 flex-col overflow-y-auto p-4"
    :style="{ background: 'var(--surface-canvas)' }"
    data-testid="display-wall-view"
  >
    <div
      class="grid h-full min-h-0 w-full flex-1 gap-3"
      :style="{
        gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))`,
        gridTemplateRows: `repeat(${rows}, minmax(210px, 1fr))`,
      }"
    >
      <article
        v-for="session in sessions"
        :key="session.id"
        class="studio-card flex h-full min-h-0 flex-col overflow-hidden rounded-[12px]"
        :data-active="session.id === selectedId"
        :data-testid="`wall-tile-${session.id}`"
        @click="emit('select', session.id)"
        @dblclick="emit('focus-stage', session.id)"
      >
        <div class="relative min-h-0 flex-1 overflow-hidden">
          <DisplayCanvas
            :session="session"
            :bridge="bridge"
            :paused="pausedIds.has(session.id)"
            :shows-cursor="showsCursor"
            :screen-recording-granted="screenRecordingGranted"
            :compact="true"
            :t="t"
            @recreate="emit('recreate', session)"
            @request-permission="emit('request-permission')"
            @open-settings="emit('open-settings')"
            @resume="emit('resume', session)"
          />
        </div>

        <footer
          class="flex h-[36px] shrink-0 items-center justify-between gap-2 px-2.5"
          :style="{
            background: 'var(--surface-elevated)',
            borderTop: '1px solid var(--border-hairline)',
          }"
        >
          <div class="flex min-w-0 items-center gap-2">
            <span
              class="h-[5.5px] w-[5.5px] shrink-0 rounded-full"
              :style="{ background: statusColor(session) }"
            />
            <span class="truncate text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
              {{ session.name }}
            </span>
            <span class="font-mono-metric shrink-0 text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
              {{ formatResolution(session.size) }}
            </span>
            <span
              v-if="leaseInfoMap[session.id]"
              class="font-mono-metric shrink-0 text-[10.5px]"
              :style="{ color: leaseInfoMap[session.id]!.isWarning ? 'var(--status-warning)' : 'var(--ink-secondary)' }"
            >
              {{ leaseInfoMap[session.id]!.isExpiring ? t("Expiring…") : leaseInfoMap[session.id]!.text }}
            </span>
          </div>

          <div class="flex shrink-0 items-center gap-1">
            <button
              type="button"
              class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] hover:bg-[var(--surface-subtle)]"
              :style="{ color: 'var(--ink-secondary)' }"
              :title="t('Focus in Stage')"
              :aria-label="t('Focus in Stage')"
              @click.stop="emit('focus-stage', session.id)"
            >
              <StudioIcon name="stage" :size="11" />
            </button>
            <button
              type="button"
              class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] hover:bg-[var(--surface-subtle)] disabled:opacity-40"
              :style="{ color: popoutIds.has(session.id) ? 'var(--accent-ink)' : 'var(--ink-secondary)' }"
              :disabled="!session.online"
              :title="t('Pop out window')"
              :aria-label="t('Pop out window')"
              @click.stop="emit('popout', session)"
            >
              <StudioIcon name="popout" :size="11" />
            </button>
            <button
              type="button"
              class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] hover:bg-[var(--surface-subtle)] disabled:opacity-40"
              :style="{ color: 'var(--ink-secondary)' }"
              :disabled="!session.online || savingIds.has(session.id)"
              :title="t('Save screenshot…')"
              :aria-label="t('Save screenshot…')"
              @click.stop="emit('save-screenshot', session)"
            >
              <StudioIcon name="camera" :size="11" />
            </button>
            <button
              type="button"
              class="flex h-[22px] w-[24px] items-center justify-center rounded-[5px] hover:bg-[var(--surface-subtle)] hover:text-[var(--status-danger)]"
              :style="{ color: 'var(--ink-secondary)' }"
              :title="t('Close display')"
              :aria-label="t('Close display')"
              @click.stop="emit('close', session)"
            >
              <StudioIcon name="trash" :size="11" />
            </button>
          </div>
        </footer>
      </article>
    </div>

    <Transition name="toast">
      <div
        v-if="toast"
        class="hud-pill pointer-events-none fixed bottom-[68px] left-1/2 z-30 -translate-x-1/2 flex items-center gap-2 rounded-full px-3 py-[7px] shadow-xl"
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
  </section>
</template>
