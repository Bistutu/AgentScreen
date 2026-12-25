# AgentScreen Interface & Motion Design System

Unified design engineering & motion contract shared across AgentScreen's **macOS Studio Monolith** (`Sources/AgentScreen/`, visual color tokens in `docs/DESIGN_SYSTEM.md`) and **Bilingual Web Site** (`site/`). Distilled from Emil Kowalski (`emilkowalski/skills`), Vercel Web Interface Guidelines (`vercel-labs/web-interface-guidelines`), Impeccable (`pbakaus/impeccable`), and Jakub Krehel (`jakubkrehel/skills`).

---

## 1. Surface Modes & Product Token Architecture

Following the **"1 universal motion/interaction contract + per-surface visual tokens"** pattern:

| Surface | Mode | Visual Tokens | Design Priority |
| --- | --- | --- | --- |
| **macOS Studio & Pop-Out Preview** (`Sources/AgentScreen/`) | **Operate** | Adaptive Light/Dark **Optical Cobalt** (`StudioPalette` in `ColorTokens.swift` & `docs/DESIGN_SYSTEM.md`) | Native macOS trust, borderless resting toolbar icons, critically damped `< 300ms` springs, strict `accessibilityReduceMotion` & `agentScreenAnimationsEnabled` |
| **Web Landing Page** (`site/index.html`, `site/zh/index.html`) | **Persuade** | Obsidian-Graphite + Crisp Mint (`#090D11`–`#1F2935`, `#8CECC0` in `site/styles.css`) | Confident typographic hierarchy, architectural dual-display topology stage, interactive CLI console, scannable telemetry & honest platform matrix |
| **Web FAQ & Troubleshooting** (`site/faq.html`, `site/zh/faq.html`) | **Read** | Same obsidian web tokens | Maximum scan speed, instant search/filter with live counter, crisp inline code pills, interruptible disclosures |

---

## 2. Web Surface & Color Ladder (`site/styles.css`)

- **Canvas → Interactive Surfaces**: `--bg: #090D11` → `--bg-recessed: #0D1218` → `--surface: #121820` → `--surface-elevated: #18202A` → `--surface-interactive: #1F2935`.
- **Translucent Hairlines & Top Catchlight**: `--border-subtle: rgba(235, 245, 248, 0.07)`, `--border: rgba(235, 245, 248, 0.11)`, `--border-hover: rgba(235, 245, 248, 0.20)`, `--specular-top: inset 0 1px 0 rgba(255, 255, 255, 0.07)`.
- **WCAG AA+ Ink Hierarchy**: Primary `#EDF4F5` (`> 16:1`), Secondary `#96ACB4` (`> 7.4:1`), Tertiary/Placeholder `#768D97` (`≥ 4.6:1`), Accent Mint `#8CECC0` with Ink `#07130E` (`> 13.5:1`), Warning `#F2BE85`, Danger `#F57373`.
- **macOS Adaptive Tokens**: Defined in `Sources/AgentScreen/DesignSystem/ColorTokens.swift` and `docs/DESIGN_SYSTEM.md` (verified programmatically for WCAG 2.1 AA in `DesignSystemAndLocalizationTests`).

---

## 3. Geometry, Concentric Radii & Typography

- **Concentric Border-Radius Equation**: `outerRadius = innerRadius + padding (+ borderWidth)` (always `.continuous` squircles on macOS: `StudioRadius.card (16) - StudioRadius.stageInset (6) == StudioRadius.stage (10)`).
- **Tabular Numerals Everywhere Telemetry Lives**: `font-variant-numeric: tabular-nums` (web) / `.monospacedDigit()` (SwiftUI) on resolutions, FPS, countdowns, latency benchmarks, and display counts.
- **Bilingual CJK (`zh-Hans`)**: Web font stack includes `'Noto Sans CJK SC', 'Source Han Sans SC', 'PingFang SC', 'Hiragino Sans GB', 'Noto Sans SC', 'Microsoft YaHei'` with `:lang(zh)` softened headline tracking (`-0.01em`, leading `1.26`) and relaxed body leading (`1.75`). Global `:not(pre) > code` pill styling across all pages.

---

## 4. Universal Motion & Interruptibility Contract

1. **Zero animation on high-frequency / keyboard-initiated actions** (`⌘1`–`⌘6`, `⌘N`, arrow keys).
2. **Operate-mode UI stays `≤ 300ms`**; exits are shorter and smaller than enters.
3. **No `ease-in` on UI**, **no `scale(0)` entrances** (except contextual icon crossfade `0.25 → 1` with `blur 4px → 0`), **no `transition: all`**, **no `@keyframes` on interruptible toggles**.
4. **GPU-composited properties only** (`transform`, `opacity`; plus `grid-template-rows` accordions and `≤ 4px` icon crossfade blur). Never animate live video `LiveDisplaySurfaceView` bounds (`.transaction { $0.animation = nil }`).
5. **Tactile press**: `scale(0.97)` over `140–150ms` `ease-out` on pointer-down across both macOS (`MotionTokens.press` / `StudioTactileButtonStyle`) and web (`:not(:disabled):active`).
6. **Critically damped springs (`bounce: 0`)** by default (`MotionTokens.snappy` `0.22s`, `smooth` `0.28s`, `gentle` `0.30s`), `120ms` `ease-out` hovers (`MotionTokens.hover`), and Sonner-style asymmetric `floatingTransition`.
7. **Reduced Motion (`prefers-reduced-motion: reduce` / `accessibilityReduceMotion`)**: Remove movement, scale, blur, and stagger while preserving opacity/color feedback (`120–150ms`) and focus rings.

---

## 5. Anti-AI-Slop & Engineering Floor Checklist

- [x] Borderless-at-rest desktop toolbar icon buttons with `120ms` smooth hover fills and tactile press.
- [x] Zero horizontal lurch on `StudioTopBar` centered `Stage / Wall` switcher; `WallDisplayTile` name priority (`ViewThatFits` metadata).
- [x] Root-mounted toast (`DashboardView`) so Empty, Stage, and Wall states all display toasts.
- [x] `StudioTextField` renders fill + border in `.background` (never `.overlay` over `.plain` `TextField` — prevents macOS 14 `FB12873287` click deadzones).
- [x] Native VoiceOver semantics on segmented controls (`.accessibilityElement(children: .contain)`) and switches (`.accessibilityRepresentation` with `.toggleStyle(.switch)`).
- [x] Zero inline `style="..."` hacks, zero blurred neon orbs, zero meaningless `01 / 02 / 03` eyebrows, zero scroll-fade gimmicks, `≥ 3:1` `:focus-visible` rings, and `320px`+ zero-overflow mobile parity.
