<script setup lang="ts">
import { computed } from "vue";
import type { DisplaySession } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import {
  MAXIMUM_DISPLAYS,
  formatResolution,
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
  screenRecordingGranted: boolean;
  canCreate: boolean;
  nowMs: number;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "select", id: string): void;
  (e: "popout", session: DisplaySession): void;
  (e: "new-display"): void;
}>();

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
</script>

<template>
  <aside
    class="flex h-full w-[220px] shrink-0 flex-col select-none"
    :style="{
      background: 'color-mix(in srgb, var(--surface-elevated) 78%, transparent)',
      borderRight: '1px solid var(--border-hairline)',
    }"
    data-testid="display-sidebar"
  >
    <div class="flex flex-1 flex-col gap-2.5 overflow-y-auto p-2.5">
      <button
        v-for="(session, idx) in sessions"
        :key="session.id"
        type="button"
        class="studio-card flex flex-col gap-[7px] rounded-[10px] p-2 text-left"
        :data-active="session.id === selectedId"
        :data-testid="`sidebar-tile-${idx}`"
        @click="emit('select', session.id)"
        @dblclick="session.online && emit('popout', session)"
      >
        <!-- Thumbnail well -->
        <div
          class="relative h-[102px] w-full overflow-hidden rounded-[7px]"
          :style="{
            background: 'var(--surface-stage)',
            border: '1px solid var(--border-hairline)',
          }"
        >
          <DisplayCanvas
            :session="session"
            :bridge="bridge"
            :paused="pausedIds.has(session.id)"
            :shows-cursor="false"
            :screen-recording-granted="screenRecordingGranted"
            :compact="true"
            :mirror-selected="session.id === selectedId"
            :t="t"
          />

          <div class="pointer-events-none absolute inset-x-1.5 top-1.5 flex items-center justify-between">
            <div class="flex items-center gap-1">
              <span
                class="h-[5.5px] w-[5.5px] rounded-full shadow"
                :style="{ background: statusColor(session) }"
              />
              <StudioIcon
                v-if="popoutIds.has(session.id)"
                name="popout"
                :size="9"
                :style="{ color: 'var(--hud-accent-ink)' }"
              />
            </div>
            <span
              v-if="idx < MAXIMUM_DISPLAYS"
              class="hud-pill font-mono-metric rounded-[4px] px-[5px] py-[1px] text-[9px] font-semibold"
              :style="{ color: 'var(--hud-ink-primary)' }"
            >
              ⌘{{ idx + 1 }}
            </span>
          </div>
        </div>

        <!-- Tile footer -->
        <div class="flex flex-col gap-[3px] min-w-0">
          <span
            class="truncate text-[11.5px] font-medium"
            :style="{ color: 'var(--ink-primary)' }"
          >
            {{ session.name }}
          </span>
          <div class="flex items-center justify-between gap-1">
            <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
              {{ formatResolution(session.size) }}
            </span>
            <span
              v-if="leaseInfoMap[session.id]"
              class="font-mono-metric text-[10.5px]"
              :style="{ color: leaseInfoMap[session.id]!.isWarning ? 'var(--status-warning)' : 'var(--ink-secondary)' }"
            >
              {{ leaseInfoMap[session.id]!.isExpiring ? t("Expiring…") : leaseInfoMap[session.id]!.text }}
            </span>
            <span
              v-else-if="!session.online"
              class="text-[10.5px] font-semibold"
              :style="{ color: 'var(--status-warning)' }"
            >
              {{ t("Offline") }}
            </span>
          </div>
        </div>
      </button>
    </div>

    <!-- Sidebar Footer -->
    <div
      class="flex h-[36px] shrink-0 items-center justify-between px-3"
      :style="{
        background: 'var(--surface-elevated)',
        borderTop: '1px solid var(--border-hairline)',
      }"
    >
      <span class="font-mono-metric text-[10.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
        {{ t("%@ / %@ displays", [String(sessions.length), String(MAXIMUM_DISPLAYS)]) }}
      </span>
      <button
        type="button"
        class="flex h-[22px] w-[22px] items-center justify-center rounded-[5px] transition-colors hover:bg-[var(--surface-subtle)] disabled:opacity-45"
        :style="{
          background: 'var(--surface-canvas)',
          border: '1px solid var(--border-hairline)',
          color: 'var(--ink-primary)',
        }"
        :disabled="!canCreate"
        :title="t('New display')"
        :aria-label="t('New display')"
        @click="emit('new-display')"
      >
        <StudioIcon name="plus" :size="11" :stroke-width="2" />
      </button>
    </div>
  </aside>
</template>
