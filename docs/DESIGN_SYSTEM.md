# AgentScreen Design System — Studio Monolith

AgentScreen pairs a **stage-first, default-live virtual display studio** with a calm, architectural macOS visual language built on **restraint, optical clarity, tactile precision, and effortless flow (克制、简洁、精密)**.

---

## 1. Design Principles

1. **Stage-First, Restraint Always**: The live virtual screen occupies the center stage with zero decorative clutter. Secondary workflows (multi-screen Wall, Sidebar thumbnails, Stream Settings, Move Window Here, Pop-out windows, Menu Bar companion) stay one click or keyboard shortcut away without stealing pixels.
2. **Adaptive Light & Dark Neutrality**: Full macOS Light Mode (`#F5F5F7` studio paper) and Dark Mode (`#111215` matte anodized graphite) plus a persisted **`System | Light | Dark`** appearance setting (`@AppStorage("agentscreen.appearance")`), synchronized across the Main Studio window, Menu Bar companion, and Pop-out Preview windows.
3. **Precision Telemetry**: Resolutions (`1920 × 1080`), aspect ratios (`16:9`), pixel budgets (`2.1 MP`), frame rates (`60 FPS`), PIDs (`PID 4242`), and lease countdowns (`25:00`) always render in tabular monospaced figures (`SF Mono` + `.monospacedDigit()`) without locale grouping commas.
4. **Harmonious, Purposeful Motion**: Physically tuned SwiftUI springs (`MotionTokens`) drive spatial continuity (Stage/Wall switcher, sidebar transitions, morphing aspect-ratio stage in Create Display, screenshot shutter flash, subtle live-signal pulse) while honoring macOS `accessibilityReduceMotion` 100% everywhere.
5. **Deterministic Visual Verification**: Every color token exposes explicit sRGB `StudioRGBA` math (verified WCAG 2.1 AA), every animation honors `@Environment(\.agentScreenAnimationsEnabled)`, and every screen supports runtime `@Environment(\.agentScreenLanguage)` switching (`en` / `zh-Hans`) for deterministic offscreen `@2x` snapshot testing.

---

## 2. Adaptive Color Tokens (`ColorTokens.swift`)

All colors resolve through `StudioPalette.resolved(for: ColorScheme)` using explicit sRGB `StudioRGBA` values. Text pairings enforce **WCAG 2.1 AA (>= 4.5:1)** and UI controls enforce **>= 3.0:1**.

| Token | Light Mode | Dark Mode | Role & Verified Contrast |
|---|---|---|---|
| `surfaceCanvas` | `#F5F5F7` | `#111215` | Main studio workspace canvas |
| `surfaceElevated` | `#FFFFFF` | `#191B1F` | Top bar, sidebar cards, sheets, popovers |
| `surfaceStage` | `#ECEEF2` | `#131519` | Recessed monitor well & stage backdrop frame |
| `surfaceSubtle` | `#E5E8EE` | `#23262D` | Hover wash, segmented track, muted chips |
| `previewBackdrop` | `#0B0C0F` | `#0A0B0E` | Edge-to-edge matte obsidian frame around live screen video |
| `hudSurface` | `#121418` @ 86% | `#121418` @ 86% | Floating glass overlays & toasts (legible over bright or dark frames) |
| `borderHairline` | `#000000` @ 8% | `#FFFFFF` @ 8% | Dividers and resting card borders |
| `borderStrong` | `#000000` @ 17% | `#FFFFFF` @ 18% | Hovered / focused borders & inputs |
| `specularTop` | `#FFFFFF` @ 0% | `#FFFFFF` @ 7% | Subtle top-edge anodized rim in Dark Mode |
| `inkPrimary` | `#14161A` | `#F2F4F7` | Primary headings & titles (`18.0:1` Light / `15.8:1` Dark) |
| `inkSecondary` | `#525866` | `#9BA1AE` | Subtitles, metadata, labels (`7.1:1` Light / `6.7:1` Dark) |
| `inkTertiary` | `#6B7280` | `#7A8291` | Muted captions, disabled text, subtle separators |
| `accentFill` | `#2563EB` | `#2E6EEB` | Primary CTA fill (`inkOnAccent` `#FFFFFF`: `5.17:1` Light / `4.60:1` D) |
| `accentInk` | `#1D54D4` | `#6CA0FF` | Tinted text & active icons (`6.4:1` Light / `6.6:1` Dark) |
| `accentSoft` | `#2563EB` @ 10% | `#6CA0FF` @ 15% | Selected preset / active stage wash |
| `statusLive` | `#15803D` | `#34D399` | Live streaming / online signal (`5.1:1` Light / `9.5:1` Dark) |
| `statusWarning` | `#B45309` | `#FBBF24` | Permissions needed, lease < 5 min, offline (`5.0:1` Light / `10.6:1` Dark) |
| `statusDanger` | `#DC2626` | `#F87171` | Destructive close actions & hard errors (`4.8:1` Light / `6.4:1` Dark) |

