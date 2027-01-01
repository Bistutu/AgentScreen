<script lang="ts">
let nextMarkInstanceId = 0;
</script>

<script setup lang="ts">
withDefaults(
  defineProps<{
    size?: number;
  }>(),
  { size: 28 }
);

const instanceId = ++nextMarkInstanceId;
const gradIdBg = `as-mark-bg-${instanceId}`;
const gradIdFg = `as-mark-fg-${instanceId}`;
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 32 32"
    fill="none"
    xmlns="http://www.w3.org/2000/svg"
    class="shrink-0"
    aria-hidden="true"
  >
    <defs>
      <linearGradient :id="gradIdBg" x1="0" y1="0" x2="32" y2="32" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#292E3B" />
        <stop offset="100%" stop-color="#12141C" />
      </linearGradient>
      <linearGradient :id="gradIdFg" x1="11" y1="13" x2="27" y2="24" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#5999FF" />
        <stop offset="100%" stop-color="#245CDB" />
      </linearGradient>
    </defs>
    <rect
      x="0.5"
      y="0.5"
      width="31"
      height="31"
      rx="7.5"
      :fill="`url(#${gradIdBg})`"
      stroke="rgba(255,255,255,0.16)"
      stroke-width="1"
    />
    <rect
      x="5.5"
      y="7.8"
      width="14.5"
      height="9.8"
      rx="2.4"
      fill="rgba(255,255,255,0.10)"
      stroke="rgba(255,255,255,0.34)"
      stroke-width="1"
    />
    <g filter="drop-shadow(0px 1.2px 2.2px rgba(0,0,0,0.45))">
      <rect
        x="11.5"
        y="13.8"
        width="15.2"
        height="10.4"
        rx="2.6"
        :fill="`url(#${gradIdFg})`"
        stroke="rgba(255,255,255,0.85)"
        stroke-width="1.15"
      />
      <circle cx="24" cy="16.5" r="1.65" fill="#33D499" />
    </g>
  </svg>
</template>
