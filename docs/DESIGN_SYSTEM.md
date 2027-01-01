# AgentScreen Design System — Studio Monolith

AgentScreen v0.2.0 implements the **Studio Monolith** design system in **Vue 3 + TypeScript + Tailwind CSS v4** inside a **MyGo** desktop host (`mygo.json`), delivering a calm, stage-first, default-live virtual display studio built on **restraint, optical clarity, tactile precision, and effortless flow (克制、简洁、精密)**.

---

## 1. Design Principles

1. **Stage-First, Restraint Always**: The live virtual screen occupies the center stage with zero decorative clutter. Secondary workflows (multi-screen Wall, Sidebar thumbnails, Stream Settings, Move Window Here, Pop-out windows) stay one click or keyboard shortcut away without stealing pixels.
2. **Adaptive Light & Dark Neutrality**: Full Light Mode (`#F5F5F7` studio paper) and Dark Mode (`#111215` matte anodized graphite) plus a persisted **`System | Light | Dark`** appearance setting synchronized across the Main Studio window and Pop-out Preview windows.
3. **Precision Telemetry**: Resolutions (`1920 × 1080`), aspect ratios (`16:9`), pixel budgets (`2.1 MP`), frame rates (`60 FPS`), PIDs (`PID 4242`), and lease countdowns (`25:00`) always render in tabular monospaced figures (`font-variant-numeric: tabular-nums`) without locale grouping commas.
4. **Harmonious, Purposeful Motion**: Physically tuned CSS transitions and springs drive spatial continuity (Stage/Wall switcher, sidebar transitions, morphing aspect-ratio stage in Create Display, screenshot shutter flash, subtle live-signal pulse) while honoring `prefers-reduced-motion: reduce` everywhere.
5. **Deterministic Visual Verification**: `scripts/e2e-regression.mjs` drives real Chromium against the Go binary's `--headless-bridge` in mock mode (`AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0`), verifying Light/Dark × EN/zh-Hans flows and capturing PNG screenshots.

---

## 2. Adaptive Color Tokens (`frontend/src/style.css`)

All CSS custom properties resolve via light/dark theme tokens (`:root` / `[data-theme="dark"]`). Text pairings enforce **WCAG 2.1 AA (>= 4.5:1)** and UI controls enforce **>= 3.0:1**.

| Token | Light Mode | Dark Mode | Role & Verified Contrast |
|---|---|---|---|
| `--surface-canvas` | `#F5F5F7` | `#111215` | Main studio workspace canvas |
| `--surface-elevated` | `#FFFFFF` | `#191B1F` | Top bar, sidebar cards, modals, popovers |
| `--surface-stage` | `#ECEEF2` | `#131519` | Recessed monitor well & stage backdrop frame |
| `--surface-subtle` | `#E5E8EE` | `#23262D` | Hover wash, segmented track, muted chips |
| `--preview-backdrop` | `#0B0C0F` | `#0A0B0E` | Edge-to-edge matte obsidian frame around live screen video |
| `--hud-surface` | `#121418` @ 86% | `#121418` @ 86% | Floating glass overlays & toasts |
| `--border-hairline` | `#000000` @ 8% | `#FFFFFF` @ 8% | Dividers and resting card borders |
| `--border-strong` | `#000000` @ 17% | `#FFFFFF` @ 18% | Hovered / focused borders & inputs |
| `--specular-top` | `#FFFFFF` @ 0% | `#FFFFFF` @ 7% | Subtle top-edge anodized rim in Dark Mode |
| `--ink-primary` | `#14161A` | `#F2F4F7` | Primary headings & titles (`18.0:1` Light / `15.8:1` Dark) |
| `--ink-secondary` | `#525866` | `#9BA1AE` | Subtitles, metadata, labels (`7.1:1` Light / `6.7:1` Dark) |
| `--ink-tertiary` | `#6B7280` | `#7A8291` | Muted captions, disabled text, subtle separators |
| `--accent-fill` | `#2563EB` | `#2E6EEB` | Primary CTA fill (`#FFFFFF`: `5.17:1` Light / `4.60:1` Dark) |
| `--accent-ink` | `#1D54D4` | `#6CA0FF` | Tinted text & active icons (`6.4:1` Light / `6.6:1` Dark) |
| `--accent-soft` | `#2563EB` @ 10% | `#6CA0FF` @ 15% | Selected preset / active stage wash |
| `--status-live` | `#15803D` | `#34D399` | Live streaming / online signal (`5.1:1` Light / `9.5:1` Dark) |
| `--status-warning` | `#B45309` | `#FBBF24` | Permissions needed, lease < 5 min, offline (`5.0:1` Light / `10.6:1` Dark) |
| `--status-danger` | `#DC2626` | `#F87171` | Destructive close actions & hard errors (`4.8:1` Light / `6.4:1` Dark) |

