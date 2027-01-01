<script setup lang="ts">
import { computed, ref } from "vue";
import type { Appearance, DisplayDoctor, Language, PermissionStatus } from "../types/studio.ts";
import AgentScreenMark from "./AgentScreenMark.vue";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  doctor: DisplayDoctor | null;
  localScreenRecordingGranted: boolean;
  localAccessibilityGranted: boolean;
  hasDaemonRecordingMismatch: boolean;
  hasDaemonAccessibilityMismatch: boolean;
  appearance: Appearance;
  language: Language;
  onRefresh: () => Promise<void>;
  onRestartService: () => Promise<void>;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "close"): void;
  (e: "set-appearance", next: Appearance): void;
  (e: "set-language", next: Language): void;
  (e: "request-permission", kind: "screen_recording" | "accessibility"): void;
  (e: "open-settings", kind: "screen_recording" | "accessibility"): void;
}>();

const refreshing = ref(false);
const restarting = ref(false);
const localError = ref<string | null>(null);

const recordingStatus = computed<PermissionStatus>(() => {
  if (props.hasDaemonRecordingMismatch) return "needs_restart";
  if (props.doctor?.screenRecording === "simulated") return "simulated";
  return props.localScreenRecordingGranted ? "granted" : "denied";
});

const accessibilityStatus = computed<PermissionStatus>(() => {
  if (props.hasDaemonAccessibilityMismatch) return "needs_restart";
  if (props.doctor?.accessibility === "simulated") return "simulated";
  return props.localAccessibilityGranted ? "granted" : "denied";
});

const appearanceOptions: readonly { id: Appearance; labelKey: string; icon: "system" | "sun" | "moon" }[] = [
  { id: "system", labelKey: "System", icon: "system" },
  { id: "light", labelKey: "Light", icon: "sun" },
  { id: "dark", labelKey: "Dark", icon: "moon" },
];

const languageOptions: readonly { id: Language; label: string }[] = [
  { id: "system", label: "System" },
  { id: "en", label: "EN" },
  { id: "zh-Hans", label: "中文" },
];

function badgeInfo(status: PermissionStatus, isRequired: boolean): {
  label: string;
  fg: string;
  bg: string;
  authorized: boolean;
} {
  switch (status) {
    case "granted":
      return {
        label: props.t("Granted"),
        fg: "var(--status-live)",
        bg: "var(--status-live-soft)",
        authorized: true,
      };
    case "simulated":
      return {
        label: props.t("Simulated"),
        fg: "var(--accent-ink)",
        bg: "var(--accent-soft)",
        authorized: true,
      };
    case "needs_restart":
      return {
        label: props.t("Restart Needed"),
        fg: "var(--status-warning)",
        bg: "var(--status-warning-soft)",
        authorized: false,
      };
    default:
      return isRequired
        ? {
            label: props.t("Required"),
            fg: "var(--status-warning)",
            bg: "var(--status-warning-soft)",
            authorized: false,
          }
        : {
            label: props.t("Not Granted"),
            fg: "var(--ink-secondary)",
            bg: "var(--surface-subtle)",
            authorized: false,
          };
  }
}

const recBadge = computed(() => badgeInfo(recordingStatus.value, true));
const axBadge = computed(() => badgeInfo(accessibilityStatus.value, false));

async function handleRefreshClick(): Promise<void> {
  if (refreshing.value || restarting.value) return;
  refreshing.value = true;
  localError.value = null;
  try {
    await props.onRefresh();
  } catch (err) {
    localError.value = err instanceof Error ? err.message : String(err);
  } finally {
    refreshing.value = false;
  }
}

async function handleRestartClick(): Promise<void> {
  if (restarting.value) return;
  restarting.value = true;
  localError.value = null;
  try {
    await props.onRestartService();
  } catch (err) {
    localError.value = err instanceof Error ? err.message : String(err);
  } finally {
    restarting.value = false;
  }
}
</script>

