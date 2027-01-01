<script setup lang="ts">
import { computed, markRaw, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import type {
  Appearance,
  CreateDisplayRequest,
  DisplaySession,
  Language,
  LayoutMode,
  MovableWindow,
  PixelSize,
  StreamSettings,
  StudioState,
  ToastNotice,
} from "./types/studio.ts";
import { createStudioBridge, type StudioBridge } from "./lib/bridge.ts";
import { frameBus } from "./lib/frameBus.ts";
import {
  MAXIMUM_DISPLAYS,
  nextSelectedSessionId,
} from "./lib/format.ts";
import { resolveLanguage, translate } from "./lib/i18n.ts";
import { isEditableElement, resolveStudioShortcut } from "./lib/shortcuts.ts";

import AgentScreenMark from "./components/AgentScreenMark.vue";
import StudioTopBar from "./components/StudioTopBar.vue";
import DisplaySidebar from "./components/DisplaySidebar.vue";
import LiveStageView from "./components/LiveStageView.vue";
import DisplayWallView from "./components/DisplayWallView.vue";
import StudioEmptyState from "./components/StudioEmptyState.vue";
import CreateDisplayModal from "./components/CreateDisplayModal.vue";
import PermissionsModal from "./components/PermissionsModal.vue";
import ConfirmCloseModal from "./components/ConfirmCloseModal.vue";
import PopoutPreviewView from "./components/PopoutPreviewView.vue";
import StudioIcon from "./components/StudioIcon.vue";

// URL mode detection for pop-out preview windows
const urlParams =
  typeof window !== "undefined" ? new URLSearchParams(window.location.search) : new URLSearchParams();
const isPopoutMode = urlParams.get("mode") === "popout";
const popoutSessionId = urlParams.get("sessionId") ?? "";

const bridge = shallowRef<StudioBridge | null>(null);
const state = shallowRef<StudioState | null>(null);
const loadError = ref<string | null>(null);

const selectedSessionId = ref<string | null>(null);
const layoutMode = ref<LayoutMode>("stage");
const showSidebar = ref(true);

const showCreateModal = ref(false);
const showPermissionsModal = ref(false);
const pendingCloseSession = ref<DisplaySession | null>(null);
const showStreamPopover = ref(false);
const showMovePopover = ref(false);
const actionError = ref<string | null>(null);

const creating = ref(false);
const closing = ref(false);
const savingIds = shallowRef<Set<string>>(new Set());
const movableWindows = shallowRef<MovableWindow[]>([]);
const loadingWindows = ref(false);
const movingWindow = ref(false);

const shutterTick = ref(0);
type ToastParam = string | number | { key: string };
interface ToastPayload {
  id: number;
  key: string;
  params?: readonly ToastParam[];
  icon: ToastNotice["icon"];
  isWarning: boolean;
}
const toastPayload = ref<ToastPayload | null>(null);
const toast = computed<ToastNotice | null>(() => {
  const payload = toastPayload.value;
  if (!payload) return null;
  const resolvedParams = payload.params?.map((p) =>
    typeof p === "object" && p !== null && "key" in p ? t(p.key) : p
  );
  return {
    id: payload.id,
    text: t(payload.key, resolvedParams),
    icon: payload.icon,
    isWarning: payload.isWarning,
  };
});
const nowMs = ref(Date.now());
const systemPrefersDark = ref(
  typeof window !== "undefined" && window.matchMedia
    ? window.matchMedia("(prefers-color-scheme: dark)").matches
    : false
);

let toastSeq = 0;
let toastTimer: ReturnType<typeof setTimeout> | null = null;
let clockTimer: ReturnType<typeof setInterval> | null = null;
let unsubState: (() => void) | null = null;
let unsubFrame: (() => void) | null = null;
let mediaQuery: MediaQueryList | null = null;
let unmounted = false;
let suppressViewSync = false;
let lastServerSelected: string | undefined;
let lastServerLayout: LayoutMode | undefined;
let lastServerSidebar: boolean | undefined;

const appearance = computed<Appearance>(() => state.value?.appearance ?? "system");
const languagePref = computed<Language>(() => state.value?.language ?? "system");
const resolvedLang = computed(() => resolveLanguage(languagePref.value));

function t(
  key: string,
  params?: Record<string, string | number> | readonly (string | number)[]
): string {
  return translate(key, resolvedLang.value, params);
}

const sessions = computed(() => state.value?.sessions ?? []);
const selectedSession = computed<DisplaySession | null>(() => {
  if (isPopoutMode && popoutSessionId) {
    return sessions.value.find((s) => s.id === popoutSessionId) ?? null;
  }
  if (!selectedSessionId.value) return sessions.value[0] ?? null;
  return sessions.value.find((s) => s.id === selectedSessionId.value) ?? null;
});

const pausedSet = computed(() => new Set(state.value?.pausedSessionIds ?? []));
const popoutSet = computed(() => new Set(state.value?.popoutSessionIds ?? []));

const isSelectedPaused = computed(() =>
  selectedSession.value ? pausedSet.value.has(selectedSession.value.id) : false
);

const isDesktopChrome = computed(() => bridge.value?.mode === "mygo");

const canCreate = computed(() => {
  if (!state.value || !state.value.connected) return false;
  return sessions.value.length < MAXIMUM_DISPLAYS;
});

const streamSettings = computed<StreamSettings>(
  () =>
    state.value?.streamSettings ?? {
      fps: 30,
      nativeSize: false,
      showsCursor: true,
      paused: false,
    }
);

const isMock = computed(() => state.value?.doctor?.backend === "mock" || bridge.value?.mode === "mock");

function applyTheme(): void {
  if (typeof document === "undefined") return;
  const resolved =
    appearance.value === "light" || appearance.value === "dark"
      ? appearance.value
      : systemPrefersDark.value
        ? "dark"
        : "light";
  document.documentElement.dataset.theme = resolved;
}

function applyLang(): void {
  if (typeof document === "undefined") return;
  document.documentElement.lang = resolvedLang.value;
}

watch([appearance, systemPrefersDark], applyTheme, { immediate: true });
watch(resolvedLang, applyLang, { immediate: true });

function showToast(
  key: string,
  icon: ToastNotice["icon"] = "check",
  params?: readonly ToastParam[],
  isWarning = false
): void {
  if (toastTimer) clearTimeout(toastTimer);
  const id = ++toastSeq;
  toastPayload.value = { id, key, params, icon, isWarning };
  toastTimer = setTimeout(() => {
    if (toastPayload.value?.id === id) toastPayload.value = null;
  }, 2600);
}

const hasExpiringSession = computed(() =>
  sessions.value.some((s) => Boolean(s.expiresAt))
);

const shouldRunClock = computed(() => !isPopoutMode && hasExpiringSession.value);

function syncClockTimer(): void {
  if (shouldRunClock.value) {
    if (!clockTimer) {
      nowMs.value = Date.now();
      clockTimer = setInterval(() => {
        nowMs.value = Date.now();
      }, 1000);
    }
  } else if (clockTimer) {
    clearInterval(clockTimer);
    clockTimer = null;
  }
}

watch(shouldRunClock, syncClockTimer, { immediate: true });

function applyState(next: StudioState, preferredSessionId?: string | null): void {
  state.value = next;
  if (next.frameSeqs) {
    frameBus.seed(next.frameSeqs);
  }
  if (!isPopoutMode) {
    let changedByServer = false;
    let nextSelected = selectedSessionId.value;
    let nextLayout = layoutMode.value;
    let nextSidebar = showSidebar.value;

    // Sync view fields from Contract C StudioState when updated by Go (Tray Focus / Popout Show in Studio)
    if (
      !preferredSessionId &&
      typeof next.selectedSessionId === "string" &&
      next.selectedSessionId !== lastServerSelected
    ) {
      lastServerSelected = next.selectedSessionId;
      if (next.selectedSessionId && next.sessions.some((s) => s.id === next.selectedSessionId)) {
        nextSelected = next.selectedSessionId;
        changedByServer = true;
      }
    }
    if (
      (next.layoutMode === "stage" || next.layoutMode === "wall") &&
      next.layoutMode !== lastServerLayout
    ) {
      lastServerLayout = next.layoutMode;
      nextLayout = next.layoutMode;
      changedByServer = true;
    }
    if (typeof next.sidebarOpen === "boolean" && next.sidebarOpen !== lastServerSidebar) {
      lastServerSidebar = next.sidebarOpen;
      nextSidebar = next.sidebarOpen;
      changedByServer = true;
    }

    const resolvedSelected = nextSelectedSessionId(
      nextSelected,
      next.sessions,
      preferredSessionId
    );
    if (next.sessions.length < 2 && nextLayout === "wall") {
      nextLayout = "stage";
    }

    if (changedByServer) {
      suppressViewSync = true;
      selectedSessionId.value = resolvedSelected;
      layoutMode.value = nextLayout;
      showSidebar.value = nextSidebar;
      queueMicrotask(() => {
        suppressViewSync = false;
      });
    } else {
      selectedSessionId.value = resolvedSelected;
      if (nextLayout !== layoutMode.value) {
        layoutMode.value = nextLayout;
      }
    }
  }
}

function syncActiveView(): void {
  if (!bridge.value || isPopoutMode || suppressViewSync) return;
  lastServerSelected = selectedSessionId.value ?? "";
  lastServerLayout = layoutMode.value;
  lastServerSidebar = showSidebar.value;
  void bridge.value.setActiveView(
    layoutMode.value,
    selectedSessionId.value ?? "",
    showSidebar.value
  ).catch(() => {});
}

watch([layoutMode, selectedSessionId, showSidebar], syncActiveView);

async function runAction(fn: () => Promise<void>): Promise<void> {
  try {
    await fn();
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  }
}

function dismissPopovers(): void {
  showStreamPopover.value = false;
  showMovePopover.value = false;
}

async function handleReconnect(): Promise<void> {
  if (!bridge.value) return;
  loadError.value = null;
  try {
    const next = await bridge.value.reconnect();
    applyState(next);
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : String(err);
  }
}

async function handleRefreshOrThrow(): Promise<void> {
  if (!bridge.value) return;
  const next = await bridge.value.refresh(true, true);
  applyState(next);
}

async function handleRefresh(): Promise<void> {
  await runAction(handleRefreshOrThrow);
}

async function handleQuickCreate(size: PixelSize): Promise<void> {
  if (!bridge.value || creating.value || !canCreate.value) return;
  creating.value = true;
  try {
    const created = await bridge.value.createDisplay({
      name: "",
      width: size.width,
      height: size.height,
      persist: true,
      hiDPI: false,
    });
    const next = await bridge.value.getState();
    applyState(next, created.id);
    showToast("Created %@", "check", [created.name]);
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  } finally {
    creating.value = false;
  }
}

async function handleCreateSubmit(req: CreateDisplayRequest): Promise<void> {
  if (!bridge.value || creating.value) return;
  creating.value = true;
  try {
    const created = await bridge.value.createDisplay(req);
    const next = await bridge.value.getState();
    applyState(next, created.id);
    showCreateModal.value = false;
    layoutMode.value = "stage";
    showToast("Created %@", "check", [created.name]);
  } finally {
    creating.value = false;
  }
}

async function handleConfirmClose(): Promise<void> {
  const target = pendingCloseSession.value;
  if (!bridge.value || !target || closing.value) return;
  closing.value = true;
  try {
    const next = await bridge.value.closeDisplay(target.id);
    applyState(next);
    pendingCloseSession.value = null;
    showToast("Closed %@", "check", [target.name]);
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  } finally {
    closing.value = false;
  }
}

async function handleRecreate(session: DisplaySession): Promise<void> {
  if (!bridge.value || creating.value) return;
  creating.value = true;
  await runAction(async () => {
    try {
      const recreated = await bridge.value!.recreateDisplay(session.id);
      const next = await bridge.value!.getState();
      applyState(next, recreated.id);
      showToast("Recreated %@", "check", [recreated.name]);
    } finally {
      creating.value = false;
    }
  });
}

async function handleRenew(session: DisplaySession, addSeconds: number): Promise<void> {
  if (!bridge.value) return;
  await runAction(async () => {
    await bridge.value!.renewDisplay(session.id, addSeconds);
    const next = await bridge.value!.getState();
    applyState(next);
    showToast("Extended lease %@", "check", [session.name]);
  });
}

async function handleUpdateStreamSettings(settings: StreamSettings): Promise<void> {
  if (!bridge.value) return;
  await runAction(async () => {
    const next = await bridge.value!.setStreamSettings(settings);
    applyState(next);
  });
}

async function handleTogglePause(session: DisplaySession): Promise<void> {
  if (!bridge.value) return;
  const nextPaused = !pausedSet.value.has(session.id);
  await runAction(async () => {
    const next = await bridge.value!.setPaused(session.id, nextPaused);
    applyState(next);
    showToast(nextPaused ? "Live view paused" : "Live view resumed", "info");
  });
}

async function handleSaveScreenshot(session: DisplaySession): Promise<void> {
  if (!bridge.value || !session.online || savingIds.value.has(session.id)) return;
  shutterTick.value += 1;
  savingIds.value = new Set([...savingIds.value, session.id]);
  try {
    const result = await bridge.value.saveScreenshot(session.id);
    if (!result.cancelled) {
      const label = result.filename ?? result.savedPath?.split("/").pop() ?? "screenshot.png";
      showToast("Saved %@", "camera", [label]);
    }
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  } finally {
    const next = new Set(savingIds.value);
    next.delete(session.id);
    savingIds.value = next;
  }
}

async function handleCopyScreenshot(session: DisplaySession): Promise<void> {
  if (!bridge.value || !session.online || savingIds.value.has(session.id)) return;
  shutterTick.value += 1;
  savingIds.value = new Set([...savingIds.value, session.id]);
  try {
    await bridge.value.copyScreenshot(session.id);
    showToast("Screenshot copied", "copy");
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  } finally {
    const next = new Set(savingIds.value);
    next.delete(session.id);
    savingIds.value = next;
  }
}

async function handleCopyText(
  text: string,
  toastKey: string,
  toastParams?: readonly ToastParam[]
): Promise<void> {
  if (!bridge.value) return;
  await bridge.value.copyText(text).catch(() => {});
  showToast(toastKey, "copy", toastParams);
}

function handleCopySessionId(session: DisplaySession): void {
  void handleCopyText(session.id, "Session ID copied");
}

function handleCopyScreenshotCmd(session: DisplaySession): void {
  void handleCopyText(
    `agentscreen screenshot ${session.id} --output screenshot.png`,
    "Copied %@",
    [{ key: "screenshot command" }]
  );
}

function handleCopyMoveCmd(session: DisplaySession): void {
  void handleCopyText(
    `agentscreen move ${session.id} --pid <PID>`,
    "Copied %@",
    [{ key: "move command" }]
  );
}

async function handleRefreshWindows(): Promise<void> {
  if (!bridge.value || !selectedSession.value) return;
  loadingWindows.value = true;
  try {
    movableWindows.value = await bridge.value.listMovableWindows(selectedSession.value.id);
  } catch {
    movableWindows.value = [];
  } finally {
    loadingWindows.value = false;
  }
}

async function handleMoveWindow(win: MovableWindow): Promise<void> {
  if (!bridge.value || !selectedSession.value || movingWindow.value) return;
  movingWindow.value = true;
  const target = selectedSession.value;
  try {
    const next = await bridge.value.moveWindow(win.id, win.pid, target.id);
    applyState(next);
    showToast("Moved %@ to %@", "check", [win.appName, target.name]);
    await handleRefreshWindows();
  } catch (err) {
    actionError.value = err instanceof Error ? err.message : String(err);
  } finally {
    movingWindow.value = false;
  }
}

async function handleOpenPopout(session: DisplaySession): Promise<void> {
  if (!bridge.value || !session.online) return;
  await runAction(async () => {
    const next = await bridge.value!.openPopout(session.id);
    applyState(next);
  });
}

async function handleSetPopoutFloating(floating: boolean): Promise<void> {
  if (!bridge.value || !selectedSession.value) return;
  await bridge.value.setPopoutFloating(selectedSession.value.id, floating).catch(() => {});
}

async function handleFocusStudio(): Promise<void> {
  if (!bridge.value) return;
  await bridge.value.focusStudio(selectedSession.value?.id ?? "").catch(() => {});
}

async function handleSetAppearance(nextAppearance: Appearance): Promise<void> {
  if (!bridge.value) return;
  try {
    localStorage.setItem("agentscreen.appearance", nextAppearance);
  } catch {
    // Ignore.
  }
  await runAction(async () => {
    const next = await bridge.value!.setAppearance(nextAppearance);
    applyState(next);
  });
}

async function handleSetLanguage(nextLanguage: Language): Promise<void> {
  if (!bridge.value) return;
  try {
    localStorage.setItem("agentscreen.language", nextLanguage);
  } catch {
    // Ignore.
  }
  await runAction(async () => {
    const next = await bridge.value!.setLanguage(nextLanguage);
    applyState(next);
  });
}

async function handleRequestPermission(kind: "screen_recording" | "accessibility"): Promise<void> {
  if (!bridge.value) return;
  await runAction(async () => {
    const next = await bridge.value!.requestPermission(kind);
    applyState(next);
  });
}

async function handleOpenSystemSettings(kind: "screen_recording" | "accessibility"): Promise<void> {
  if (!bridge.value) return;
  await bridge.value.openSystemSettings(kind).catch(() => {});
}

async function handleRestartServiceOrThrow(): Promise<void> {
  if (!bridge.value) return;
  const next = await bridge.value.restartService();
  applyState(next);
  showToast("Background service restarted", "check");
}

async function handleRestartService(): Promise<void> {
  await runAction(handleRestartServiceOrThrow);
}

function handleKeyDown(evt: KeyboardEvent): void {
  const action = resolveStudioShortcut(evt, {
    isEditableTarget: isEditableElement(evt.target),
  });
  if (!action) return;

  if (action.type === "escape") {
    if (actionError.value) {
      actionError.value = null;
      return;
    }
    if (pendingCloseSession.value) {
      if (!closing.value) {
        pendingCloseSession.value = null;
      }
      return;
    }
    if (showCreateModal.value && !creating.value) {
      showCreateModal.value = false;
      return;
    }
    if (showPermissionsModal.value) {
      showPermissionsModal.value = false;
      return;
    }
    dismissPopovers();
    return;
  }

  // Pop-out window only handles save/copy/pause/native/refresh/escape
  const selected = selectedSession.value;
  switch (action.type) {
    case "new-display":
      if (!isPopoutMode && canCreate.value) {
        evt.preventDefault();
        dismissPopovers();
        showCreateModal.value = true;
      }
      break;
    case "open-settings":
      if (!isPopoutMode) {
        evt.preventDefault();
        dismissPopovers();
        showPermissionsModal.value = true;
      }
      break;
    case "select-display":
      if (!isPopoutMode && sessions.value[action.index]) {
        evt.preventDefault();
        selectedSessionId.value = sessions.value[action.index].id;
      }
      break;
    case "toggle-sidebar":
      if (!isPopoutMode && sessions.value.length >= 2 && layoutMode.value === "stage") {
        evt.preventDefault();
        showSidebar.value = !showSidebar.value;
      }
      break;
    case "toggle-layout":
      if (!isPopoutMode && sessions.value.length >= 2) {
        evt.preventDefault();
        layoutMode.value = layoutMode.value === "stage" ? "wall" : "stage";
      }
      break;
    case "popout":
      if (!isPopoutMode && selected?.online) {
        evt.preventDefault();
        void handleOpenPopout(selected);
      }
      break;
    case "save-screenshot":
      if (selected?.online) {
        evt.preventDefault();
        void handleSaveScreenshot(selected);
      }
      break;
    case "copy-screenshot":
      if (selected?.online) {
        evt.preventDefault();
        void handleCopyScreenshot(selected);
      }
      break;
    case "copy-session-id":
      if (selected) {
        evt.preventDefault();
        handleCopySessionId(selected);
      }
      break;
    case "move-window":
      if (!isPopoutMode && selected?.online) {
        evt.preventDefault();
        showStreamPopover.value = false;
        showMovePopover.value = true;
      }
      break;
    case "extend-lease":
      if (!isPopoutMode && selected?.expiresAt) {
        evt.preventDefault();
        void handleRenew(selected, 1800);
      }
      break;
    case "toggle-native":
      evt.preventDefault();
      void handleUpdateStreamSettings({
        ...streamSettings.value,
        nativeSize: !streamSettings.value.nativeSize,
      });
      break;
    case "toggle-pause":
      if (selected?.online) {
        evt.preventDefault();
        void handleTogglePause(selected);
      }
      break;
    case "refresh":
      evt.preventDefault();
      void handleRefresh();
      break;
    case "close-display":
      if (!isPopoutMode && selected && !showCreateModal.value) {
        evt.preventDefault();
        pendingCloseSession.value = selected;
      }
      break;
  }
}

function handleMediaChange(evt: MediaQueryListEvent): void {
  systemPrefersDark.value = evt.matches;
}

onMounted(async () => {
  if (typeof window !== "undefined") {
    window.addEventListener("keydown", handleKeyDown);
    if (window.matchMedia) {
      mediaQuery = window.matchMedia("(prefers-color-scheme: dark)");
      mediaQuery.addEventListener("change", handleMediaChange);
    }
  }
  syncClockTimer();

  try {
    const b = markRaw(await createStudioBridge());
    if (unmounted) {
      b.dispose?.();
      return;
    }
    bridge.value = b;
    unsubState = b.onStateUpdated((next) => {
      if (!unmounted) applyState(next);
    });
    unsubFrame = b.onPreviewFrame((tick) => {
      if (!unmounted) frameBus.emit(tick.sessionId, tick.seq);
    });
    const initial = await b.getState();
    if (unmounted) return;
    applyState(initial);
  } catch (err) {
    if (!unmounted) {
      loadError.value = err instanceof Error ? err.message : String(err);
    }
  }
});

onBeforeUnmount(() => {
  unmounted = true;
  if (typeof window !== "undefined") {
    window.removeEventListener("keydown", handleKeyDown);
  }
  mediaQuery?.removeEventListener("change", handleMediaChange);
  if (toastTimer) clearTimeout(toastTimer);
  if (clockTimer) {
    clearInterval(clockTimer);
    clockTimer = null;
  }
  unsubState?.();
  unsubFrame?.();
  bridge.value?.dispose?.();
});
</script>

<template>
  <!-- Pop-out Preview Window Mode -->
  <PopoutPreviewView
    v-if="isPopoutMode && bridge"
    :session="selectedSession"
    :bridge="bridge"
    :settings="streamSettings"
    :paused="isSelectedPaused"
    :screen-recording-granted="state?.localScreenRecordingGranted ?? true"
    :toast="toast"
    :action-error="actionError"
    :shutter-tick="shutterTick"
    :is-desktop-chrome="isDesktopChrome"
    :t="t"
    @toggle-floating="handleSetPopoutFloating"
    @save-screenshot="selectedSession && handleSaveScreenshot(selectedSession)"
    @copy-screenshot="selectedSession && handleCopyScreenshot(selectedSession)"
    @update-settings="handleUpdateStreamSettings"
    @toggle-pause="selectedSession && handleTogglePause(selectedSession)"
    @focus-studio="handleFocusStudio"
    @request-permission="handleRequestPermission('screen_recording')"
    @open-settings="handleOpenSystemSettings('screen_recording')"
    @retry="handleRefresh"
    @dismiss-error="actionError = null"
  />

  <!-- Main Studio Window -->
  <div
    v-else
    class="relative flex h-full w-full flex-col overflow-hidden"
    :style="{ background: 'var(--surface-canvas)', color: 'var(--ink-primary)' }"
    data-testid="studio-root"
    @click="dismissPopovers"
  >
    <StudioTopBar
      :sessions="sessions"
      :selected="selectedSession"
      :doctor="state?.doctor ?? null"
      :layout-mode="layoutMode"
      :show-sidebar="showSidebar"
      :can-create="canCreate"
      :is-mock="isMock"
      :saving-screenshot="selectedSession ? savingIds.has(selectedSession.id) : false"
      :popout-open="selectedSession ? popoutSet.has(selectedSession.id) : false"
      :stream-settings="streamSettings"
      :selected-paused="isSelectedPaused"
      :show-stream-popover="showStreamPopover"
      :show-move-popover="showMovePopover"
      :movable-windows="movableWindows"
      :loading-windows="loadingWindows"
      :moving-window="movingWindow"
      :accessibility-granted="state?.localAccessibilityGranted ?? true"
      :daemon-accessibility-mismatch="state?.hasDaemonAccessibilityMismatch ?? false"
      :connection-error="state?.connectionError ?? null"
      :is-desktop-chrome="isDesktopChrome"
      :t="t"
      @toggle-sidebar="showSidebar = !showSidebar"
      @select-session="selectedSessionId = $event"
      @set-layout="layoutMode = $event"
      @save-screenshot="selectedSession && handleSaveScreenshot(selectedSession)"
      @copy-screenshot="selectedSession && handleCopyScreenshot(selectedSession)"
      @toggle-move-popover="showStreamPopover = false; showMovePopover = !showMovePopover"
      @open-popout="selectedSession && handleOpenPopout(selectedSession)"
      @toggle-stream-popover="showMovePopover = false; showStreamPopover = !showStreamPopover"
      @open-settings="dismissPopovers(); showPermissionsModal = true"
      @open-create="dismissPopovers(); showCreateModal = true"
      @reconnect="handleReconnect"
      @update-stream-settings="handleUpdateStreamSettings"
      @toggle-pause="selectedSession && handleTogglePause(selectedSession)"
      @renew="selectedSession && handleRenew(selectedSession, $event)"
      @copy-id="selectedSession && handleCopySessionId(selectedSession)"
      @copy-screenshot-cmd="selectedSession && handleCopyScreenshotCmd(selectedSession)"
      @copy-move-cmd="selectedSession && handleCopyMoveCmd(selectedSession)"
      @close-display="selectedSession && (pendingCloseSession = selectedSession)"
      @refresh-windows="handleRefreshWindows"
      @move-window="handleMoveWindow"
      @request-accessibility="handleRequestPermission('accessibility')"
      @open-accessibility-settings="handleOpenSystemSettings('accessibility')"
      @restart-service="handleRestartService"
      @dismiss-popovers="dismissPopovers"
    />

    <!-- Main Workspace Area -->
    <main class="relative flex min-h-0 flex-1 overflow-hidden">
      <!-- Connection Error State -->
      <div
        v-if="(loadError || (state && !state.connected)) && sessions.length === 0"
        class="flex h-full w-full flex-col items-center justify-center gap-4 p-6 text-center"
        data-testid="connection-error-state"
      >
        <div
          class="flex h-[60px] w-[92px] items-center justify-center rounded-[14px]"
          :style="{
            background: 'var(--surface-elevated)',
            border: '1px solid var(--border-strong)',
            boxShadow: '0 4px 10px var(--shadow-color)',
          }"
        >
          <StudioIcon name="warning" :size="24" :style="{ color: 'var(--status-warning)' }" />
        </div>
        <div class="flex flex-col items-center gap-1.5">
          <h1 class="text-[20px] font-semibold tracking-[-0.3px] m-0">
            {{ t("AgentScreen couldn’t connect") }}
          </h1>
          <p class="max-w-[380px] text-[13px] m-0" :style="{ color: 'var(--ink-secondary)' }">
            {{ loadError || state?.connectionError?.message }}
          </p>
        </div>
        <button type="button" class="btn-primary" @click="handleReconnect">
          {{ t("Try again") }}
        </button>
      </div>

      <!-- Loading State -->
      <div
        v-else-if="!state || !bridge"
        class="flex h-full w-full flex-col items-center justify-center gap-3"
      >
        <AgentScreenMark :size="34" />
        <span
          class="studio-spinner inline-block h-4 w-4 rounded-full border-2 border-[var(--border-strong)] border-t-[var(--accent-fill)]"
        />
      </div>

      <!-- Empty State -->
      <StudioEmptyState
        v-else-if="sessions.length === 0"
        :creating="creating"
        :can-create="canCreate"
        :local-screen-recording-granted="state.localScreenRecordingGranted"
        :local-accessibility-granted="state.localAccessibilityGranted"
        :has-daemon-recording-mismatch="state.hasDaemonRecordingMismatch"
        :has-daemon-accessibility-mismatch="state.hasDaemonAccessibilityMismatch"
        :toast="toast"
        :t="t"
        @quick-create="handleQuickCreate"
        @open-custom="showCreateModal = true"
        @request-permission="handleRequestPermission"
        @open-settings="handleOpenSystemSettings"
        @restart-service="handleRestartService"
      />

      <!-- Wall / Multiview Grid -->
      <DisplayWallView
        v-else-if="sessions.length >= 2 && layoutMode === 'wall'"
        :sessions="sessions"
        :selected-id="selectedSession?.id ?? null"
        :bridge="bridge"
        :paused-ids="pausedSet"
        :popout-ids="popoutSet"
        :saving-ids="savingIds"
        :shows-cursor="streamSettings.showsCursor"
        :screen-recording-granted="state.localScreenRecordingGranted"
        :toast="toast"
        :now-ms="nowMs"
        :t="t"
        @select="selectedSessionId = $event"
        @focus-stage="selectedSessionId = $event; layoutMode = 'stage'"
        @popout="handleOpenPopout"
        @save-screenshot="handleSaveScreenshot"
        @close="pendingCloseSession = $event"
        @recreate="handleRecreate"
        @request-permission="handleRequestPermission('screen_recording')"
        @open-settings="handleOpenSystemSettings('screen_recording')"
        @resume="handleTogglePause"
      />

      <!-- Live Stage + Optional Sidebar -->
      <template v-else-if="selectedSession">
        <DisplaySidebar
          v-if="sessions.length >= 2 && showSidebar"
          :sessions="sessions"
          :selected-id="selectedSession.id"
          :bridge="bridge"
          :paused-ids="pausedSet"
          :popout-ids="popoutSet"
          :screen-recording-granted="state.localScreenRecordingGranted"
          :can-create="canCreate"
          :now-ms="nowMs"
          :t="t"
          @select="selectedSessionId = $event"
          @popout="handleOpenPopout"
          @new-display="showCreateModal = true"
        />

        <LiveStageView
          :session="selectedSession"
          :bridge="bridge"
          :settings="streamSettings"
          :paused="isSelectedPaused"
          :screen-recording-granted="state.localScreenRecordingGranted"
          :has-daemon-recording-mismatch="state.hasDaemonRecordingMismatch"
          :shutter-tick="shutterTick"
          :creating="creating"
          :toast="toast"
          :now-ms="nowMs"
          :t="t"
          @update-settings="handleUpdateStreamSettings"
          @toggle-pause="handleTogglePause(selectedSession)"
          @renew="handleRenew(selectedSession, $event)"
          @copy-id="handleCopySessionId(selectedSession)"
          @copy-screenshot-cmd="handleCopyScreenshotCmd(selectedSession)"
          @copy-move-cmd="handleCopyMoveCmd(selectedSession)"
          @close-display="pendingCloseSession = selectedSession"
          @recreate="handleRecreate(selectedSession)"
          @request-permission="handleRequestPermission('screen_recording')"
          @open-settings="handleOpenSystemSettings('screen_recording')"
          @retry="handleRefresh"
        />
      </template>
    </main>

    <!-- Modals -->
    <Transition name="modal">
      <CreateDisplayModal
        v-if="showCreateModal"
        :sessions="sessions"
        :creating="creating"
        :can-create="canCreate"
        :on-submit="handleCreateSubmit"
        :t="t"
        @cancel="showCreateModal = false"
      />
    </Transition>

    <Transition name="modal">
      <PermissionsModal
        v-if="showPermissionsModal && state"
        :doctor="state.doctor"
        :local-screen-recording-granted="state.localScreenRecordingGranted"
        :local-accessibility-granted="state.localAccessibilityGranted"
        :has-daemon-recording-mismatch="state.hasDaemonRecordingMismatch"
        :has-daemon-accessibility-mismatch="state.hasDaemonAccessibilityMismatch"
        :appearance="appearance"
        :language="languagePref"
        :on-refresh="handleRefreshOrThrow"
        :on-restart-service="handleRestartServiceOrThrow"
        :t="t"
        @close="showPermissionsModal = false"
        @set-appearance="handleSetAppearance"
        @set-language="handleSetLanguage"
        @request-permission="handleRequestPermission"
        @open-settings="handleOpenSystemSettings"
      />
    </Transition>

    <Transition name="modal">
      <ConfirmCloseModal
        v-if="pendingCloseSession"
        :session="pendingCloseSession"
        :busy="closing"
        :t="t"
        @cancel="pendingCloseSession = null"
        @confirm="handleConfirmClose"
      />
    </Transition>

    <!-- Action Failure Alert Dialog -->
    <Transition name="modal">
      <div
        v-if="actionError"
        class="fixed inset-0 z-50 flex items-center justify-center p-4"
        :style="{ background: 'var(--scrim-color)' }"
        role="alertdialog"
        aria-modal="true"
        data-testid="action-error-modal"
        @click.self="actionError = null"
      >
        <div class="studio-modal w-full max-w-[360px] p-5 flex flex-col gap-3.5">
          <div class="flex items-start gap-3">
            <div
              class="flex h-9 w-9 shrink-0 items-center justify-center rounded-[10px]"
              :style="{ background: 'var(--status-warning-soft)', color: 'var(--status-warning)' }"
            >
              <StudioIcon name="warning" :size="16" />
            </div>
            <div class="flex flex-col gap-1">
              <h2 class="text-[15px] font-semibold m-0">{{ t("Action could not finish") }}</h2>
              <p class="text-[12px] m-0" :style="{ color: 'var(--ink-secondary)' }">
                {{ actionError }}
              </p>
            </div>
          </div>
          <div class="flex justify-end">
            <button type="button" class="btn-primary btn-compact" @click="actionError = null">
              {{ t("OK") }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </div>
</template>
