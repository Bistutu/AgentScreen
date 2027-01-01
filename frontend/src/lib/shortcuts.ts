export type StudioShortcutAction =
  | { type: "new-display" }
  | { type: "open-settings" }
  | { type: "select-display"; index: number }
  | { type: "toggle-sidebar" }
  | { type: "toggle-layout" }
  | { type: "popout" }
  | { type: "save-screenshot" }
  | { type: "copy-screenshot" }
  | { type: "copy-session-id" }
  | { type: "move-window" }
  | { type: "extend-lease" }
  | { type: "toggle-native" }
  | { type: "toggle-pause" }
  | { type: "refresh" }
  | { type: "close-display" }
  | { type: "escape" };

export interface ShortcutKeyLike {
  key: string;
  code?: string;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  ctrlKey: boolean;
  isComposing?: boolean;
}

export interface StudioShortcutSpec {
  id: string;
  keys: string;
  labelKey: string;
}

export const STUDIO_SHORTCUTS: readonly StudioShortcutSpec[] = [
  { id: "new-display", keys: "⌘N", labelKey: "New display" },
  { id: "open-settings", keys: "⌘,", labelKey: "Permissions & Settings…" },
  { id: "select-display", keys: "⌘1–6", labelKey: "Display" },
  { id: "toggle-sidebar", keys: "⌥⌘S", labelKey: "Hide sidebar" },
  { id: "toggle-layout", keys: "⌘G", labelKey: "Switch to Wall view" },
  { id: "popout", keys: "⇧⌘P", labelKey: "Pop out window" },
  { id: "save-screenshot", keys: "⌘S", labelKey: "Save screenshot…" },
  { id: "copy-screenshot", keys: "⇧⌘C", labelKey: "Copy screenshot" },
  { id: "copy-session-id", keys: "⌥⌘C", labelKey: "Copy session ID" },
  { id: "move-window", keys: "⇧⌘M", labelKey: "Move window here…" },
  { id: "extend-lease", keys: "⌘E", labelKey: "Extend 30 min" },
  { id: "toggle-native", keys: "⌥⌘1", labelKey: "Native resolution" },
  { id: "toggle-pause", keys: "⌥⌘P", labelKey: "Pause" },
  { id: "refresh", keys: "⌘R", labelKey: "Refresh" },
  { id: "close-display", keys: "⌘⌫", labelKey: "Close display" },
] as const;

export function resolveStudioShortcut(
  event: ShortcutKeyLike,
  options: { isEditableTarget?: boolean } = {}
): StudioShortcutAction | null {
  if (event.isComposing) return null;

  const keyLower = event.key.toLowerCase();
  if (event.key === "Escape" && !event.metaKey && !event.altKey && !event.ctrlKey) {
    return { type: "escape" };
  }

  // Only match Command-modified shortcuts (macOS Studio bindings)
  if (!event.metaKey || event.ctrlKey) return null;

  // Avoid hijacking text editing inputs for Backspace or plain Cmd+C/S/R unless appropriate
  if (options.isEditableTarget && (keyLower === "backspace" || keyLower === "delete")) {
    return null;
  }

  const code = event.code ?? "";
  const hasAlt = event.altKey;
  const hasShift = event.shiftKey;

  // ⌘, (Permissions & Settings)
  if (!hasAlt && !hasShift && (event.key === "," || code === "Comma")) {
    return { type: "open-settings" };
  }

  // ⌥⌘1 (Toggle Native resolution)
  if (hasAlt && !hasShift && (event.key === "1" || code === "Digit1")) {
    return { type: "toggle-native" };
  }

  // ⌘1–6 (Select display 1..6)
  if (!hasAlt && !hasShift) {
    const digitMatch = code.startsWith("Digit")
      ? Number.parseInt(code.slice(5), 10)
      : /^[1-6]$/.test(event.key)
        ? Number.parseInt(event.key, 10)
        : NaN;
    if (digitMatch >= 1 && digitMatch <= 6) {
      return { type: "select-display", index: digitMatch - 1 };
    }
  }

  // ⌘⌫ (Close display)
  if (!hasAlt && !hasShift && (event.key === "Backspace" || event.key === "Delete")) {
    return { type: "close-display" };
  }

  // Letter shortcuts (use event.code fallback so Option+key on macOS doesn't break matching due to dead keys/symbols like ß, ç, π)
  const letter = code.startsWith("Key") ? code.slice(3).toLowerCase() : keyLower;

  if (!hasAlt && !hasShift && letter === "n") return { type: "new-display" };
  if (!hasAlt && !hasShift && letter === "g") return { type: "toggle-layout" };
  if (!hasAlt && !hasShift && letter === "s") return { type: "save-screenshot" };
  if (!hasAlt && !hasShift && letter === "e") return { type: "extend-lease" };
  if (!hasAlt && !hasShift && letter === "r") return { type: "refresh" };

  if (hasAlt && !hasShift && letter === "s") return { type: "toggle-sidebar" };
  if (hasAlt && !hasShift && letter === "c") return { type: "copy-session-id" };
  if (hasAlt && !hasShift && letter === "p") return { type: "toggle-pause" };

  if (hasShift && !hasAlt && letter === "p") return { type: "popout" };
  if (hasShift && !hasAlt && letter === "c") return { type: "copy-screenshot" };
  if (hasShift && !hasAlt && letter === "m") return { type: "move-window" };

  return null;
}

export function isEditableElement(target: EventTarget | null): boolean {
  if (!target || typeof target !== "object") return false;
  const el = target as { tagName?: string; isContentEditable?: boolean };
  const tag = el.tagName?.toUpperCase();
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable === true;
}
