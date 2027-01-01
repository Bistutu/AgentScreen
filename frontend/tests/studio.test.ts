import assert from "node:assert/strict";
import test from "node:test";

import {
  EN_MESSAGES,
  ZH_HANS_MESSAGES,
  extractPlaceholders,
  interpolate,
  resolveLanguage,
  translate,
} from "../src/lib/i18n.ts";
import {
  DISPLAY_PRESETS,
  MAXIMUM_DISPLAYS,
  aspectRatioLabel,
  computeMegapixels,
  fitGlyphFrame,
  formatMegapixels,
  formatResolution,
  gridColumnCount,
  nextSelectedSessionId,
  relativePlacement,
  remainingLeaseLabel,
  sanitizedFilename,
  suggestedDisplayName,
  validatePixelSize,
  windowFitsInRect,
  windowIsOnDisplay,
} from "../src/lib/format.ts";
import {
  STUDIO_SHORTCUTS,
  resolveStudioShortcut,
} from "../src/lib/shortcuts.ts";
import { MockBridge } from "../src/lib/mockBridge.ts";

test("i18n: EN and zh-Hans have 100% key and placeholder parity (164+ keys)", () => {
  const enKeys = Object.keys(EN_MESSAGES).sort();
  const zhKeys = Object.keys(ZH_HANS_MESSAGES).sort();

  assert.ok(enKeys.length >= 164, `Expected >= 164 keys, got ${enKeys.length}`);
  assert.deepEqual(enKeys, zhKeys);

  for (const key of enKeys) {
    const enVal = EN_MESSAGES[key];
    const zhVal = ZH_HANS_MESSAGES[key];
    assert.ok(enVal.length > 0, `Empty EN value for key "${key}"`);
    assert.ok(zhVal.length > 0, `Empty zh-Hans value for key "${key}"`);
    assert.deepEqual(
      extractPlaceholders(enVal),
      extractPlaceholders(zhVal),
      `Placeholder mismatch for key "${key}"`
    );
  }
});

test("i18n: interpolation, language resolution, and fallback", () => {
  assert.equal(resolveLanguage("en", "zh-CN"), "en");
  assert.equal(resolveLanguage("zh-Hans", "en-US"), "zh-Hans");
  assert.equal(resolveLanguage("system", "zh-Hans-CN"), "zh-Hans");
  assert.equal(resolveLanguage("system", "en-US"), "en");

  assert.equal(
    translate("%@ / %@ displays", "en", ["2", "6"]),
    "2 / 6 displays"
  );
  assert.equal(
    translate("%@ / %@ displays", "zh-Hans", ["2", "6"]),
    "2 / 6 块显示器"
  );
  assert.equal(
    interpolate("Moved {app} to {display}", { app: "Safari", display: "QA" }),
    "Moved Safari to QA"
  );
  assert.equal(translate("nonexistent.key", "en"), "nonexistent.key");
});

test("format: presets, validation, megapixels, and resolution labels", () => {
  assert.equal(DISPLAY_PRESETS.length, 5);
  assert.equal(formatResolution({ width: 1920, height: 1080 }), "1920 × 1080");
  assert.equal(formatMegapixels({ width: 1920, height: 1080 }), "2.1");
  assert.equal(computeMegapixels({ width: 3840, height: 2160 }), 8.2944);

  assert.deepEqual(validatePixelSize("1920", "1080"), {
    valid: true,
    size: { width: 1920, height: 1080 },
    errorKey: null,
  });
  assert.equal(validatePixelSize("639", "1080").valid, false);
  assert.equal(
    validatePixelSize("639", "1080").errorKey,
    "Each side must be between 640 and 3840 pixels."
  );
  assert.equal(validatePixelSize("3840", "3840").valid, false);
  assert.equal(
    validatePixelSize("3840", "3840").errorKey,
    "Total area cannot exceed 8.3 million pixels (3840 × 2160)."
  );
  assert.equal(
    validatePixelSize("abc", "1080").errorKey,
    "Enter numeric width and height values."
  );
});

