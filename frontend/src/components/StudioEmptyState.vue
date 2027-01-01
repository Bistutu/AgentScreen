<script setup lang="ts">
import type { PixelSize, ToastNotice } from "../types/studio.ts";
import { QUICK_CREATE_PRESETS, formatResolution } from "../lib/format.ts";
import DisplayStageGlyph from "./DisplayStageGlyph.vue";
import StudioIcon from "./StudioIcon.vue";

defineProps<{
  creating: boolean;
  canCreate: boolean;
  localScreenRecordingGranted: boolean;
  localAccessibilityGranted: boolean;
  hasDaemonRecordingMismatch: boolean;
  hasDaemonAccessibilityMismatch: boolean;
  toast?: ToastNotice | null;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "quick-create", size: PixelSize): void;
  (e: "open-custom"): void;
  (e: "request-permission", kind: "screen_recording" | "accessibility"): void;
  (e: "open-settings", kind: "screen_recording" | "accessibility"): void;
  (e: "restart-service"): void;
}>();
</script>

<template>
  <div
    class="relative flex h-full w-full items-center justify-center overflow-y-auto p-6 select-none"
    data-testid="studio-empty-state"
  >
    <div class="flex max-w-[680px] flex-col items-center gap-5 text-center">
      <!-- Dual-plane Studio Monolith illustration -->
      <div class="relative h-[96px] w-[152px]" aria-hidden="true">
        <div
          class="absolute left-[10px] top-[5px] h-[64px] w-[100px] rounded-[12px]"
          :style="{
            background: 'var(--surface-stage)',
            border: '1px solid var(--border-strong)',
          }"
        />
        <div
          class="absolute right-[8px] bottom-[3px] flex h-[66px] w-[104px] items-center justify-center rounded-[12px]"
          :style="{
            background: 'var(--surface-elevated)',
            border: '1.25px solid var(--accent-border)',
            boxShadow: '0 6px 14px color-mix(in srgb, var(--accent-fill) 16%, transparent)',
          }"
        >
          <StudioIcon name="moveWindow" :size="20" :stroke-width="1.3" :style="{ color: 'var(--accent-ink)' }" />
        </div>
      </div>

      <!-- Headlines -->
      <div class="flex flex-col items-center gap-1.5">
        <h1 class="text-[20px] font-semibold tracking-[-0.3px] m-0" :style="{ color: 'var(--ink-primary)' }">
          {{ t("No virtual displays") }}
        </h1>
        <p class="max-w-[460px] text-[13px] m-0 leading-relaxed" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Create a virtual display to see its live screen right here — without disturbing your main desktop.") }}
        </p>
      </div>

      <!-- Quick create preset cards -->
      <div class="flex flex-col items-center gap-3">
        <div class="flex items-center gap-1.5">
          <span
            class="text-[10.5px] font-semibold uppercase tracking-[0.8px]"
            :style="{ color: 'var(--ink-tertiary)' }"
          >
            {{ t("Quick create") }}
          </span>
          <span
            v-if="creating"
            class="studio-spinner inline-block h-3 w-3 rounded-full border-2 border-[var(--border-strong)] border-t-[var(--accent-fill)]"
          />
        </div>

        <div class="flex flex-wrap items-center justify-center gap-3">
          <button
            v-for="preset in QUICK_CREATE_PRESETS"
            :key="preset.id"
            type="button"
            class="studio-card group flex w-[112px] flex-col items-center gap-2 rounded-[12px] px-2.5 py-2.5 disabled:opacity-55"
            :disabled="creating || !canCreate"
            :data-testid="`quick-create-${preset.id}`"
            @click="emit('quick-create', preset.size)"
          >
            <div class="flex h-[38px] items-center justify-center">
              <DisplayStageGlyph
                :size="preset.size"
                :max-width="48"
                :max-height="32"
              />
            </div>
            <div class="flex flex-col items-center gap-0.5">
              <span
                class="text-[13px] font-semibold leading-tight"
                :style="{ color: 'var(--ink-primary)' }"
              >
                {{ preset.id === 'portrait' ? t('Portrait') : preset.shortTitle }}
              </span>
              <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
                {{ formatResolution(preset.size) }}
              </span>
            </div>
          </button>

          <button
            type="button"
            class="flex w-[106px] flex-col items-center gap-2 rounded-[12px] px-2.5 py-2.5 transition-all hover:bg-[var(--surface-elevated)] hover:border-[var(--border-strong)] disabled:opacity-55"
            :style="{
              background: 'color-mix(in srgb, var(--surface-stage) 65%, transparent)',
              border: '1px solid var(--border-hairline)',
            }"
            :disabled="creating || !canCreate"
            data-testid="quick-create-custom"
            @click="emit('open-custom')"
          >
            <div class="flex h-[38px] items-center justify-center">
              <div
                class="flex h-[30px] w-[42px] items-center justify-center rounded-[7px]"
                :style="{ border: '1.2px dashed var(--border-strong)' }"
              >
                <StudioIcon name="sliders" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
              </div>
            </div>
            <div class="flex flex-col items-center gap-0.5">
              <span class="text-[13px] font-semibold leading-tight" :style="{ color: 'var(--ink-primary)' }">
                {{ t("Custom…") }}
              </span>
              <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-tertiary)' }">
                640–3840
              </span>
            </div>
          </button>
        </div>
      </div>

      <!-- CLI / MCP hint + Permission Readiness Bar -->
      <div class="flex flex-col items-center gap-2 pt-0.5">
        <p class="text-[11.5px] m-0" :style="{ color: 'var(--ink-tertiary)' }">
          {{ t("Displays created from the CLI or MCP appear here automatically.") }}
        </p>

        <div class="flex flex-wrap items-center justify-center gap-2.5">
          <!-- Screen Recording pill -->
          <div
            class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-[5px] text-[11.5px]"
            :style="{
              background: 'var(--surface-elevated)',
              border: '1px solid var(--border-hairline)',
            }"
            data-testid="readiness-recording"
          >
            <span
              class="h-[5.5px] w-[5.5px] rounded-full"
              :style="{
                background: localScreenRecordingGranted && !hasDaemonRecordingMismatch
                  ? 'var(--status-live)'
                  : 'var(--status-warning)',
              }"
            />
            <span class="font-medium" :style="{ color: 'var(--ink-primary)' }">
              {{ t("Screen Recording") }}
            </span>
            <span
              v-if="localScreenRecordingGranted && !hasDaemonRecordingMismatch"
              :style="{ color: 'var(--ink-secondary)' }"
            >
              {{ t("Ready") }}
            </span>
            <button
              v-else-if="hasDaemonRecordingMismatch"
              type="button"
              class="font-medium"
              :style="{ color: 'var(--status-warning)' }"
              @click="emit('restart-service')"
            >
              {{ t("Restart service") }}
            </button>
            <template v-else>
              <button
                type="button"
                class="font-medium"
                :style="{ color: 'var(--accent-ink)' }"
                @click="emit('request-permission', 'screen_recording')"
              >
                {{ t("Grant") }}
              </button>
              <button
                type="button"
                class="opacity-75 hover:opacity-100"
                :style="{ color: 'var(--ink-secondary)' }"
                :title="t('Open System Settings')"
                :aria-label="t('Open System Settings')"
                @click="emit('open-settings', 'screen_recording')"
              >
                <StudioIcon name="external" :size="11" />
              </button>
            </template>
          </div>

          <!-- Accessibility pill -->
          <div
            class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-[5px] text-[11.5px]"
            :style="{
              background: 'var(--surface-elevated)',
              border: '1px solid var(--border-hairline)',
            }"
            data-testid="readiness-accessibility"
          >
            <span
              class="h-[5.5px] w-[5.5px] rounded-full"
              :style="{
                background: localAccessibilityGranted && !hasDaemonAccessibilityMismatch
                  ? 'var(--status-live)'
                  : 'var(--status-warning)',
              }"
            />
            <span class="font-medium" :style="{ color: 'var(--ink-primary)' }">
              {{ t("Accessibility") }}
            </span>
            <span
              v-if="localAccessibilityGranted && !hasDaemonAccessibilityMismatch"
              :style="{ color: 'var(--ink-secondary)' }"
            >
              {{ t("Ready") }}
            </span>
            <button
              v-else-if="hasDaemonAccessibilityMismatch"
              type="button"
              class="font-medium"
              :style="{ color: 'var(--status-warning)' }"
              @click="emit('restart-service')"
            >
              {{ t("Restart service") }}
            </button>
            <template v-else>
              <button
                type="button"
                class="font-medium"
                :style="{ color: 'var(--accent-ink)' }"
                @click="emit('request-permission', 'accessibility')"
              >
                {{ t("Grant") }}
              </button>
              <button
                type="button"
                class="opacity-75 hover:opacity-100"
                :style="{ color: 'var(--ink-secondary)' }"
                :title="t('Open System Settings')"
                :aria-label="t('Open System Settings')"
                @click="emit('open-settings', 'accessibility')"
              >
                <StudioIcon name="external" :size="11" />
              </button>
            </template>
          </div>
        </div>
      </div>
    </div>

    <Transition name="toast">
      <div
        v-if="toast"
        class="hud-pill pointer-events-none fixed bottom-4 left-1/2 z-30 -translate-x-1/2 flex items-center gap-2 rounded-full px-3 py-[7px] shadow-xl"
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
</template>