---

## 3. Typography

System UI sans (`-apple-system`, `SF Pro`, paired natively with `PingFang SC` for `zh-Hans`) + monospaced tabular numerals (`SF Mono`, `ui-monospace`):

- **Empty headline**: `20px` semibold, tracking `-0.3px`
- **Window / modal title**: `16px` semibold, tracking `-0.2px`
- **Section title**: `14px` semibold
- **Card title**: `15px` semibold, tracking `-0.15px`
- **Body**: `13px` regular / medium
- **Caption**: `11.5px` medium
- **Mono metric**: `12px` medium tabular (`1920 × 1080`, `25:00`, `60 FPS`)
- **Mono micro**: `10.5px` medium tabular (`16:9`, `⌘1`, `2 / 6`, `2.1 MP`)

---

## 4. Spatial Grid & Concentric Radii

- **4px Base Grid**: `4 / 8 / 12 / 16 / 20 / 24 / 32`.
- **Concentric Radii**: Card outer `16px` with `6px` stage inset → Stage inner `10px`; Modal `16px`; HUD / Tile `12px`; Controls/Inputs `8px`; Chips `6px`; Pills `999px`.

---

## 5. Studio Surfaces & Components (`frontend/src/components/`)

1. **Main Studio Shell (`App.vue`, `StudioTopBar.vue`)**:
   - Sidebar toggle (`⌥⌘S`), Display switcher (`⌘1–6`), `Stage | Wall` (`⌘G`), Screenshot menu (`⌘S` / `⇧⌘C`), Move Window Here (`⇧⌘M`), Pop Out (`⇧⌘P`), Stream Settings, Permissions & Settings (`⌘,`), and `+ New` (`⌘N`).
   - Uses `--app-region: drag` / `no-drag` compatible with MyGo frameless title bars.
2. **Stage, Sidebar & Wall (`LiveStageView.vue`, `DisplayCanvas.vue`, `DisplaySidebar.vue`, `DisplayWallView.vue`)**:
   - Default-live embedded preview fed via `preview://localhost/frame/{id}?seq={n}` (MyGo) or `{base}/api/preview/frame/{id}?seq={n}` (HTTP bridge), with synthetic `<canvas>` fallback (`MockBridge`).
   - Shutter flash feedback on capture, relative placement label, lease countdown + `+30m` extend (`⌘E`), Copy Session ID (`⌥⌘C`), and Close (`⌘⌫`).
3. **Empty State (`StudioEmptyState.vue`)**:
   - Quick-create preset cards (`1080p`, `1440p`, `720p`, `Portrait`, `Custom…`), CLI/MCP notice, and Screen Recording + Accessibility readiness pills.
4. **Modals & Popovers**:
   - `CreateDisplayModal.vue`: Interactive morphing `DisplayStageGlyph`, MP badge & orientation swap, preset tiles (`1080p`, `1440p`, `4K`, `720p`, `Portrait`, `Custom`), expandable custom Width×Height drawer with inline validation, Duration picker (`No limit / 30m / 1h / 4h`), and HiDPI toggle.
   - `StreamSettingsPopover.vue`: `15 / 30 / 60 FPS`, Native resolution, Show cursor, Pause/Resume, quick lease renew, Copy ID, Close.
   - `MoveWindowPopover.vue`: Lists movable windows with Accessibility permission banner and one-click move.
   - `PermissionsModal.vue`: Screen Recording & Accessibility status/request/System Settings deep-links, Restart service, persisted **`Appearance (System | Light | Dark)`** and **`Language (System | EN | 中文)`** selectors, and Service Diagnostics.
   - `PopoutPreviewView.vue`: Dedicated route (`/?mode=popout&sessionId=...`) with `Keep on top` floating pin, screenshot, stream settings, and `Show in Studio`.
   - `ConfirmCloseModal.vue`: Confirmation dialog before closing a display.

---

## 6. Brand Icon (`cmd/render-icon/`)

Pure-Go SDF icon generator producing `assets/icon.png` (`1024×1024` sRGB PNG) and `assets/AgentScreen.icns` (`icp4`..`ic10`) featuring an anodized graphite macOS squircle, frosted rear host display plane, and elevated virtual display in brushed aluminum bezel with Optical Cobalt screen (`#5293FF → #183FB2`) and Signal Emerald live LED pip (`#38DBA0`).

---

## 7. Localization (`frontend/src/lib/i18n.ts`)

- 100% key and `{n}` placeholder parity between `EN_MESSAGES` and `ZH_HANS_MESSAGES` (enforced by both `frontend/tests/studio.test.ts` and `scripts/verify-safety.mjs`).
- Runtime language switching (`System | EN | 中文`) works live in-place without reloading.