test("format: aspect ratio label and glyph framing", () => {
  assert.equal(aspectRatioLabel({ width: 1920, height: 1080 }), "16:9");
  assert.equal(aspectRatioLabel({ width: 1080, height: 1920 }), "9:16");
  assert.equal(aspectRatioLabel({ width: 1440, height: 900 }), "16:10");
  assert.equal(aspectRatioLabel({ width: 1024, height: 768 }), "4:3");
  assert.equal(aspectRatioLabel({ width: 2560, height: 1080 }), "21:9");
  assert.equal(aspectRatioLabel({ width: 1000, height: 1000 }), "1:1");

  const landscape = fitGlyphFrame({ width: 1920, height: 1080 }, 184, 80, true);
  assert.ok(landscape.width <= 184 && landscape.height <= 80);
  const portrait = fitGlyphFrame({ width: 1080, height: 1920 }, 184, 80, true);
  assert.ok(portrait.width <= 184 && portrait.height <= 80);
  assert.ok(portrait.width >= 64);
});

test("format: lease countdown, placement, grid columns, filenames, window math", () => {
  const base = 1_700_000_000_000;
  assert.deepEqual(remainingLeaseLabel(base + 125_000, base), {
    text: "2:05",
    isExpiring: false,
    isWarning: true,
  });
  assert.deepEqual(remainingLeaseLabel(base + 600_000, base), {
    text: "10:00",
    isExpiring: false,
    isWarning: false,
  });
  assert.deepEqual(remainingLeaseLabel(base + 3_725_000, base), {
    text: "1:02:05",
    isExpiring: false,
    isWarning: false,
  });
  assert.deepEqual(remainingLeaseLabel(base - 1000, base), {
    text: "",
    isExpiring: true,
    isWarning: true,
  });

  const main = { x: 0, y: 0, width: 1440, height: 900 };
  assert.equal(relativePlacement({ x: 1440, y: 0, width: 1920, height: 1080 }, main), "right");
  assert.equal(relativePlacement({ x: -1920, y: 0, width: 1920, height: 1080 }, main), "left");
  assert.equal(relativePlacement({ x: 0, y: -1080, width: 1920, height: 1080 }, main), "above");
  assert.equal(relativePlacement({ x: 0, y: 900, width: 1920, height: 1080 }, main), "below");

  assert.equal(gridColumnCount(1, 1200), 1);
  assert.equal(gridColumnCount(2, 800), 2);
  assert.equal(gridColumnCount(2, 500), 1);
  assert.equal(gridColumnCount(5, 1000), 3);
  assert.equal(gridColumnCount(5, 700), 2);

  assert.equal(sanitizedFilename("QA / Display: 1"), "QA - Display- 1");
  assert.equal(sanitizedFilename("   ... "), "AgentScreen");

  assert.equal(
    windowFitsInRect({ x: 0, y: 0, width: 800, height: 600 }, { x: 1440, y: 0, width: 1920, height: 1080 }),
    true
  );
  assert.equal(
    windowFitsInRect({ x: 0, y: 0, width: 2000, height: 600 }, { x: 1440, y: 0, width: 1920, height: 1080 }),
    false
  );
  assert.equal(
    windowIsOnDisplay({ x: 1500, y: 100, width: 400, height: 300 }, { x: 1440, y: 0, width: 1920, height: 1080 }),
    true
  );
  assert.equal(
    windowIsOnDisplay({ x: 100, y: 100, width: 400, height: 300 }, { x: 1440, y: 0, width: 1920, height: 1080 }),
    false
  );
});

