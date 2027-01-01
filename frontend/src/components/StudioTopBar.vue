<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import type {
  ConnectionError,
  DisplayDoctor,
  DisplaySession,
  LayoutMode,
  MovableWindow,
  StreamSettings,
} from "../types/studio.ts";
import { MAXIMUM_DISPLAYS, formatResolution } from "../lib/format.ts";
import AgentScreenMark from "./AgentScreenMark.vue";
import StudioIcon from "./StudioIcon.vue";
import StreamSettingsPopover from "./StreamSettingsPopover.vue";
import MoveWindowPopover from "./MoveWindowPopover.vue";

const props = defineProps<{
  sessions: DisplaySession[];
  selected: DisplaySession | null;
  doctor: DisplayDoctor | null;
  layoutMode: LayoutMode;
  showSidebar: boolean;
  canCreate: boolean;
  isMock: boolean;
  savingScreenshot: boolean;
  popoutOpen: boolean;
  streamSettings: StreamSettings;
  selectedPaused: boolean;
  showStreamPopover: boolean;
  showMovePopover: boolean;
  movableWindows: MovableWindow[];
  loadingWindows: boolean;
  movingWindow: boolean;
  accessibilityGranted: boolean;
  daemonAccessibilityMismatch: boolean;
  connectionError: ConnectionError | null;
  isDesktopChrome?: boolean;
  t: (key: string, params?: Record<string, string | number> | readonly (string | number)[]) => string;
}>();

const emit = defineEmits<{
  (e: "toggle-sidebar"): void;
  (e: "select-session", id: string): void;
  (e: "set-layout", mode: LayoutMode): void;
  (e: "save-screenshot"): void;
  (e: "copy-screenshot"): void;
  (e: "toggle-move-popover"): void;
  (e: "open-popout"): void;
  (e: "toggle-stream-popover"): void;
  (e: "open-settings"): void;
  (e: "open-create"): void;
  (e: "reconnect"): void;
  (e: "update-stream-settings", next: StreamSettings): void;
  (e: "toggle-pause"): void;
  (e: "renew", seconds: number): void;
  (e: "copy-id"): void;
  (e: "copy-screenshot-cmd"): void;
  (e: "copy-move-cmd"): void;
  (e: "close-display"): void;
  (e: "refresh-windows"): void;
  (e: "move-window", win: MovableWindow): void;
  (e: "request-accessibility"): void;
  (e: "open-accessibility-settings"): void;
  (e: "restart-service"): void;
  (e: "dismiss-popovers"): void;
}>();

const showSwitcherMenu = ref(false);
const showScreenshotMenu = ref(false);

const newHelp = computed(() =>
  props.sessions.length >= MAXIMUM_DISPLAYS
    ? props.t("Maximum %@ virtual displays reached. Close a display first.", [String(MAXIMUM_DISPLAYS)])
    : props.t("New display")
);

function toggleSwitcher(): void {
  showScreenshotMenu.value = false;
  showSwitcherMenu.value = !showSwitcherMenu.value;
}

function toggleScreenshotMenu(): void {
  showSwitcherMenu.value = false;
  showScreenshotMenu.value = !showScreenshotMenu.value;
}

function closeMenus(): void {
  showSwitcherMenu.value = false;
  showScreenshotMenu.value = false;
}

function handleWindowClick(): void {
  closeMenus();
}

function handleWindowKeyDown(evt: KeyboardEvent): void {
  if (evt.key === "Escape") {
    closeMenus();
  }
}

onMounted(() => {
  if (typeof window !== "undefined") {
    window.addEventListener("click", handleWindowClick);
    window.addEventListener("keydown", handleWindowKeyDown);
  }
});

onBeforeUnmount(() => {
  if (typeof window !== "undefined") {
    window.removeEventListener("click", handleWindowClick);
    window.removeEventListener("keydown", handleWindowKeyDown);
  }
});
</script>

