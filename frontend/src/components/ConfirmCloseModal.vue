<script setup lang="ts">
import type { DisplaySession } from "../types/studio.ts";
import { formatResolution } from "../lib/format.ts";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  session: DisplaySession;
  busy?: boolean;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "cancel"): void;
  (e: "confirm"): void;
}>();
</script>

<template>
  <div
    class="fixed inset-0 z-50 flex items-center justify-center p-4"
    :style="{ background: 'var(--scrim-color)' }"
    role="dialog"
    aria-modal="true"
    data-testid="confirm-close-modal"
    @click.self="!props.busy && emit('cancel')"
  >
    <div class="studio-modal w-full max-w-[360px] p-5 flex flex-col gap-4">
      <div class="flex items-start gap-3">
        <div
          class="flex h-9 w-9 shrink-0 items-center justify-center rounded-[10px]"
          :style="{ background: 'var(--status-danger-soft)', color: 'var(--status-danger)' }"
        >
          <StudioIcon name="trash" :size="16" />
        </div>
        <div class="flex flex-col gap-1 min-w-0">
          <h2 class="text-[15px] font-semibold leading-snug m-0" :style="{ color: 'var(--ink-primary)' }">
            {{ t("Close this virtual display?") }}
          </h2>
          <div class="flex items-center gap-2 text-[12px]" :style="{ color: 'var(--ink-secondary)' }">
            <span class="truncate font-medium">{{ session.name }}</span>
            <span class="font-mono-metric opacity-80">{{ formatResolution(session.size) }}</span>
          </div>
          <p class="text-[12px] m-0 mt-1" :style="{ color: 'var(--ink-secondary)' }">
            {{ t("macOS will move any remaining windows to another display.") }}
          </p>
        </div>
      </div>

      <div class="flex items-center justify-end gap-2">
        <button
          type="button"
          class="btn-secondary btn-compact"
          :disabled="busy"
          data-testid="confirm-close-cancel"
          @click="emit('cancel')"
        >
          {{ t("Cancel") }}
        </button>
        <button
          type="button"
          class="btn-danger"
          :disabled="busy"
          data-testid="confirm-close-submit"
          @click="emit('confirm')"
        >
          {{ t("Close display") }}
        </button>
      </div>
    </div>
  </div>
</template>