### Persisted Appearance (`StudioAppearance`)
- Cases: `system`, `light`, `dark` (persisted in `@AppStorage("agentscreen.appearance")`).
- Controlled via the restrained 3-segment **`Appearance`** selector inside **Permissions & Settings (`⌘,`)**.
- Applied across the Main Studio window, Menu Bar companion popover, and Pop-out Preview `NSWindow`s (`window.appearance = appearance.nsAppearance`) without overriding deterministic snapshot test color schemes.

---

## 3. Typography (`TypographyTokens.swift`)

System SF Pro (paired natively with PingFang SC for `zh-Hans`) + SF Mono tabular numerals:

| Token | Spec | Usage |
|---|---|---|
| `emptyHeadline` | 20pt Semibold, tracking `-0.3` | Empty state & daemon recovery headlines |
| `windowTitle` | 16pt Semibold, tracking `-0.2` | Sheet titles & studio headers |
| `sectionTitle` | 14pt Semibold | Top bar brand, popover headers |
| `cardTitle` | 15pt Semibold, tracking `-0.15` | Display names in cards & stage headers |
| `body` / `bodyMedium` | 13pt Regular / Medium | Body text, buttons, window mover rows |
| `caption` | 11.5pt Medium | Badges, status strips, helper labels |
| `monoMetric` | 12pt Medium Monospaced (tabular) | `1920 × 1080`, `25:00`, `60 FPS` |
| `monoMicro` | 10.5pt Medium Monospaced (tabular) | `16:9`, `⌘1`, `2 / 6`, `2.1 MP` |

---

## 4. Spatial Grid, Concentric Radii & Elevation (`LayoutTokens.swift`)

- **4pt Base Grid**: `xxs = 4`, `xs = 8`, `sm = 12`, `md = 16`, `lg = 20`, `xl = 24`, `xxl = 32`.
- **Concentric Radii**: Card outer `16pt` with `6pt` stage inset → Stage inner `10pt`; Sheet `16pt`; HUD / Tile `12pt`; Controls/Inputs `8pt`; Chips `6pt`; Badges `999pt`.
- **Elevation**: Resting surface (whisper shadow in Light / subtle top specular rim in Dark) → Hovered surface (elevated shadow + `borderStrong`) → Floating HUD & Toast pills (`hudSurface` + soft shadow).

---

## 5. Motion System (`MotionTokens.swift`)

| Curve | Parameters | Role |
|---|---|---|
| `snappy` | `spring(response: 0.24, dampingFraction: 0.86)` | Hover states, button press (`0.975x`), `Stage | Wall` & segmented `matchedGeometryEffect` thumbs |
| `smooth` | `spring(response: 0.36, dampingFraction: 0.88)` | Sidebar collapse/expand, Wall grid reflow, Create sheet aspect-ratio stage morph, custom drawer expand |
| `gentle` | `spring(response: 0.48, dampingFraction: 0.92)` | Toast entrance/exit, floating overlay reveals |
| `bouncyMicro` | `spring(response: 0.28, dampingFraction: 0.72)` | Tiny checkmark confirmation micro-pop only |
| `shutterFlash` | `easeOut(duration: 0.22)` | Translucent white camera-shutter flash over Live Stage / Pop-out Preview on screenshot capture |
| `livePulse` | `easeInOut(duration: 2.2).repeatForever` | Subtle `0.45 → 1.0` breathing on `6pt` live signal dots |

