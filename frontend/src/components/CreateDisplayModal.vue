<script setup lang="ts">
import { computed, ref } from "vue";
import type { CreateDisplayRequest, DisplaySession, PixelSize } from "../types/studio.ts";
import {
  DISPLAY_PRESETS,
  LEASE_OPTIONS,
  MAXIMUM_DISPLAYS,
  findPresetBySize,
  formatMegapixels,
  formatResolution,
  suggestedDisplayName,
  validatePixelSize,
  type DisplayPresetSpec,
  type LeaseOptionId,
} from "../lib/format.ts";
import DisplayStageGlyph from "./DisplayStageGlyph.vue";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  sessions: DisplaySession[];
  creating: boolean;
  canCreate: boolean;
  onSubmit: (req: CreateDisplayRequest) => Promise<void>;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "cancel"): void;
}>();

const selectedMode = ref<DisplayPresetSpec["id"] | "custom">("fhd1080");
const customWidth = ref("2560");
const customHeight = ref("1080");
const displayName = ref("");
const leaseId = ref<LeaseOptionId>("none");
const hiDPI = ref(false);
const localError = ref<string | null>(null);
const submitting = ref(false);

const topRowPresets = computed(() => [
  DISPLAY_PRESETS[0], // 1080p
  DISPLAY_PRESETS[1], // 1440p
  DISPLAY_PRESETS[2], // 4K
]);

const bottomRowPresets = computed(() => [
  DISPLAY_PRESETS[3], // 720p
  DISPLAY_PRESETS[4], // Portrait
]);

const customValidation = computed(() => {
  if (selectedMode.value !== "custom") {
    return { valid: true, size: null, errorKey: null };
  }
  return validatePixelSize(customWidth.value, customHeight.value);
});

const resolvedSize = computed<PixelSize>(() => {
  if (selectedMode.value === "custom") {
    return customValidation.value.size ?? { width: 1920, height: 1080 };
  }
  const found = DISPLAY_PRESETS.find((p) => p.id === selectedMode.value);
  return found?.size ?? { width: 1920, height: 1080 };
});

const isValid = computed(() => customValidation.value.valid);

const isBusy = computed(() => props.creating || submitting.value);
const canSubmit = computed(() => isValid.value && props.canCreate && !isBusy.value);

const namePlaceholder = computed(() => {
  const suggestion = suggestedDisplayName(props.sessions);
  return suggestion
    ? props.t("Optional (e.g. %@)", [suggestion])
    : props.t("Optional");
});

const mpLabel = computed(() => props.t("%.1f MP", [formatMegapixels(resolvedSize.value)]));

function selectPreset(preset: DisplayPresetSpec): void {
  selectedMode.value = preset.id;
  localError.value = null;
}

function selectCustom(): void {
  if (selectedMode.value !== "custom") {
    customWidth.value = String(resolvedSize.value.width);
    customHeight.value = String(resolvedSize.value.height);
    selectedMode.value = "custom";
  }
  localError.value = null;
}

function swapOrientation(): void {
  const swapped: PixelSize = {
    width: resolvedSize.value.height,
    height: resolvedSize.value.width,
  };
  const preset = findPresetBySize(swapped);
  if (preset) {
    selectedMode.value = preset.id;
  } else {
    customWidth.value = String(swapped.width);
    customHeight.value = String(swapped.height);
    selectedMode.value = "custom";
  }
  localError.value = null;
}