<template>
  <header
    class="drag-region relative z-30 flex h-[46px] shrink-0 items-center justify-between gap-2 pr-3.5 select-none"
    :style="{
      paddingLeft: isDesktopChrome ? '78px' : '14px',
      background: 'var(--surface-elevated)',
      borderBottom: '1px solid var(--border-hairline)',
    }"
    data-testid="studio-top-bar"
    @click="closeMenus"
  >
    <!-- Leading Section -->
    <div class="no-drag flex min-w-0 items-center gap-2">
      <template v-if="sessions.length > 0">
        <button
          v-if="sessions.length >= 2 && layoutMode === 'stage'"
          type="button"
          class="btn-toolbar"
          :data-highlighted="showSidebar"
          :title="t(showSidebar ? 'Hide sidebar' : 'Show sidebar')"
          :aria-label="t(showSidebar ? 'Hide sidebar' : 'Show sidebar')"
          data-testid="toggle-sidebar-btn"
          @click.stop="emit('toggle-sidebar')"
        >
          <StudioIcon name="sidebar" :size="13" />
        </button>

        <template v-if="layoutMode === 'stage' && selected">
          <!-- Display Switcher for 2+ displays -->
          <div v-if="sessions.length >= 2" class="relative">
            <button
              type="button"
              class="flex h-[26px] items-center gap-1.5 rounded-[6px] px-2 transition-colors hover:bg-[var(--surface-subtle)]"
              :style="{
                background: 'var(--surface-stage)',
                border: '1px solid var(--border-hairline)',
              }"
              data-testid="display-switcher-btn"
              @click.stop="toggleSwitcher"
            >
              <span
                class="h-1.5 w-1.5 shrink-0 rounded-full"
                :style="{ background: selected.online ? 'var(--status-live)' : 'var(--status-warning)' }"
              />
              <span class="max-w-[160px] truncate text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
                {{ selected.name }}
              </span>
              <StudioIcon name="chevronUpDown" :size="10" :style="{ color: 'var(--ink-secondary)' }" />
            </button>

            <Transition name="popover">
              <div
                v-if="showSwitcherMenu"
                class="studio-popover absolute left-0 top-[32px] z-40 min-w-[210px] p-1 flex flex-col gap-0.5"
                @click.stop
              >
                <button
                  v-for="item in sessions"
                  :key="item.id"
                  type="button"
                  class="flex items-center justify-between gap-3 rounded-[6px] px-2 py-1.5 text-left text-[12px] hover:bg-[var(--surface-subtle)]"
                  :style="{ color: 'var(--ink-primary)' }"
                  @click="emit('select-session', item.id); showSwitcherMenu = false"
                >
                  <span class="flex items-center gap-1.5 truncate">
                    <span
                      class="h-1.5 w-1.5 rounded-full shrink-0"
                      :style="{ background: item.online ? 'var(--status-live)' : 'var(--status-warning)' }"
                    />
                    <span class="truncate font-medium">{{ item.name }}</span>
                    <span class="font-mono-metric text-[10.5px]" :style="{ color: 'var(--ink-secondary)' }">
                      ({{ formatResolution(item.size) }})
                    </span>
                  </span>
                  <StudioIcon v-if="item.id === selected.id" name="check" :size="11" :style="{ color: 'var(--accent-ink)' }" />
                </button>
              </div>
            </Transition>
          </div>

          <!-- Single display title -->
          <div v-else class="flex min-w-0 items-center gap-1.5">
            <span
              class="h-1.5 w-1.5 shrink-0 rounded-full"
              :class="selected.online ? 'live-dot-pulse' : ''"
              :style="{ background: selected.online ? 'var(--status-live)' : 'var(--status-warning)' }"
            />
            <span class="truncate text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
              {{ selected.name }}
            </span>
          </div>

          <span
            class="font-mono-metric shrink-0 text-[12px] font-medium"
            :style="{ color: 'var(--ink-secondary)' }"
          >
            {{ formatResolution(selected.size) }}
          </span>

          <span
            v-if="selected.hiDPI"
            class="font-mono-metric shrink-0 rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
            :style="{ background: 'var(--accent-soft)', color: 'var(--accent-ink)' }"
          >
            {{ t("HiDPI") }}
          </span>

          <span
            v-if="!selected.online"
            class="font-mono-metric shrink-0 rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium"
            :style="{ background: 'var(--status-warning-soft)', color: 'var(--status-warning)' }"
          >
            {{ t("Offline") }}
          </span>
        </template>

        <template v-else>
          <AgentScreenMark :size="22" />
          <span class="truncate text-[13px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
            {{ t("%@ virtual displays", [String(sessions.length)]) }}
          </span>
        </template>
      </template>

      <template v-else>
        <AgentScreenMark :size="24" />
        <span class="text-[14px] font-semibold" :style="{ color: 'var(--ink-primary)' }">
          AgentScreen
        </span>
      </template>

      <button
        v-if="isMock"
        type="button"
        class="font-mono-metric shrink-0 rounded-[6px] px-[7px] py-[2px] text-[10.5px] font-medium transition-opacity hover:opacity-80"
        :style="{ background: 'var(--accent-soft)', color: 'var(--accent-ink)' }"
        data-testid="simulated-chip"
        @click.stop="emit('open-settings')"
      >
        {{ t("Simulated") }}
      </button>

      <button
        v-if="connectionError && sessions.length > 0"
        type="button"
        class="inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-[3px] text-[11px] font-medium"
        :style="{ background: 'var(--status-warning-soft)', color: 'var(--status-warning)' }"
        :title="connectionError.message"
        @click.stop="emit('reconnect')"
      >
        <StudioIcon name="warning" :size="10" />
        <span>{{ t("Reconnect") }}</span>
      </button>
    </div>

    <!-- Center Stage | Wall Switcher -->
    <div
      v-if="sessions.length >= 2"
      class="no-drag flex shrink-0 items-center gap-0.5 rounded-full p-[2.5px]"
      :style="{
        background: 'var(--surface-subtle)',
        border: '1px solid var(--border-hairline)',
      }"
      data-testid="layout-mode-switcher"
    >
      <button
        type="button"
        class="flex h-[22px] items-center gap-[5px] rounded-full px-2.5 text-[11.5px] font-medium transition-all"
        :style="
          layoutMode === 'stage'
            ? {
                background: 'var(--surface-elevated)',
                color: 'var(--ink-primary)',
                boxShadow: '0 1px 2px var(--shadow-color)',
              }
            : { color: 'var(--ink-secondary)' }
        "
        data-testid="layout-stage-btn"
        @click.stop="emit('set-layout', 'stage')"
      >
        <StudioIcon name="stage" :size="11" />
        <span>{{ t("Stage") }}</span>
      </button>
      <button
        type="button"
        class="flex h-[22px] items-center gap-[5px] rounded-full px-2.5 text-[11.5px] font-medium transition-all"
        :style="
          layoutMode === 'wall'
            ? {
                background: 'var(--surface-elevated)',
                color: 'var(--ink-primary)',
                boxShadow: '0 1px 2px var(--shadow-color)',
              }
            : { color: 'var(--ink-secondary)' }
        "
        data-testid="layout-wall-btn"
        @click.stop="emit('set-layout', 'wall')"
      >
        <StudioIcon name="wall" :size="11" />
        <span>{{ t("Wall") }}</span>
      </button>
    </div>

    <!-- Trailing Actions -->
    <div class="no-drag flex shrink-0 items-center gap-1.5">
      <template v-if="layoutMode === 'stage' && selected">
        <!-- Screenshot Dropdown -->
        <div class="relative">
          <button
            type="button"
            class="btn-toolbar"
            :disabled="!selected.online || savingScreenshot"
            :title="t('Screenshot')"
            :aria-label="t('Screenshot')"
            data-testid="toolbar-screenshot-btn"
            @click.stop="toggleScreenshotMenu"
          >
            <StudioIcon name="camera" :size="13" />
          </button>
          <Transition name="popover">
            <div
              v-if="showScreenshotMenu"
              class="studio-popover absolute right-0 top-[32px] z-40 min-w-[180px] p-1 flex flex-col gap-0.5"
              @click.stop
            >
              <button
                type="button"
                class="flex items-center gap-2 rounded-[6px] px-2 py-1.5 text-[12px] font-medium hover:bg-[var(--surface-subtle)]"
                :style="{ color: 'var(--ink-primary)' }"
                data-testid="screenshot-save-item"
                @click="emit('save-screenshot'); showScreenshotMenu = false"
              >
                <StudioIcon name="download" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
                <span>{{ t("Save screenshot…") }}</span>
              </button>
              <button
                type="button"
                class="flex items-center gap-2 rounded-[6px] px-2 py-1.5 text-[12px] font-medium hover:bg-[var(--surface-subtle)]"
                :style="{ color: 'var(--ink-primary)' }"
                data-testid="screenshot-copy-item"
                @click="emit('copy-screenshot'); showScreenshotMenu = false"
              >
                <StudioIcon name="clipboard" :size="12" :style="{ color: 'var(--ink-secondary)' }" />
                <span>{{ t("Copy screenshot") }}</span>
              </button>
            </div>
          </Transition>
        </div>

        <!-- Move Window Popover -->
        <div class="relative">
          <button
            type="button"
            class="btn-toolbar"
            :data-highlighted="showMovePopover"
            :disabled="!selected.online"
            :title="t('Move window here…')"
            :aria-label="t('Move window here…')"
            data-testid="toolbar-move-btn"
            @click.stop="closeMenus(); emit('toggle-move-popover')"
          >
            <StudioIcon name="moveWindow" :size="13" />
          </button>
          <Transition name="popover">
            <div v-if="showMovePopover" class="absolute right-0 top-[32px] z-40">
              <MoveWindowPopover
                :session="selected"
                :windows="movableWindows"
                :loading="loadingWindows"
                :moving="movingWindow"
                :accessibility-granted="accessibilityGranted"
                :daemon-accessibility-mismatch="daemonAccessibilityMismatch"
                :sessions-count="sessions.length"
                :t="t"
                @refresh="emit('refresh-windows')"
                @move="emit('move-window', $event)"
                @request-accessibility="emit('request-accessibility')"
                @open-accessibility-settings="emit('open-accessibility-settings')"
                @restart-service="emit('restart-service')"
                @copy-move-cmd="emit('copy-move-cmd')"
              />
            </div>
          </Transition>
        </div>

        <!-- Pop Out -->
        <button
          type="button"
          class="btn-toolbar"
          :data-highlighted="popoutOpen"
          :data-accent="popoutOpen"
          :disabled="!selected.online"
          :title="t('Pop out window')"
          :aria-label="t('Pop out window')"
          data-testid="toolbar-popout-btn"
          @click.stop="closeMenus(); emit('open-popout')"
        >
          <StudioIcon name="popout" :size="13" />
        </button>

        <!-- Stream Settings Popover -->
        <div class="relative">
          <button
            type="button"
            class="btn-toolbar"
            :data-highlighted="showStreamPopover"
            :title="t('Stream settings')"
            :aria-label="t('Stream settings')"
            data-testid="toolbar-stream-btn"
            @click.stop="closeMenus(); emit('toggle-stream-popover')"
          >
            <StudioIcon name="sliders" :size="13" />
          </button>
          <Transition name="popover">
            <div v-if="showStreamPopover" class="absolute right-0 top-[32px] z-40">
              <StreamSettingsPopover
                :session="selected"
                :settings="streamSettings"
                :paused="selectedPaused"
                :t="t"
                @update-settings="emit('update-stream-settings', $event)"
                @toggle-pause="emit('toggle-pause')"
                @renew="emit('renew', $event)"
                @copy-id="emit('copy-id')"
                @copy-screenshot-cmd="emit('copy-screenshot-cmd')"
                @copy-move-cmd="emit('copy-move-cmd')"
                @close-display="emit('close-display')"
                @dismiss="emit('dismiss-popovers')"
              />
            </div>
          </Transition>
        </div>
      </template>

      <!-- Permissions & Settings -->
      <button
        type="button"
        class="btn-toolbar"
        :title="t('Permissions & Settings')"
        :aria-label="t('Permissions & Settings')"
        data-testid="toolbar-settings-btn"
        @click.stop="closeMenus(); emit('open-settings')"
      >
        <StudioIcon name="gear" :size="13" />
      </button>

      <!-- + New -->
      <button
        type="button"
        class="btn-primary btn-compact"
        :disabled="!canCreate"
        :title="newHelp"
        :aria-label="t('New display')"
        data-testid="toolbar-new-btn"
        @click.stop="closeMenus(); emit('open-create')"
      >
        <StudioIcon name="plus" :size="11" :stroke-width="2.2" />
        <span>{{ t("New") }}</span>
      </button>
    </div>
  </header>
</template>
