<script setup lang="ts">
import { computed } from "vue";
import type { PixelSize } from "../types/studio.ts";
import { aspectRatioLabel, fitGlyphFrame, formatResolution } from "../lib/format.ts";
import StudioIcon from "./StudioIcon.vue";

const props = withDefaults(
  defineProps<{
    size: PixelSize;
    maxWidth?: number;
    maxHeight?: number;
    isHovered?: boolean;
    isActive?: boolean;
    isOffline?: boolean;
    showCenterTelemetry?: boolean;
  }>(),
  {
    maxWidth: 136,
    maxHeight: 76,
    isHovered: false,
    isActive: false,
    isOffline: false,
    showCenterTelemetry: false,
  }
);

const frame = computed(() =>
  fitGlyphFrame(props.size, props.maxWidth, props.maxHeight, props.showCenterTelemetry)
);

const standWidth = computed(() => Math.max(22, Math.min(42, Math.round(frame.value.width * 0.3))));
const ratioText = computed(() => aspectRatioLabel(props.size));
const resText = computed(() => formatResolution(props.size));

const bezelBorderColor = computed(() => {
  if (props.isOffline) return "color-mix(in srgb, var(--status-warning) 50%, transparent)";
  if (props.isActive) return "color-mix(in srgb, var(--accent-fill) 72%, transparent)";
  if (props.isHovered) return "var(--accent-border)";
  return "var(--stage-bezel-stroke)";
});

const screenBg = computed(() => {
  if (props.isActive) {
    return "linear-gradient(135deg, color-mix(in srgb, var(--accent-fill) 22%, transparent), color-mix(in srgb, var(--accent-fill) 8%, transparent))";
  }
  return "linear-gradient(135deg, var(--stage-screen-top), var(--stage-screen-bottom))";
});
</script>

<template>
  <div class="inline-flex flex-col items-center gap-[5px] select-none" aria-hidden="true">
    <div
      class="relative flex items-center justify-center rounded-[8px] transition-all duration-300"
      :style="{
        width: `${frame.width}px`,
        height: `${frame.height}px`,
        background: screenBg,
        border: `${isActive ? 1.5 : 1}px solid ${bezelBorderColor}`,
        boxShadow: isActive
          ? '0 3px 10px color-mix(in srgb, var(--accent-fill) 20%, transparent)'
          : isHovered
            ? '0 3px 10px var(--shadow-color)'
            : '0 1px 4px var(--shadow-color)',
        transitionTimingFunction: 'var(--ease-smooth)',
      }"
    >
      <div
        v-if="!isOffline"
        class="pointer-events-none absolute inset-[1.5px] rounded-[6.5px]"
        :style="{
          background:
            'linear-gradient(135deg, rgba(255,255,255,0.12) 0%, rgba(255,255,255,0) 48%)',
        }"
      />

      <div v-if="showCenterTelemetry" class="relative z-10 flex flex-col items-center gap-0.5 px-1.5">
        <span
          class="font-mono-metric font-semibold leading-tight tracking-tight"
          :style="{
            color: 'var(--ink-primary)',
            fontSize: frame.width < 92 ? '10px' : '12px',
          }"
        >
          {{ resText }}
        </span>
        <span class="font-mono-metric text-[10.5px] font-medium" :style="{ color: 'var(--accent-ink)' }">
          {{ ratioText }}
        </span>
      </div>

      <StudioIcon
        v-else-if="isOffline"
        name="boltSlash"
        :size="13"
        :style="{ color: 'var(--status-warning)', opacity: 0.85 }"
      />

      <StudioIcon
        v-else-if="isActive"
        name="play"
        :size="11"
        :style="{ color: 'var(--accent-ink)' }"
      />

      <div
        v-else-if="frame.width >= 34 && frame.height >= 28"
        class="pointer-events-none absolute inset-[7px] rounded-[3px]"
        :style="{
          border: '0.75px dashed var(--stage-bezel-stroke)',
          opacity: isHovered ? 0.78 : 0.42,
        }"
      />
    </div>

    <div
      class="h-[2.5px] rounded-full transition-all duration-300"
      :style="{
        width: `${standWidth}px`,
        background: isActive ? 'var(--accent-ink)' : 'var(--stage-stand-fill)',
        opacity: isActive ? 0.65 : isHovered ? 0.9 : 0.65,
        transitionTimingFunction: 'var(--ease-smooth)',
      }"
    />
  </div>
</template>
