<script setup lang="ts">
import type { DisplaySession, StreamSettings } from "../types/studio.ts";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  session: DisplaySession;
  settings: StreamSettings;
  paused: boolean;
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
  (e: "dismiss"): void;
}>();

const rates: readonly (15 | 30 | 60)[] = [15, 30, 60];

function setFps(fps: 15 | 30 | 60): void {
  emit("update-settings", { ...props.settings, fps });
}

function toggleNative(): void {
  emit("update-settings", { ...props.settings, nativeSize: !props.settings.nativeSize });
}

function toggleCursor(): void {
  emit("update-settings", { ...props.settings, showsCursor: !props.settings.showsCursor });
}
</script>

<template>
  <div
    class="studio-popover w-[252px] p-3.5 flex flex-col gap-3 text-left select-none"
    role="dialog"
    :aria-label="t('Stream settings')"
    data-testid="stream-settings-popover"
    @click.stop
  >
    <!-- Frame rate -->
    <div class="flex flex-col gap-1.5">
      <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
        {{ t("Frame rate") }}
      </span>
      <div
        class="grid grid-cols-3 gap-0.5 rounded-[8px] p-[2.5px]"
        :style="{ background: 'var(--surface-subtle)' }"
        :aria-label="t('Preview frame rate')"
      >
        <button
          v-for="rate in rates"
          :key="rate"
          type="button"
          class="font-mono-metric rounded-[6px] py-[5px] text-[10.5px] font-medium transition-all duration-150"
          :style="
            settings.fps === rate
              ? {
                  background: 'var(--surface-elevated)',
                  color: 'var(--ink-primary)',
                  boxShadow: '0 1px 2px var(--shadow-color)',
                }
              : { color: 'var(--ink-secondary)' }
          "
          :data-testid="`stream-fps-${rate}`"
          @click="setFps(rate)"
        >
          {{ rate }}
        </button>
      </div>
    </div>

    <!-- Toggles -->
    <div class="flex flex-col gap-2">
      <div class="flex items-center justify-between gap-2">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
          {{ t("Native resolution") }}
        </span>
        <button
          type="button"
          role="switch"
          class="studio-switch"
          :aria-checked="settings.nativeSize"
          :aria-label="t('Native resolution')"
          data-testid="stream-native-toggle"
          @click="toggleNative"
        >
          <span class="studio-switch-thumb" />
        </button>
      </div>
      <div class="flex items-center justify-between gap-2">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
          {{ t("Show cursor") }}
        </span>
        <button
          type="button"
          role="switch"
          class="studio-switch"
          :aria-checked="settings.showsCursor"
          :aria-label="t('Show cursor')"
          data-testid="stream-cursor-toggle"
          @click="toggleCursor"
        >
          <span class="studio-switch-thumb" />
        </button>
      </div>
    </div>

    <!-- Pause / Resume -->
    <button
      type="button"
      class="btn-secondary btn-compact w-full"
      :disabled="!session.online"
      data-testid="stream-pause-toggle"
      @click="emit('toggle-pause')"
    >
      <StudioIcon :name="paused ? 'play' : 'pause'" :size="11" />
      <span>{{ t(paused ? "Resume" : "Pause") }}</span>
    </button>

    <div class="h-px w-full" :style="{ background: 'var(--border-hairline)' }" />

    <!-- Lease -->
    <div class="flex flex-col gap-1.5">
      <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
        {{ t("Lease") }}
      </span>
      <div v-if="session.expiresAt" class="grid grid-cols-2 gap-2">
        <button
          type="button"
          class="btn-secondary btn-compact w-full"
          data-testid="stream-renew-30m"
          @click="emit('renew', 1800); emit('dismiss')"
        >
          {{ t("+30m") }}
        </button>
        <button
          type="button"
          class="btn-secondary btn-compact w-full"
          data-testid="stream-renew-1h"
          @click="emit('renew', 3600); emit('dismiss')"
        >
          {{ t("+1h") }}
        </button>
      </div>
      <span v-else class="text-[11.5px]" :style="{ color: 'var(--ink-tertiary)' }">
        {{ t("No limit") }}
      </span>
    </div>

    <div class="h-px w-full" :style="{ background: 'var(--border-hairline)' }" />

    <!-- CLI copy actions -->
    <div class="flex flex-col gap-0.5">
      <button
        type="button"
        class="flex items-center gap-2 rounded-[6px] px-1.5 py-[5px] text-[11.5px] font-medium transition-colors hover:bg-[var(--surface-subtle)]"
        :style="{ color: 'var(--ink-primary)' }"
        data-testid="stream-copy-id"
        @click="emit('copy-id'); emit('dismiss')"
      >
        <StudioIcon name="copy" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
        <span>{{ t("Copy session ID") }}</span>
      </button>
      <button
        type="button"
        class="flex items-center gap-2 rounded-[6px] px-1.5 py-[5px] text-[11.5px] font-medium transition-colors hover:bg-[var(--surface-subtle)]"
        :style="{ color: 'var(--ink-primary)' }"
        @click="emit('copy-screenshot-cmd'); emit('dismiss')"
      >
        <StudioIcon name="terminal" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
        <span>{{ t("Copy screenshot command") }}</span>
      </button>
      <button
        type="button"
        class="flex items-center gap-2 rounded-[6px] px-1.5 py-[5px] text-[11.5px] font-medium transition-colors hover:bg-[var(--surface-subtle)]"
        :style="{ color: 'var(--ink-primary)' }"
        @click="emit('copy-move-cmd'); emit('dismiss')"
      >
        <StudioIcon name="terminal" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
        <span>{{ t("Copy move command") }}</span>
      </button>
    </div>

    <div class="h-px w-full" :style="{ background: 'var(--border-hairline)' }" />

    <!-- Destructive close -->
    <button
      type="button"
      class="flex items-center gap-2 rounded-[6px] px-1.5 py-[5px] text-[11.5px] font-medium transition-colors hover:bg-[var(--status-danger-soft)]"
      :style="{ color: 'var(--status-danger)' }"
      data-testid="stream-close-display"
      @click="emit('close-display'); emit('dismiss')"
    >
      <StudioIcon name="trash" :size="12" />
      <span>{{ t("Close display") }}</span>
    </button>
  </div>
</template>
