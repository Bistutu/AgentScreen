<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import type { DisplaySession, MovableWindow } from "../types/studio.ts";
import { shortSessionId, windowFitsInRect, windowIsOnDisplay, windowKey } from "../lib/format.ts";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  session: DisplaySession;
  windows: MovableWindow[];
  loading: boolean;
  moving: boolean;
  accessibilityGranted: boolean;
  daemonAccessibilityMismatch: boolean;
  sessionsCount: number;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "refresh"): void;
  (e: "move", win: MovableWindow): void;
  (e: "request-accessibility"): void;
  (e: "open-accessibility-settings"): void;
  (e: "restart-service"): void;
  (e: "copy-move-cmd"): void;
}>();

const destination = computed(() => props.session.visibleBounds ?? props.session.bounds ?? null);

const onThisDisplay = computed(() =>
  props.windows.filter((w) => {
    if (typeof w.onDisplay === "boolean") return w.onDisplay;
    if (!props.session.bounds) return false;
    return windowIsOnDisplay(w.bounds, props.session.bounds);
  })
);

const otherWindows = computed(() => {
  const onKeys = new Set(onThisDisplay.value.map((w) => windowKey(w)));
  return props.windows.filter((w) => !onKeys.has(windowKey(w)));
});

const hasErrorBanner = ref(false);
watch(
  () => [props.accessibilityGranted, props.daemonAccessibilityMismatch],
  () => {
    hasErrorBanner.value = !props.accessibilityGranted || props.daemonAccessibilityMismatch;
  },
  { immediate: true }
);

function fits(win: MovableWindow): boolean {
  if (!destination.value) return true;
  return windowFitsInRect(win.bounds, destination.value);
}

function canMove(win: MovableWindow, alreadyHere: boolean): boolean {
  return (
    !alreadyHere &&
    fits(win) &&
    !props.moving &&
    props.accessibilityGranted &&
    !props.daemonAccessibilityMismatch
  );
}

onMounted(() => {
  emit("refresh");
});
</script>