### `accessibilityReduceMotion` & Snapshot Freeze
- `MotionTokens.resolve(_:reduceMotion:animationsEnabled:)` returns `nil` whenever `animationsEnabled == false` (offscreen snapshot rendering).
- Under `accessibilityReduceMotion == true`, all spatial scaling, bouncing, pulsing, and translation animations are suppressed; transitions degrade to instant or `0.12s` opacity-only crossfades.

---

## 6. Studio Surfaces & Flows

1. **Main Studio Window (`1020×640`, min `680×440`)**:
   - `StudioTopBar`: Sidebar toggle (`⌥⌘S`), Display switcher (`⌘1–6`), `Stage | Wall` (`⌘G`), Screenshot menu (`⌘S` / `⇧⌘C`), Move Window Here (`⇧⌘M`), Pop Out (`⇧⌘P`), Stream Settings, Permissions & Appearance (`⌘,`), and `+ New` (`⌘N`, disabled when service is offline or at capacity).
   - `LiveStageView` + `StageStatusStrip`: Default-live embedded capture with shutter flash feedback, relative screen placement (`DisplayUXMath.relativePlacement`), lease countdown + `+30m` quick extend (`⌘E`), Copy Session ID (`⌥⌘C`), and Close (`⌘⌫`).
   - `DisplaySidebar` (2–6 displays) & `DisplayWallView` (multiview live grid).
   - `StudioEmptyState`: One-click preset cards (`1080p`, `1440p`, `720p`, `Portrait`, `Custom…`), CLI/MCP notice, and Screen Recording + Accessibility readiness pills.
2. **Create Display Sheet (`440pt`)**:
   - Interactive morphing `DisplayStageGlyph` with MP badge & orientation swap, 3×2 preset tiles (`1080p`, `1440p`, `4K`, `720p`, `Portrait`, `Custom`), expandable custom Width×Height drawer with live inline validation, Duration segmented picker (`No limit / 30m / 1h / 4h`), and HiDPI Retina scaling toggle.
3. **Pop-Out Preview Window (`DisplayPreview.swift`)**:
   - Shared multi-sink stream with `Keep on top` floating pin, Screenshot Save/Copy with shutter flash, Stream Settings (`15/30/60 FPS`, Native, Show cursor, Pause/Resume), and `Show in Studio`.
4. **Menu Bar Companion (`MenuBarExtra`, `300pt` popover)**:
   - Monochrome template glyph with active count; active display list (consistent amber dot for offline/expiring displays) with Focus, Pop-out, Screenshot (activates app before `NSSavePanel` and surfaces errors cleanly via inline feedback strip + `NSAlert`), and Close; `+1080p` / `+1440p` / `+Portrait` quick-create strip; Open AgentScreen; Quit.
5. **Permissions & Settings Sheet (`420pt`, `⌘,`)**:
   - Screen Recording & Accessibility status/request/System Settings deep-links, daemon-mismatch Restart Service recovery, persisted **`Appearance (System | Light | Dark)`** selector, and Service Diagnostics (`macOS Virtual Display` vs `Simulated Mock Backend`, PID, API status).

---

## 7. Brand Icon (`brand/render-icon.swift`)

- `1024×1024` sRGB PNG featuring an `824×824` macOS squircle in satin anodized graphite (`#252A36 → #0E1015`), subtle architectural grid, frosted rear host display plane, and elevated front virtual display in brushed aluminum bezel with Optical Cobalt screen (`#5293FF → #183FB2`), soft anti-reflective sheen, and Signal Emerald live LED pip (`#38DBA0`).
- Preserves CLI contract: `swift brand/render-icon.swift <output.png>` + `python3 brand/build-icns.py <sources-dir> <output.icns>`.

---

## 8. Localization (`en.lproj` & `zh-Hans.lproj`)

- 100% key and format-specifier parity between `Sources/AgentScreen/Resources/en.lproj/Localizable.strings` and `zh-Hans.lproj/Localizable.strings`.
- `AgentScreenResources` resolves `AgentScreen_AgentScreenKit.bundle` (with fallback to `AgentScreen_AgentScreen.bundle` and `Bundle.module`), matches `zh-Hans.lproj`/`zh-hans.lproj` case-insensitively, and supports `@Environment(\.agentScreenLanguage)` for in-process bilingual snapshot verification.