async function onFormSubmit(): Promise<void> {
  if (!canSubmit.value) return;
  localError.value = null;
  submitting.value = true;
  const lease = LEASE_OPTIONS.find((l) => l.id === leaseId.value);
  const req: CreateDisplayRequest =
    lease?.seconds == null
      ? {
          name: displayName.value.trim(),
          width: resolvedSize.value.width,
          height: resolvedSize.value.height,
          persist: true,
          hiDPI: hiDPI.value,
        }
      : {
          name: displayName.value.trim(),
          width: resolvedSize.value.width,
          height: resolvedSize.value.height,
          ttlSeconds: lease.seconds,
          hiDPI: hiDPI.value,
        };
  try {
    await props.onSubmit(req);
  } catch (err) {
    localError.value = err instanceof Error ? err.message : String(err);
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div
    class="fixed inset-0 z-50 flex items-center justify-center p-4"
    :style="{ background: 'var(--scrim-color)' }"
    role="dialog"
    aria-modal="true"
    :aria-label="t('New display')"
    data-testid="create-display-modal"
    @click.self="!isBusy && emit('cancel')"
  >
    <form
      class="studio-modal w-[440px] max-w-full p-[18px] flex flex-col gap-3 select-none"
      @submit.prevent="onFormSubmit"
    >
      <!-- Header -->
      <div class="flex items-baseline justify-between gap-2">
        <div class="flex flex-col gap-0.5">
          <h2 class="text-[16px] font-semibold tracking-[-0.2px] m-0" :style="{ color: 'var(--ink-primary)' }">
            {{ t("New display") }}
          </h2>
          <p class="text-[11.5px] m-0" :style="{ color: 'var(--ink-secondary)' }">
            {{ t("Opens live in AgentScreen immediately after creation.") }}
          </p>
        </div>
        <span class="font-mono-metric text-[10.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ sessions.length }} / {{ MAXIMUM_DISPLAYS }}
        </span>
      </div>

      <!-- Morphing Aspect-Ratio Stage Preview -->
      <div
        class="relative flex h-[112px] items-center justify-center rounded-[10px] transition-colors"
        :style="{
          background: 'var(--surface-stage)',
          border: `1px solid ${isValid ? 'var(--border-hairline)' : 'color-mix(in srgb, var(--status-danger) 50%, transparent)'}`,
        }"
      >
        <DisplayStageGlyph
          :size="resolvedSize"
          :max-width="184"
          :max-height="80"
          :is-hovered="true"
          :is-offline="!isValid"
          :show-center-telemetry="true"
        />

        <span
          class="font-mono-metric absolute left-2.5 top-2.5 rounded-[6px] px-[7px] py-[3px] text-[10.5px] font-medium"
          :style="
            isValid
              ? { background: 'var(--surface-subtle)', color: 'var(--ink-secondary)' }
              : { background: 'var(--status-danger-soft)', color: 'var(--status-danger)' }
          "
          data-testid="create-mp-badge"
        >
          {{ mpLabel }}
        </span>

        <button
          type="button"
          class="btn-toolbar absolute right-2.5 top-2.5 h-7 w-7"
          :style="{ background: 'var(--surface-elevated)' }"
          :title="t('Swap width and height')"
          :aria-label="t('Swap width and height')"
          data-testid="create-swap-btn"
          @click="swapOrientation"
        >
          <StudioIcon name="rotate" :size="12" />
        </button>
      </div>

      <!-- 3×2 Preset Grid -->
      <div class="flex flex-col gap-1.5">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Resolution") }}
        </span>
        <div class="grid grid-cols-3 gap-2">
          <button
            v-for="preset in topRowPresets"
            :key="preset.id"
            type="button"
            class="flex flex-col items-start gap-0.5 rounded-[8px] px-2.5 py-2 text-left transition-all"
            :style="
              selectedMode === preset.id
                ? {
                    background: 'var(--accent-soft)',
                    border: '1.25px solid var(--accent-border)',
                  }
                : {
                    background: 'var(--surface-canvas)',
                    border: '1px solid var(--border-hairline)',
                  }
            "
            :data-testid="`create-preset-${preset.id}`"
            @click="selectPreset(preset)"
          >
            <span
              class="text-[13px] font-semibold leading-tight"
              :style="{ color: selectedMode === preset.id ? 'var(--accent-ink)' : 'var(--ink-primary)' }"
            >
              {{ preset.shortTitle }}
            </span>
            <span
              class="font-mono-metric text-[10.5px]"
              :style="{
                color: selectedMode === preset.id ? 'var(--accent-ink)' : 'var(--ink-secondary)',
                opacity: selectedMode === preset.id ? 0.85 : 1,
              }"
            >
              {{ formatResolution(preset.size) }}
            </span>
          </button>

          <button
            v-for="preset in bottomRowPresets"
            :key="preset.id"
            type="button"
            class="flex flex-col items-start gap-0.5 rounded-[8px] px-2.5 py-2 text-left transition-all"
            :style="
              selectedMode === preset.id
                ? {
                    background: 'var(--accent-soft)',
                    border: '1.25px solid var(--accent-border)',
                  }
                : {
                    background: 'var(--surface-canvas)',
                    border: '1px solid var(--border-hairline)',
                  }
            "
            :data-testid="`create-preset-${preset.id}`"
            @click="selectPreset(preset)"
          >
            <span
              class="text-[13px] font-semibold leading-tight"
              :style="{ color: selectedMode === preset.id ? 'var(--accent-ink)' : 'var(--ink-primary)' }"
            >
              {{ preset.id === 'portrait' ? t('Portrait') : preset.shortTitle }}
            </span>
            <span
              class="font-mono-metric text-[10.5px]"
              :style="{
                color: selectedMode === preset.id ? 'var(--accent-ink)' : 'var(--ink-secondary)',
                opacity: selectedMode === preset.id ? 0.85 : 1,
              }"
            >
              {{ formatResolution(preset.size) }}
            </span>
          </button>

          <button
            type="button"
            class="flex flex-col items-start gap-0.5 rounded-[8px] px-2.5 py-2 text-left transition-all"
            :style="
              selectedMode === 'custom'
                ? {
                    background: 'var(--accent-soft)',
                    border: '1.25px solid var(--accent-border)',
                  }
                : {
                    background: 'var(--surface-canvas)',
                    border: '1px solid var(--border-hairline)',
                  }
            "
            data-testid="create-preset-custom"
            @click="selectCustom"
          >
            <span
              class="flex items-center gap-1 text-[13px] font-semibold leading-tight"
              :style="{ color: selectedMode === 'custom' ? 'var(--accent-ink)' : 'var(--ink-primary)' }"
            >
              <StudioIcon name="sliders" :size="11" />
              <span>{{ t("Custom…") }}</span>
            </span>
            <span
              class="font-mono-metric text-[10.5px]"
              :style="{
                color: selectedMode === 'custom' ? 'var(--accent-ink)' : 'var(--ink-tertiary)',
                opacity: selectedMode === 'custom' ? 0.85 : 1,
              }"
            >
              640–3840
            </span>
          </button>
        </div>
      </div>

      <!-- Expandable Custom Resolution Drawer -->
      <div
        v-if="selectedMode === 'custom'"
        class="flex flex-col gap-1.5 rounded-[10px] p-3"
        :style="{
          background: 'var(--surface-canvas)',
          border: `1px solid ${isValid ? 'var(--border-hairline)' : 'color-mix(in srgb, var(--status-danger) 50%, transparent)'}`,
        }"
        data-testid="create-custom-drawer"
      >
        <div class="flex items-end gap-2">
          <label class="flex flex-1 flex-col gap-1">
            <span class="text-[10.5px] font-semibold" :style="{ color: 'var(--ink-secondary)' }">
              {{ t("Width") }}
            </span>
            <input
              v-model="customWidth"
              type="text"
              inputmode="numeric"
              class="studio-input font-mono-metric"
              placeholder="1920"
              data-testid="create-custom-width"
            />
          </label>
          <span class="pb-2 font-mono-metric text-[13px]" :style="{ color: 'var(--ink-tertiary)' }">×</span>
          <label class="flex flex-1 flex-col gap-1">
            <span class="text-[10.5px] font-semibold" :style="{ color: 'var(--ink-secondary)' }">
              {{ t("Height") }}
            </span>
            <input
              v-model="customHeight"
              type="text"
              inputmode="numeric"
              class="studio-input font-mono-metric"
              placeholder="1080"
              data-testid="create-custom-height"
            />
          </label>
        </div>
        <span
          class="text-[11.5px]"
          :style="{ color: isValid ? 'var(--ink-secondary)' : 'var(--status-danger)' }"
          data-testid="create-validation-msg"
        >
          {{ t(customValidation.errorKey ?? "640–3840 px per side, up to 8.3M pixels") }}
        </span>
      </div>

      <!-- Display Name -->
      <label class="flex flex-col gap-1">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Name") }}
        </span>
        <input
          v-model="displayName"
          type="text"
          class="studio-input"
          :placeholder="namePlaceholder"
          maxlength="40"
          data-testid="create-name-input"
        />
      </label>

      <!-- Duration Segmented Selector -->
      <div class="flex flex-col gap-1">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("Duration") }}
        </span>
        <div
          class="grid grid-cols-4 gap-[3px] rounded-[8px] p-[3px]"
          :style="{ background: 'var(--surface-subtle)' }"
        >
          <button
            v-for="opt in LEASE_OPTIONS"
            :key="opt.id"
            type="button"
            class="rounded-[6px] py-[6px] text-[11.5px] font-medium transition-all"
            :style="
              leaseId === opt.id
                ? {
                    background: 'var(--surface-elevated)',
                    color: 'var(--ink-primary)',
                    boxShadow: '0 1px 3px var(--shadow-color)',
                    border: '1px solid var(--border-hairline)',
                  }
                : { color: 'var(--ink-secondary)', border: '1px solid transparent' }
            "
            :data-testid="`create-lease-${opt.id}`"
            @click="leaseId = opt.id"
          >
            {{ t(opt.labelKey) }}
          </button>
        </div>
      </div>

      <!-- HiDPI Toggle -->
      <div class="flex items-center justify-between gap-2 pt-0.5">
        <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ t("HiDPI Retina scaling (2×)") }}
        </span>
        <button
          type="button"
          role="switch"
          class="studio-switch"
          :aria-checked="hiDPI"
          :aria-label="t('HiDPI Retina scaling (2×)')"
          data-testid="create-hidpi-toggle"
          @click="hiDPI = !hiDPI"
        >
          <span class="studio-switch-thumb" />
        </button>
      </div>

      <!-- Error Alert -->
      <div
        v-if="localError"
        class="flex items-center gap-2 rounded-[8px] p-2.5 text-[11.5px]"
        :style="{ background: 'var(--status-danger-soft)', color: 'var(--status-danger)' }"
      >
        <StudioIcon name="warning" :size="12" />
        <span>{{ localError }}</span>
      </div>

      <!-- Footer Actions -->
      <div class="flex items-center justify-end gap-2 pt-1">
        <span
          v-if="isBusy"
          class="studio-spinner inline-block h-3.5 w-3.5 rounded-full border-2 border-[var(--border-strong)] border-t-[var(--accent-fill)]"
        />
        <button
          type="button"
          class="btn-secondary"
          :disabled="isBusy"
          data-testid="create-cancel-btn"
          @click="emit('cancel')"
        >
          {{ t("Cancel") }}
        </button>
        <button
          type="submit"
          class="btn-primary"
          :disabled="!canSubmit"
          data-testid="create-submit-btn"
        >
          {{ t("Create") }}
        </button>
      </div>
    </form>
  </div>
</template>