<template>
  <div
    class="studio-popover w-[344px] p-3.5 flex flex-col gap-2.5 text-left select-none"
    role="dialog"
    :aria-label="t('Move window here')"
    data-testid="move-window-popover"
    @click.stop
  >
    <div class="flex items-center justify-between gap-2">
      <span class="text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
        {{ t("Move window here") }}
      </span>
      <button
        type="button"
        class="btn-toolbar h-[22px] min-w-[24px] px-1"
        :disabled="loading"
        :title="t('Refresh')"
        :aria-label="t('Refresh')"
        @click="emit('refresh')"
      >
        <StudioIcon name="refresh" :size="11" :class="loading ? 'studio-spinner' : ''" />
      </button>
    </div>

    <!-- Accessibility warning banner -->
    <div
      v-if="hasErrorBanner"
      class="flex flex-col gap-2 rounded-[8px] p-2.5"
      :style="{
        background: 'var(--surface-stage)',
        border: '1px solid color-mix(in srgb, var(--status-warning) 45%, transparent)',
      }"
      data-testid="move-accessibility-banner"
    >
      <template v-if="daemonAccessibilityMismatch">
        <div class="flex items-start gap-2">
          <StudioIcon
            name="warning"
            :size="12"
            class="mt-0.5"
            :style="{ color: 'var(--status-warning)' }"
          />
          <span class="text-[11.5px] leading-snug" :style="{ color: 'var(--ink-secondary)' }">
            {{ t("The background service needs a restart to use Accessibility permission.") }}
          </span>
        </div>
        <div v-if="sessionsCount === 0" class="flex items-center gap-1.5">
          <button type="button" class="btn-primary btn-compact" @click="emit('restart-service')">
            {{ t("Restart service") }}
          </button>
          <button type="button" class="btn-secondary btn-compact" @click="emit('refresh')">
            {{ t("Check again") }}
          </button>
        </div>
        <template v-else>
          <span class="text-[11px]" :style="{ color: 'var(--ink-tertiary)' }">
            {{ t("Close active displays, then restart the service.") }}
          </span>
          <div>
            <button type="button" class="btn-secondary btn-compact" @click="emit('refresh')">
              {{ t("Check again") }}
            </button>
          </div>
        </template>
      </template>

      <template v-else>
        <div class="flex items-start gap-2">
          <StudioIcon
            name="accessibility"
            :size="12"
            class="mt-0.5"
            :style="{ color: 'var(--status-warning)' }"
          />
          <span class="text-[11.5px] leading-snug" :style="{ color: 'var(--ink-secondary)' }">
            {{ t("Accessibility permission is required to move app windows.") }}
          </span>
        </div>
        <div class="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            class="btn-primary btn-compact"
            @click="emit('request-accessibility')"
          >
            {{ t("Grant Accessibility") }}
          </button>
          <button type="button" class="btn-secondary btn-compact" @click="emit('refresh')">
            {{ t("Check again") }}
          </button>
          <button
            type="button"
            class="btn-secondary btn-compact"
            @click="emit('open-accessibility-settings')"
          >
            {{ t("Open System Settings") }}
          </button>
        </div>
      </template>
    </div>

    <!-- Window Inventory -->
    <div v-if="loading" class="flex h-[120px] items-center justify-center">
      <span
        class="studio-spinner inline-block h-4 w-4 rounded-full border-2 border-[var(--border-strong)] border-t-[var(--accent-fill)]"
      />
    </div>

    <div
      v-else-if="windows.length === 0"
      class="flex min-h-[80px] items-center justify-center text-[11.5px]"
      :style="{ color: 'var(--ink-secondary)' }"
    >
      {{ t("No open app windows found.") }}
    </div>

    <div v-else class="flex max-h-[260px] flex-col gap-2.5 overflow-y-auto pr-0.5">
      <div v-if="onThisDisplay.length > 0" class="flex flex-col gap-1">
        <span class="text-[11px] font-medium px-0.5" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("On this display") }}
        </span>
        <button
          v-for="win in onThisDisplay"
          :key="windowKey(win)"
          type="button"
          disabled
          class="flex items-center gap-2 rounded-[7px] px-2 py-1.5 text-left opacity-95"
          :style="{
            background: 'color-mix(in srgb, var(--surface-stage) 75%, transparent)',
            border: '1px solid var(--border-hairline)',
          }"
          :data-testid="`move-window-row-${windowKey(win)}`"
        >
          <StudioIcon name="window" :size="14" :style="{ color: 'var(--ink-secondary)' }" />
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <div class="flex items-center gap-1.5 min-w-0">
              <span class="text-[11.5px] font-medium shrink-0" :style="{ color: 'var(--ink-primary)' }">
                {{ win.appName }}
              </span>
              <span v-if="win.title" class="truncate text-[11.5px]" :style="{ color: 'var(--ink-secondary)' }">
                {{ win.title }}
              </span>
            </div>
            <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
              {{ win.bounds.width }} × {{ win.bounds.height }}
            </span>
          </div>
          <StudioIcon name="check" :size="12" :style="{ color: 'var(--status-live)' }" />
        </button>
      </div>

      <div v-if="otherWindows.length > 0" class="flex flex-col gap-1">
        <span class="text-[11px] font-medium px-0.5" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Other windows") }}
        </span>
        <button
          v-for="win in otherWindows"
          :key="windowKey(win)"
          type="button"
          :disabled="!canMove(win, false)"
          class="flex items-center gap-2 rounded-[7px] px-2 py-1.5 text-left transition-colors"
          :class="canMove(win, false) ? 'hover:bg-[var(--surface-subtle)] hover:border-[var(--accent-border)]' : 'opacity-65'"
          :style="{
            background: 'var(--surface-canvas)',
            border: '1px solid var(--border-hairline)',
          }"
          :data-testid="`move-window-row-${windowKey(win)}`"
          @click="emit('move', win)"
        >
          <StudioIcon name="window" :size="14" :style="{ color: 'var(--ink-secondary)' }" />
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <div class="flex items-center gap-1.5 min-w-0">
              <span class="text-[11.5px] font-medium shrink-0" :style="{ color: 'var(--ink-primary)' }">
                {{ win.appName }}
              </span>
              <span v-if="win.title" class="truncate text-[11.5px]" :style="{ color: 'var(--ink-secondary)' }">
                {{ win.title }}
              </span>
            </div>
            <div class="flex items-center gap-2">
              <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
                {{ win.bounds.width }} × {{ win.bounds.height }}
              </span>
              <span
                v-if="!fits(win)"
                class="text-[10.5px] font-semibold"
                :style="{ color: 'var(--status-warning)' }"
              >
                {{ t("Too large for this display") }}
              </span>
            </div>
          </div>
        </button>
      </div>
    </div>

    <div class="h-px w-full" :style="{ background: 'var(--border-hairline)' }" />

    <div class="flex flex-col gap-1.5">
      <p class="text-[11px] m-0 leading-snug" :style="{ color: 'var(--ink-tertiary)' }">
        {{ t("You can also drag windows past the edge of your main screen.") }}
      </p>
      <div class="flex items-center gap-2">
        <code
          class="font-mono-metric flex-1 truncate text-[10.5px]"
          :style="{ color: 'var(--ink-secondary)' }"
        >
          agentscreen move {{ shortSessionId(session.id) }} --pid &lt;PID&gt;
        </code>
        <button
          type="button"
          class="btn-toolbar h-[22px] min-w-[24px] px-1"
          :title="t('Copy move command')"
          :aria-label="t('Copy move command')"
          @click="emit('copy-move-cmd')"
        >
          <StudioIcon name="copy" :size="11" />
        </button>
      </div>
    </div>
  </div>
</template>