test("shortcuts: all Studio bindings resolve accurately", () => {
  assert.equal(STUDIO_SHORTCUTS.length, 15);
  const base = { metaKey: true, altKey: false, shiftKey: false, ctrlKey: false };

  assert.deepEqual(resolveStudioShortcut({ ...base, key: "n", code: "KeyN" }), { type: "new-display" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: ",", code: "Comma" }), { type: "open-settings" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "1", code: "Digit1" }), { type: "select-display", index: 0 });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "6", code: "Digit6" }), { type: "select-display", index: 5 });
  assert.deepEqual(resolveStudioShortcut({ ...base, altKey: true, key: "ß", code: "KeyS" }), { type: "toggle-sidebar" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "g", code: "KeyG" }), { type: "toggle-layout" });
  assert.deepEqual(resolveStudioShortcut({ ...base, shiftKey: true, key: "P", code: "KeyP" }), { type: "popout" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "s", code: "KeyS" }), { type: "save-screenshot" });
  assert.deepEqual(resolveStudioShortcut({ ...base, shiftKey: true, key: "C", code: "KeyC" }), { type: "copy-screenshot" });
  assert.deepEqual(resolveStudioShortcut({ ...base, altKey: true, key: "ç", code: "KeyC" }), { type: "copy-session-id" });
  assert.deepEqual(resolveStudioShortcut({ ...base, shiftKey: true, key: "M", code: "KeyM" }), { type: "move-window" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "e", code: "KeyE" }), { type: "extend-lease" });
  assert.deepEqual(resolveStudioShortcut({ ...base, altKey: true, key: "¡", code: "Digit1" }), { type: "toggle-native" });
  assert.deepEqual(resolveStudioShortcut({ ...base, altKey: true, key: "π", code: "KeyP" }), { type: "toggle-pause" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "r", code: "KeyR" }), { type: "refresh" });
  assert.deepEqual(resolveStudioShortcut({ ...base, key: "Backspace", code: "Backspace" }), { type: "close-display" });
  assert.deepEqual(
    resolveStudioShortcut({ key: "Escape", metaKey: false, altKey: false, shiftKey: false, ctrlKey: false }),
    { type: "escape" }
  );
  // Editable input ignores Cmd+Backspace
  assert.equal(
    resolveStudioShortcut({ ...base, key: "Backspace", code: "Backspace" }, { isEditableTarget: true }),
    null
  );
});

test("MockBridge: create, renew, pause, move window, cap at 6, and close", async () => {
  const mock = new MockBridge({ autoTick: false });
  const initial = await mock.getState();
  assert.equal(initial.sessions.length, 0);
  assert.equal(initial.doctor?.backend, "mock");

  const d1 = await mock.createDisplay({
    name: "",
    width: 1920,
    height: 1080,
    ttlSeconds: 1800,
    hiDPI: true,
  });
  assert.equal(d1.name, "AgentScreen 1");
  assert.equal(d1.hiDPI, true);
  assert.ok(d1.expiresAt);

  // Suggest next name
  const st1 = await mock.getState();
  assert.equal(suggestedDisplayName(st1.sessions), "AgentScreen 2");
  assert.equal(nextSelectedSessionId(null, st1.sessions), d1.id);

  // Renew
  const beforeExp = Date.parse(d1.expiresAt!);
  const renewed = await mock.renewDisplay(d1.id, 1800);
  assert.ok(Date.parse(renewed.expiresAt!) > beforeExp);

  // Pause & resume
  const paused = await mock.setPaused(d1.id, true);
  assert.ok(paused.pausedSessionIds.includes(d1.id));
  const resumed = await mock.setPaused(d1.id, false);
  assert.ok(!resumed.pausedSessionIds.includes(d1.id));

  // Move window onto display
  const windows = await mock.listMovableWindows(d1.id);
  assert.ok(windows.length >= 2);
  await mock.moveWindow(windows[0].id, windows[0].pid, d1.id);
  const afterMove = await mock.listMovableWindows(d1.id);
  assert.equal(afterMove.find((w) => w.id === windows[0].id)?.onDisplay, true);

  // Appearance & language
  const themed = await mock.setAppearance("dark");
  assert.equal(themed.appearance, "dark");
  const localized = await mock.setLanguage("zh-Hans");
  assert.equal(localized.language, "zh-Hans");

  // Fill up to maximum (6) and assert rejection on 7th
  for (let i = 2; i <= MAXIMUM_DISPLAYS; i += 1) {
    await mock.createDisplay({
      name: `Screen ${i}`,
      width: 1280,
      height: 720,
      hiDPI: false,
    });
  }
  await assert.rejects(() =>
    mock.createDisplay({ name: "Overflow", width: 1280, height: 720, hiDPI: false })
  );

  // Close one
  const afterClose = await mock.closeDisplay(d1.id);
  assert.equal(afterClose.sessions.length, MAXIMUM_DISPLAYS - 1);
  mock.dispose();
});
