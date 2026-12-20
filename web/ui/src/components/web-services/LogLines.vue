<script setup lang="ts">
import type { LogLine } from "./logHighlight";

/**
 * Lines of output as logHighlight.ts reads them (ui-details 51, 52): a line a
 * row, each run of it a span printed as text, in the skin's colours. A line
 * that has not changed is not drawn again as the output grows (v-memo).
 * `found` and `at` are the ids of lines a search marks; `masked` is what is
 * said where the platform hid a secret's value; `nowrap` keeps a line on one
 * row, for an excerpt that scrolls sideways.
 */
defineProps<{ lines: readonly LogLine[]; found?: ReadonlySet<number>; at?: number; masked?: string; nowrap?: boolean }>();
</script>

<template>
  <div v-for="line in lines" :key="line.id" v-memo="[line, found?.has(line.id) ?? false, at === line.id, masked, nowrap]" class="line" :class="{ found: found?.has(line.id), at: at === line.id, nowrap }" :data-line="line.id"><span v-for="(part, index) in line.spans" :key="index" :class="part.cls || undefined" :data-note="part.masked ? masked : undefined">{{ part.text }}</span></div>
</template>

<style scoped>
.line { min-height: 1.25rem; white-space: pre-wrap; overflow-wrap: anywhere; tab-size: 4; }
.line.nowrap { white-space: pre; overflow-wrap: normal; min-height: 1.125rem; }

/* What a line says (logHighlight.ts): times, threads and loggers and a stack's frames set back; levels, exceptions and results in the status colours. */
.c-time, .c-meta, .c-dim { color: var(--el-text-color-secondary); }
.c-err { color: var(--pg-danger-text); }
.c-warn { color: var(--pg-warning-text); }
.c-ok { color: var(--pg-success-text); }
.c-path { color: var(--pg-ansi-blue); }
.b { font-weight: 600; }

/* What a program asked for with escape codes: the skin's sixteen colours, a background as a tint of its colour. */
.a-dim { color: var(--el-text-color-secondary); }
.a-f0 { color: var(--pg-ansi-black); }
.a-f1 { color: var(--pg-ansi-red); }
.a-f2 { color: var(--pg-ansi-green); }
.a-f3 { color: var(--pg-ansi-yellow); }
.a-f4 { color: var(--pg-ansi-blue); }
.a-f5 { color: var(--pg-ansi-magenta); }
.a-f6 { color: var(--pg-ansi-cyan); }
.a-f7 { color: var(--pg-ansi-white); }
.a-f8 { color: var(--pg-ansi-bright-black); }
.a-f9 { color: var(--pg-ansi-bright-red); }
.a-f10 { color: var(--pg-ansi-bright-green); }
.a-f11 { color: var(--pg-ansi-bright-yellow); }
.a-f12 { color: var(--pg-ansi-bright-blue); }
.a-f13 { color: var(--pg-ansi-bright-magenta); }
.a-f14 { color: var(--pg-ansi-bright-cyan); }
.a-f15 { color: var(--pg-ansi-bright-white); }
.a-b0 { background: color-mix(in srgb, var(--pg-ansi-black) 14%, transparent); }
.a-b1 { background: color-mix(in srgb, var(--pg-ansi-red) 18%, transparent); }
.a-b2 { background: color-mix(in srgb, var(--pg-ansi-green) 18%, transparent); }
.a-b3 { background: color-mix(in srgb, var(--pg-ansi-yellow) 18%, transparent); }
.a-b4 { background: color-mix(in srgb, var(--pg-ansi-blue) 18%, transparent); }
.a-b5 { background: color-mix(in srgb, var(--pg-ansi-magenta) 18%, transparent); }
.a-b6 { background: color-mix(in srgb, var(--pg-ansi-cyan) 18%, transparent); }
.a-b7 { background: color-mix(in srgb, var(--pg-ansi-white) 14%, transparent); }
.a-b8 { background: color-mix(in srgb, var(--pg-ansi-bright-black) 14%, transparent); }
.a-b9 { background: color-mix(in srgb, var(--pg-ansi-bright-red) 18%, transparent); }
.a-b10 { background: color-mix(in srgb, var(--pg-ansi-bright-green) 18%, transparent); }
.a-b11 { background: color-mix(in srgb, var(--pg-ansi-bright-yellow) 18%, transparent); }
.a-b12 { background: color-mix(in srgb, var(--pg-ansi-bright-blue) 18%, transparent); }
.a-b13 { background: color-mix(in srgb, var(--pg-ansi-bright-magenta) 18%, transparent); }
.a-b14 { background: color-mix(in srgb, var(--pg-ansi-bright-cyan) 18%, transparent); }
.a-b15 { background: color-mix(in srgb, var(--pg-ansi-bright-white) 14%, transparent); }
/* A word on a colour of its own (a badge) is the skin's strongest text there. */
.a-on { color: var(--el-text-color-primary); }
.a-inv { background: color-mix(in srgb, currentColor 18%, transparent); }
.a-i { font-style: italic; }
.a-u { text-decoration: underline; }
.a-s { text-decoration: line-through; }
.a-us { text-decoration: underline line-through; }

/* Said, not copied: what stands for a secret's value is the platform's. */
.masked { color: var(--el-text-color-secondary); }
.masked::after { content: attr(data-note); }
.found { background: color-mix(in srgb, var(--el-color-warning) 16%, transparent); }
.at { background: color-mix(in srgb, var(--el-color-warning) 34%, transparent); }
@media (forced-colors: active) { .found, .at { forced-color-adjust: none; background: Highlight; color: HighlightText; } .found span, .at span { color: inherit; } }
</style>
