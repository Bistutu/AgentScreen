<script setup lang="ts">
export type StudioIconName =
  | "sidebar"
  | "stage"
  | "wall"
  | "camera"
  | "moveWindow"
  | "popout"
  | "popin"
  | "sliders"
  | "gear"
  | "plus"
  | "check"
  | "copy"
  | "trash"
  | "clock"
  | "warning"
  | "pin"
  | "pinFill"
  | "pause"
  | "play"
  | "rotate"
  | "refresh"
  | "terminal"
  | "external"
  | "xmark"
  | "chevronUpDown"
  | "sun"
  | "moon"
  | "system"
  | "record"
  | "accessibility"
  | "boltSlash"
  | "download"
  | "clipboard"
  | "window"
  | "globe"
  | "checkCircle";

withDefaults(
  defineProps<{
    name: StudioIconName;
    size?: number;
    strokeWidth?: number;
  }>(),
  {
    size: 14,
    strokeWidth: 1.7,
  }
);
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 16 16"
    fill="none"
    xmlns="http://www.w3.org/2000/svg"
    class="shrink-0"
    aria-hidden="true"
  >
    <template v-if="name === 'sidebar'">
      <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="2" stroke="currentColor" :stroke-width="strokeWidth" />
      <line x1="5.75" y1="2.75" x2="5.75" y2="13.25" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'stage'">
      <rect x="1.75" y="3" width="12.5" height="10" rx="2" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'wall'">
      <rect x="2" y="2" width="5" height="5" rx="1.2" stroke="currentColor" :stroke-width="strokeWidth" />
      <rect x="9" y="2" width="5" height="5" rx="1.2" stroke="currentColor" :stroke-width="strokeWidth" />
      <rect x="2" y="9" width="5" height="5" rx="1.2" stroke="currentColor" :stroke-width="strokeWidth" />
      <rect x="9" y="9" width="5" height="5" rx="1.2" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'camera'">
      <path d="M2.25 5.25A1.5 1.5 0 0 1 3.75 3.75h1.5l1-1.5h3.5l1 1.5h1.5a1.5 1.5 0 0 1 1.5 1.5v6.5a1.5 1.5 0 0 1-1.5 1.5h-8.5a1.5 1.5 0 0 1-1.5-1.5v-6.5Z" stroke="currentColor" :stroke-width="strokeWidth" stroke-linejoin="round" />
      <circle cx="8" cy="8.4" r="2.2" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'moveWindow'">
      <rect x="1.75" y="2.5" width="8.5" height="6.5" rx="1.4" stroke="currentColor" :stroke-width="strokeWidth" />
      <rect x="5.75" y="7" width="8.5" height="6.5" rx="1.4" fill="var(--surface-elevated, transparent)" stroke="currentColor" :stroke-width="strokeWidth" />
      <line x1="5.75" y1="9.25" x2="14.25" y2="9.25" stroke="currentColor" stroke-width="1.2" />
    </template>
    <template v-else-if="name === 'popout'">
      <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.8" stroke="currentColor" :stroke-width="strokeWidth" />
      <rect x="7.75" y="7.25" width="4.5" height="3.8" rx="0.8" fill="currentColor" />
      <path d="M4.5 5.5L7 8M7 8H5.2M7 8V6.2" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'popin'">
      <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.8" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M11 5.5L6.5 10M6.5 10H9.5M6.5 10V7" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'sliders'">
      <line x1="2.25" y1="4.25" x2="13.75" y2="4.25" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
      <line x1="2.25" y1="8" x2="13.75" y2="8" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
      <line x1="2.25" y1="11.75" x2="13.75" y2="11.75" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
      <circle cx="5.5" cy="4.25" r="1.4" fill="currentColor" />
      <circle cx="10.5" cy="8" r="1.4" fill="currentColor" />
      <circle cx="6.5" cy="11.75" r="1.4" fill="currentColor" />
    </template>
    <template v-else-if="name === 'gear'">
      <circle cx="8" cy="8" r="2.2" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M8 1.9v1.5M8 12.6v1.5M14.1 8h-1.5M3.4 8H1.9M12.3 3.7l-1.06 1.06M4.76 11.24L3.7 12.3M12.3 12.3l-1.06-1.06M4.76 4.76L3.7 3.7" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
      <circle cx="8" cy="8" r="4.5" stroke="currentColor" stroke-width="1.2" opacity="0.55" />
    </template>
    <template v-else-if="name === 'plus'">
      <path d="M8 3.25v9.5M3.25 8h9.5" stroke="currentColor" :stroke-width="strokeWidth + 0.25" stroke-linecap="round" />
    </template>
    <template v-else-if="name === 'check'">
      <path d="M3.25 8.5L6.5 11.75L12.75 4.75" stroke="currentColor" :stroke-width="strokeWidth + 0.2" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'checkCircle'">
      <circle cx="8" cy="8" r="6" fill="currentColor" fill-opacity="0.18" stroke="currentColor" :stroke-width="1.3" />
      <path d="M5.4 8.2L7.2 10L10.7 6.2" stroke="currentColor" :stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'copy'">
      <rect x="5.5" y="5.5" width="7.75" height="7.75" rx="1.5" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M10.5 5.5V4.25A1.5 1.5 0 0 0 9 2.75H4.25a1.5 1.5 0 0 0-1.5 1.5V9a1.5 1.5 0 0 0 1.5 1.5H5.5" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'trash'">
      <path d="M3 4.5h10M6.25 4.5V3a.75.75 0 0 1 .75-.75h2a.75.75 0 0 1 .75.75v1.5M4.5 4.5l.65 8.1a1.4 1.4 0 0 0 1.4 1.3h2.9a1.4 1.4 0 0 0 1.4-1.3l.65-8.1" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'clock'">
      <circle cx="8" cy="8" r="6" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M8 4.75V8l2.25 1.5" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'warning'">
      <path d="M7.14 2.7a1 1 0 0 1 1.72 0l5.2 9A1 1 0 0 1 13.2 13.2H2.8a1 1 0 0 1-.86-1.5l5.2-9Z" stroke="currentColor" :stroke-width="strokeWidth" stroke-linejoin="round" />
      <line x1="8" y1="6.25" x2="8" y2="9.1" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
      <circle cx="8" cy="11.1" r="0.75" fill="currentColor" />
    </template>
    <template v-else-if="name === 'pin'">
      <path d="M6.2 2.5h3.6l-.5 3.6 2.2 2v1.2H8.5v4.2L8 14.5l-.5-1V9.3H4.5V8.1l2.2-2-.5-3.6Z" stroke="currentColor" :stroke-width="1.35" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'pinFill'">
      <path d="M5.8 2.2h4.4l-.6 3.8 2.4 2.1v1.4H8.6v4.1L8 14.6l-.6-1V9.5H4V8.1l2.4-2.1-.6-3.8Z" fill="currentColor" />
    </template>
    <template v-else-if="name === 'pause'">
      <rect x="4" y="3" width="2.8" height="10" rx="0.9" fill="currentColor" />
      <rect x="9.2" y="3" width="2.8" height="10" rx="0.9" fill="currentColor" />
    </template>
    <template v-else-if="name === 'play'">
      <path d="M4.5 3.2a.75.75 0 0 1 1.13-.65l7.4 4.8a.75.75 0 0 1 0 1.3l-7.4 4.8a.75.75 0 0 1-1.13-.65V3.2Z" fill="currentColor" />
    </template>
    <template v-else-if="name === 'rotate'">
      <rect x="2.25" y="5.75" width="7.5" height="5.5" rx="1.2" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M10.5 3.25a3.5 3.5 0 0 1 3.25 3.5v.5M12.2 5.9l1.55 1.45L15 5.8" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'refresh'">
      <path d="M13 8a5 5 0 1 1-1.35-3.42L13 6" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
      <path d="M13 2.75V6H9.75" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'terminal'">
      <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.8" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M4.75 6.25L7 8l-2.25 1.75M8.25 9.75h2.75" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'external'">
      <rect x="2.25" y="3.75" width="10" height="10" rx="1.6" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M7.5 8.5L13.25 2.75M9.5 2.75h3.75V6.5" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'xmark'">
      <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" />
    </template>
    <template v-else-if="name === 'chevronUpDown'">
      <path d="M5.25 6.25L8 3.5l2.75 2.75M5.25 9.75L8 12.5l2.75-2.75" stroke="currentColor" :stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'sun'">
      <circle cx="8" cy="8" r="2.8" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M8 1.9v1.5M8 12.6v1.5M14.1 8h-1.5M3.4 8H1.9M12.3 3.7l-1.06 1.06M4.76 11.24L3.7 12.3M12.3 12.3l-1.06-1.06M4.76 4.76L3.7 3.7" stroke="currentColor" :stroke-width="1.4" stroke-linecap="round" />
    </template>
    <template v-else-if="name === 'moon'">
      <path d="M12.6 9.85A5.25 5.25 0 0 1 6.15 3.4a5.25 5.25 0 1 0 6.45 6.45Z" stroke="currentColor" :stroke-width="strokeWidth" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'system'">
      <circle cx="8" cy="8" r="5.6" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M8 2.4a5.6 5.6 0 0 1 0 11.2V2.4Z" fill="currentColor" />
    </template>
    <template v-else-if="name === 'record'">
      <circle cx="8" cy="8" r="5.6" stroke="currentColor" :stroke-width="strokeWidth" />
      <circle cx="8" cy="8" r="2.4" fill="currentColor" />
    </template>
    <template v-else-if="name === 'accessibility'">
      <circle cx="8" cy="8" r="5.8" stroke="currentColor" :stroke-width="strokeWidth" />
      <circle cx="8" cy="4.9" r="0.9" fill="currentColor" />
      <path d="M4.8 7h6.4M8 7v2.4l-1.6 2.8M8 9.4l1.6 2.8" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'boltSlash'">
      <path d="M9.3 2.2L4.2 8.4h3.2l-.7 5.4 5.1-6.2H8.6l.7-5.4Z" stroke="currentColor" :stroke-width="1.4" stroke-linejoin="round" />
      <line x1="2.5" y1="2.5" x2="13.5" y2="13.5" stroke="currentColor" :stroke-width="1.4" stroke-linecap="round" />
    </template>
    <template v-else-if="name === 'download'">
      <path d="M8 2.75v7.5M5 7.5L8 10.5l3-3M2.75 11.5v1.25a1 1 0 0 0 1 1h8.5a1 1 0 0 0 1-1V11.5" stroke="currentColor" :stroke-width="strokeWidth" stroke-linecap="round" stroke-linejoin="round" />
    </template>
    <template v-else-if="name === 'clipboard'">
      <rect x="3.5" y="3.5" width="9" height="10.25" rx="1.4" stroke="currentColor" :stroke-width="strokeWidth" />
      <path d="M6 3.5V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v.75" stroke="currentColor" :stroke-width="strokeWidth" />
    </template>
    <template v-else-if="name === 'window'">
      <rect x="2" y="3" width="12" height="10" rx="1.6" stroke="currentColor" :stroke-width="strokeWidth" />
      <line x1="2" y1="5.75" x2="14" y2="5.75" stroke="currentColor" stroke-width="1.2" />
    </template>
    <template v-else-if="name === 'globe'">
      <circle cx="8" cy="8" r="5.6" stroke="currentColor" :stroke-width="strokeWidth" />
      <ellipse cx="8" cy="8" rx="2.4" ry="5.6" stroke="currentColor" stroke-width="1.3" />
      <line x1="2.4" y1="8" x2="13.6" y2="8" stroke="currentColor" stroke-width="1.3" />
    </template>
  </svg>
</template>
