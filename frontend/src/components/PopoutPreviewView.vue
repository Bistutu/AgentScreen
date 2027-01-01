<script setup lang="ts">
import { computed, ref } from "vue";
import type { DisplaySession, StreamSettings } from "../types/studio.ts";
import type { StudioBridge } from "../lib/bridgeTypes.ts";
import { formatResolution } from "../lib/format.ts";
import DisplayCanvas from "./DisplayCanvas.vue";
import StudioIcon from "./StudioIcon.vue";

const props = defineProps<{
  session: DisplaySession | null;
  bridge: StudioBridge;
  frameSeq: number;
  settings: StreamSettings;
  paused: boolean;
  screenRecordingGranted: boolean;
  isDesktopChrome?: boolean;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "toggle-floating", floating: boolean): void;
  (e: "save-screenshot"): void;
  (e: "copy-screenshot"): void;
  (e: "update-settings", next: StreamSettings): void;
  (e: "toggle-pause"): void;
  (e: "focus-studio"): void;
  (e: "request-permission"): void;
  (e: "open-settings"): void;
  (e: "retry"): void;
}>();

const floating = ref(false);
const showSettings = ref(false);
const showShotMenu = ref(false);
const shutterTick = ref(0);
const rates: readonly (15 | 30 | 60)[] = [15, 30, 60];

const statusToneColor = computed(() => {
  if (!props.session?.online || !props.screenRecordingGranted) return "var(--status-warning)";
  if (props.paused) return "var(--ink-secondary)";
  return "var(--status-live)";
});

function togglePin(): void {
  floating.value = !floating.value;
  emit("toggle-floating", floating.value);
}

function triggerSave(): void {
  shutterTick.value += 1;
  showShotMenu.value = false;
  emit("save-screenshot");
}

function triggerCopy(): void {
  shutterTick.value += 1;
  showShotMenu.value = false;
  emit("copy-screenshot");
}
</script>