<template>
  <div
    class="fixed inset-0 z-50 flex items-center justify-center p-4"
    :style="{ background: 'var(--scrim-color)' }"
    role="dialog"
    aria-modal="true"
    :aria-label="t('Permissions & Settings')"
    data-testid="permissions-modal"
    @click.self="emit('close')"
  >
    <div class="studio-modal w-[420px] max-w-full p-4 flex flex-col gap-2.5 select-none">
      <!-- Header -->
      <div class="flex items-center gap-3 pb-0.5">
        <AgentScreenMark :size="28" />
        <div class="flex flex-col gap-0.5 min-w-0">
          <h2 class="text-[16px] font-semibold tracking-[-0.2px] m-0" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Permissions & Settings") }}
          </h2>
          <p class="text-[11.5px] m-0 leading-snug" :style="{ color: 'var(--ink-secondary)' }">
            {{ t("AgentScreen requests only the macOS permissions needed for the features you use.") }}
          </p>
        </div>
      </div>

      <!-- Screen Recording Card -->
      <div
        class="flex flex-col gap-1.5 rounded-[12px] p-2.5"
        :style="{ background: 'var(--surface-canvas)', border: '1px solid var(--border-hairline)' }"
      >
        <div class="flex items-center gap-2">
          <StudioIcon name="record" :size="14" :style="{ color: recBadge.fg }" />
          <span class="text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Screen Recording") }}
          </span>
          <span class="flex-1" />
          <span
            class="inline-flex items-center gap-1 rounded-full px-2 py-[3px] text-[11px] font-medium"
            :style="{ color: recBadge.fg, background: recBadge.bg }"
          >
            <StudioIcon v-if="recBadge.authorized" name="checkCircle" :size="10" />
            <span v-else class="h-[5.5px] w-[5.5px] rounded-full" :style="{ background: recBadge.fg }" />
            {{ recBadge.label }}
          </span>
        </div>
        <p class="text-[11.5px] m-0" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Required for Live Studio, pop-out previews, and PNG screenshots.") }}
        </p>
        <div v-if="recordingStatus === 'needs_restart'" class="pt-0.5">
          <button
            type="button"
            class="btn-primary btn-compact"
            :disabled="restarting"
            @click="handleRestartClick"
          >
            {{ t("Restart service") }}
          </button>
        </div>
        <div v-else-if="!recBadge.authorized" class="flex items-center gap-2 pt-0.5">
          <button
            type="button"
            class="btn-primary btn-compact"
            @click="emit('request-permission', 'screen_recording')"
          >
            {{ t("Grant") }}
          </button>
          <button
            type="button"
            class="btn-secondary btn-compact"
            @click="emit('open-settings', 'screen_recording')"
          >
            {{ t("Open System Settings") }}
          </button>
        </div>
      </div>

      <!-- Accessibility Card -->
      <div
        class="flex flex-col gap-1.5 rounded-[12px] p-2.5"
        :style="{ background: 'var(--surface-canvas)', border: '1px solid var(--border-hairline)' }"
      >
        <div class="flex items-center gap-2">
          <StudioIcon name="accessibility" :size="14" :style="{ color: axBadge.fg }" />
          <span class="text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Accessibility") }}
          </span>
          <span
            class="font-mono-metric rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
            :style="{ background: 'var(--surface-subtle)', color: 'var(--ink-secondary)' }"
          >
            {{ t("Optional") }}
          </span>
          <span class="flex-1" />
          <span
            class="inline-flex items-center gap-1 rounded-full px-2 py-[3px] text-[11px] font-medium"
            :style="{ color: axBadge.fg, background: axBadge.bg }"
          >
            <StudioIcon v-if="axBadge.authorized" name="checkCircle" :size="10" />
            <span v-else class="h-[5.5px] w-[5.5px] rounded-full" :style="{ background: axBadge.fg }" />
            {{ axBadge.label }}
          </span>
        </div>
        <p class="text-[11.5px] m-0" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Used only when moving other apps’ windows.") }}
        </p>
        <div v-if="accessibilityStatus === 'needs_restart'" class="pt-0.5">
          <button
            type="button"
            class="btn-primary btn-compact"
            :disabled="restarting"
            @click="handleRestartClick"
          >
            {{ t("Restart service") }}
          </button>
        </div>
        <div v-else-if="!axBadge.authorized" class="flex items-center gap-2 pt-0.5">
          <button
            type="button"
            class="btn-secondary btn-compact"
            @click="emit('open-settings', 'accessibility')"
          >
            {{ t("Open System Settings") }}
          </button>
        </div>
      </div>

      <!-- Appearance Selector -->
      <div
        class="flex items-center justify-between gap-2 rounded-[12px] px-2.5 py-2"
        :style="{ background: 'var(--surface-canvas)', border: '1px solid var(--border-hairline)' }"
      >
        <div class="flex items-center gap-2">
          <StudioIcon name="system" :size="14" :style="{ color: 'var(--ink-secondary)' }" />
          <span class="text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Appearance") }}
          </span>
        </div>
        <div
          class="flex items-center gap-0.5 rounded-[8px] p-[2.5px]"
          :style="{ background: 'var(--surface-subtle)' }"
        >
          <button
            v-for="opt in appearanceOptions"
            :key="opt.id"
            type="button"
            class="flex items-center gap-1 rounded-[6px] px-2 py-1 text-[11.5px] font-medium transition-all"
            :style="
              appearance === opt.id
                ? {
                    background: 'var(--surface-elevated)',
                    color: 'var(--ink-primary)',
                    boxShadow: '0 1px 2px var(--shadow-color)',
                    border: '1px solid var(--border-hairline)',
                  }
                : { color: 'var(--ink-secondary)', border: '1px solid transparent' }
            "
            :data-testid="`appearance-${opt.id}`"
            @click="emit('set-appearance', opt.id)"
          >
            <StudioIcon :name="opt.icon" :size="11" />
            <span>{{ t(opt.labelKey) }}</span>
          </button>
        </div>
      </div>

      <!-- Language Selector -->
      <div
        class="flex items-center justify-between gap-2 rounded-[12px] px-2.5 py-2"
        :style="{ background: 'var(--surface-canvas)', border: '1px solid var(--border-hairline)' }"
      >
        <div class="flex items-center gap-2">
          <StudioIcon name="globe" :size="14" :style="{ color: 'var(--ink-secondary)' }" />
          <span class="text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Language") }}
          </span>
        </div>
        <div
          class="flex items-center gap-0.5 rounded-[8px] p-[2.5px]"
          :style="{ background: 'var(--surface-subtle)' }"
        >
          <button
            v-for="opt in languageOptions"
            :key="opt.id"
            type="button"
            class="rounded-[6px] px-2.5 py-1 text-[11.5px] font-medium transition-all"
            :style="
              language === opt.id
                ? {
                    background: 'var(--surface-elevated)',
                    color: 'var(--ink-primary)',
                    boxShadow: '0 1px 2px var(--shadow-color)',
                    border: '1px solid var(--border-hairline)',
                  }
                : { color: 'var(--ink-secondary)', border: '1px solid transparent' }
            "
            :data-testid="`language-${opt.id}`"
            @click="emit('set-language', opt.id)"
          >
            {{ opt.id === 'system' ? t('System') : opt.label }}
          </button>
        </div>
      </div>

      <!-- Service Status Card -->
      <div
        v-if="doctor"
        class="flex flex-col gap-1.5 rounded-[10px] p-2.5"
        :style="{ background: 'var(--surface-stage)', border: '1px solid var(--border-hairline)' }"
        data-testid="permissions-service-status"
      >
        <span
          class="text-[10.5px] font-semibold uppercase tracking-[0.7px]"
          :style="{ color: 'var(--ink-tertiary)' }"
        >
          {{ t("Service Status") }}
        </span>
        <div class="flex items-center gap-2">
          <span
            class="h-1.5 w-1.5 rounded-full"
            :style="{ background: doctor.virtualDisplayAvailable ? 'var(--status-live)' : 'var(--status-warning)' }"
          />
          <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
            {{ t(doctor.backend === "mock" ? "Simulated Mock Backend" : "macOS Virtual Display") }}
          </span>
          <span class="flex-1" />
          <span
            class="font-mono-metric rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
            :style="{ background: 'var(--surface-subtle)', color: 'var(--ink-secondary)' }"
          >
            {{ t("PID %@", [String(doctor.pid)]) }}
          </span>
        </div>
        <span class="text-[11.5px]" :style="{ color: 'var(--ink-secondary)' }">
          {{ t(doctor.virtualDisplayAvailable ? "Virtual Display API available" : "Virtual Display API unavailable") }}
        </span>
      </div>

      <div v-if="localError" class="text-[11.5px]" :style="{ color: 'var(--status-warning)' }">
        {{ localError }}
      </div>

      <!-- Footer -->
      <div class="flex items-center justify-between pt-1">
        <button
          type="button"
          class="btn-secondary btn-compact"
          :disabled="refreshing || restarting"
          data-testid="permissions-refresh-btn"
          @click="handleRefreshClick"
        >
          <StudioIcon name="refresh" :size="11" :class="refreshing ? 'studio-spinner' : ''" />
          <span>{{ t("Refresh") }}</span>
        </button>
        <button
          type="button"
          class="btn-primary btn-compact"
          data-testid="permissions-done-btn"
          @click="emit('close')"
        >
          {{ t("Done") }}
        </button>
      </div>
    </div>
  </div>
</template>