<template>
  <div
    class="flex h-full w-full flex-col select-none"
    :style="{ background: 'var(--preview-backdrop)' }"
    data-testid="popout-preview-view"
    @click="showSettings = false; showShotMenu = false"
  >
    <!-- 40px Top Bar -->
    <header
      class="drag-region relative z-30 flex h-[40px] shrink-0 items-center justify-between gap-2 pr-3"
      :style="{
        paddingLeft: isDesktopChrome ? '76px' : '12px',
        background: 'var(--surface-elevated)',
        borderBottom: '1px solid var(--border-hairline)',
      }"
    >
      <div class="no-drag flex min-w-0 items-center gap-2">
        <span
          class="h-1.5 w-1.5 shrink-0 rounded-full"
          :class="session?.online && !paused && screenRecordingGranted ? 'live-dot-pulse' : ''"
          :style="{ background: statusToneColor }"
        />
        <span v-if="session" class="font-mono-metric text-[12px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
          {{ formatResolution(session.size) }}
        </span>
        <span
          v-if="session?.online && !paused && screenRecordingGranted"
          class="font-mono-metric rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
          :style="{ background: 'var(--status-live-soft)', color: 'var(--status-live)' }"
        >
          {{ t("Live") }}
        </span>
        <span
          v-else-if="paused"
          class="font-mono-metric rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
          :style="{ background: 'var(--surface-subtle)', color: 'var(--ink-secondary)' }"
        >
          {{ t("Paused") }}
        </span>
      </div>

      <div class="no-drag flex shrink-0 items-center gap-1.5">
        <!-- Keep on top pin -->
        <button
          type="button"
          class="flex h-[24px] w-[26px] items-center justify-center rounded-[6px] transition-all"
          :style="
            floating
              ? { background: 'var(--accent-fill)', color: 'var(--ink-on-accent)', border: '1px solid var(--accent-fill)' }
              : { color: 'var(--ink-primary)', border: '1px solid var(--border-hairline)' }
          "
          :title="t('Keep on top')"
          :aria-label="t('Keep on top')"
          data-testid="popout-pin-btn"
          @click.stop="togglePin"
        >
          <StudioIcon :name="floating ? 'pinFill' : 'pin'" :size="11" />
        </button>

        <!-- Screenshot -->
        <div class="relative">
          <button
            type="button"
            class="flex h-[24px] w-[26px] items-center justify-center rounded-[6px] transition-colors hover:bg-[var(--surface-subtle)] disabled:opacity-40"
            :style="{ color: 'var(--ink-primary)', border: '1px solid var(--border-hairline)' }"
            :disabled="!session?.online"
            :title="t('Screenshot')"
            :aria-label="t('Screenshot')"
            @click.stop="showSettings = false; showShotMenu = !showShotMenu"
          >
            <StudioIcon name="camera" :size="11" />
          </button>
          <Transition name="popover">
            <div
              v-if="showShotMenu"
              class="studio-popover absolute right-0 top-[30px] z-40 min-w-[170px] p-1 flex flex-col gap-0.5"
              @click.stop
            >
              <button
                type="button"
                class="flex items-center gap-2 rounded-[6px] px-2 py-1.5 text-[12px] hover:bg-[var(--surface-subtle)]"
                :style="{ color: 'var(--ink-primary)' }"
                @click="triggerSave"
              >
                <StudioIcon name="download" :size="11" />
                <span>{{ t("Save screenshot…") }}</span>
              </button>
              <button
                type="button"
                class="flex items-center gap-2 rounded-[6px] px-2 py-1.5 text-[12px] hover:bg-[var(--surface-subtle)]"
                :style="{ color: 'var(--ink-primary)' }"
                @click="triggerCopy"
              >
                <StudioIcon name="clipboard" :size="11" />
                <span>{{ t("Copy screenshot") }}</span>
              </button>
            </div>
          </Transition>
        </div>

        <!-- Stream Settings -->
        <div class="relative">
          <button
            type="button"
            class="flex h-[24px] items-center gap-1 rounded-[6px] px-2 transition-colors hover:bg-[var(--surface-subtle)]"
            :style="{
              color: 'var(--ink-primary)',
              border: `1px solid ${showSettings ? 'var(--border-strong)' : 'var(--border-hairline)'}`,
              background: showSettings ? 'var(--surface-subtle)' : 'transparent',
            }"
            :title="t('Stream settings')"
            :aria-label="t('Stream settings')"
            data-testid="popout-settings-btn"
            @click.stop="showShotMenu = false; showSettings = !showSettings"
          >
            <StudioIcon name="sliders" :size="11" />
            <span class="font-mono-metric text-[10.5px] font-medium">{{ settings.fps }} FPS</span>
          </button>

          <Transition name="popover">
            <div
              v-if="showSettings"
              class="studio-popover absolute right-0 top-[30px] z-40 w-[220px] p-3.5 flex flex-col gap-3"
              @click.stop
            >
              <div class="flex flex-col gap-1.5">
                <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-secondary)' }">
                  {{ t("Frame rate") }}
                </span>
                <div
                  class="grid grid-cols-3 gap-0.5 rounded-[8px] p-[2.5px]"
                  :style="{ background: 'var(--surface-subtle)' }"
                >
                  <button
                    v-for="rate in rates"
                    :key="rate"
                    type="button"
                    class="font-mono-metric rounded-[6px] py-[5px] text-[10.5px] font-medium"
                    :style="
                      settings.fps === rate
                        ? { background: 'var(--surface-elevated)', color: 'var(--ink-primary)' }
                        : { color: 'var(--ink-secondary)' }
                    "
                    @click="emit('update-settings', { ...settings, fps: rate })"
                  >
                    {{ rate }}
                  </button>
                </div>
              </div>

              <div class="flex items-center justify-between">
                <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
                  {{ t("Native resolution") }}
                </span>
                <button
                  type="button"
                  role="switch"
                  class="studio-switch"
                  :aria-checked="settings.nativeSize"
                  @click="emit('update-settings', { ...settings, nativeSize: !settings.nativeSize })"
                >
                  <span class="studio-switch-thumb" />
                </button>
              </div>

              <div class="flex items-center justify-between">
                <span class="text-[11.5px] font-medium" :style="{ color: 'var(--ink-primary)' }">
                  {{ t("Show cursor") }}
                </span>
                <button
                  type="button"
                  role="switch"
                  class="studio-switch"
                  :aria-checked="settings.showsCursor"
                  @click="emit('update-settings', { ...settings, showsCursor: !settings.showsCursor })"
                >
                  <span class="studio-switch-thumb" />
                </button>
              </div>

              <div class="h-px w-full" :style="{ background: 'var(--border-hairline)' }" />

              <button type="button" class="btn-secondary btn-compact w-full" @click="emit('toggle-pause')">
                <StudioIcon :name="paused ? 'play' : 'pause'" :size="11" />
                <span>{{ t(paused ? "Resume" : "Pause") }}</span>
              </button>
            </div>
          </Transition>
        </div>

        <!-- Show in Studio -->
        <button
          type="button"
          class="flex h-[24px] w-[26px] items-center justify-center rounded-[6px] transition-colors hover:bg-[var(--surface-subtle)]"
          :style="{ color: 'var(--ink-primary)', border: '1px solid var(--border-hairline)' }"
          :title="t('Show in Studio')"
          :aria-label="t('Show in Studio')"
          data-testid="popout-focus-studio-btn"
          @click.stop="emit('focus-studio')"
        >
          <StudioIcon name="popin" :size="11" />
        </button>
      </div>
    </header>

    <!-- Live Stream Stage -->
    <div class="relative min-h-0 flex-1">
      <DisplayCanvas
        v-if="session"
        :session="session"
        :bridge="bridge"
        :frame-seq="frameSeq"
        :paused="paused"
        :shows-cursor="settings.showsCursor"
        :screen-recording-granted="screenRecordingGranted"
        :shutter-tick="shutterTick"
        :t="t"
        @request-permission="emit('request-permission')"
        @open-settings="emit('open-settings')"
        @retry="emit('retry')"
        @resume="emit('toggle-pause')"
      />
      <div
        v-else
        class="flex h-full w-full items-center justify-center text-[13px]"
        :style="{ color: 'var(--hud-ink-secondary)' }"
      >
        {{ t("This display is offline") }}
      </div>
    </div>
  </div>
</template>
