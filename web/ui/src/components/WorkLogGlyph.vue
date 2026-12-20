<script setup lang="ts">
import type { ToolGlyphKind } from "@/agent/toolPresentation";
import { Monitor, Plug, Skill, Sparkles, Tool } from "@/components/icons/lineIcons";
/**
 * Shared semantic glyphs for tool headers and the work log's rail.
 *
 * Inline SVG rather than the Element Plus set: EP has no terminal and no
 * file-diff metaphor at all (Monitor and EditPen are the weak stand-ins), and
 * mixing two icon families in one rail reads as a mistake. These follow
 * the lucide stroke idiom (24×24 viewBox, stroke 2, round caps), which is also
 * what the EP icons roughly draw at, so the rail stays coherent.
 *
 * Colour is the row's category channel — set from the outside, on the node;
 * the glyph itself only ever draws currentColor. Shape is the other half of
 * the encoding: colour is never the only thing telling rows apart (WCAG 1.4.1).
 *
 * Four of them are the icon family's own (icons/lineIcons.ts), so that one
 * thing is one drawing wherever it shows: MCP is the plug of the Studio rail
 * and the slash menu; a skill is the box of the slash menu; a task handed to
 * another Agent is the sparkle of the card that asked about it; a tool call
 * of no kind drawn here is the wrench of that card and of a content block.
 * The skill was a four-point star here, which is what marks an Agent
 * (icons/meanings.test.ts).
 */
const props = defineProps<{
  kind: ToolGlyphKind;
}>();
/** The kinds this file draws itself. */
const OWN: ReadonlySet<ToolGlyphKind> = new Set(["thinking", "explore", "command", "change", "read", "list", "browser", "office", "todo", "shortcut", "service", "build", "test", "propose", "failed", "background"]);
</script>

<template>
  <Plug v-if="props.kind === 'mcp'" class="glyph" />
  <Monitor v-else-if="props.kind === 'computer'" class="glyph" />
  <Skill v-else-if="props.kind === 'skill'" class="glyph" />
  <Sparkles v-else-if="props.kind === 'subagent'" class="glyph" />
  <Tool v-else-if="!OWN.has(props.kind)" class="glyph" />
  <svg
    v-else
    class="glyph"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <!-- thinking: a lightbulb — "an idea took time" -->
    <template v-if="props.kind === 'thinking'">
      <path d="M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5" />
      <path d="M9 18h6" />
      <path d="M10 22h4" />
    </template>
    <!-- explore: a magnifier — the zero-ambiguity search metaphor -->
    <template v-else-if="props.kind === 'explore'">
      <circle cx="11" cy="11" r="8" />
      <path d="m21 21-4.3-4.3" />
    </template>
    <!-- command: a terminal window — a prompt in a frame, so it reads as an icon, not as part of the command beside it -->
    <template v-else-if="props.kind === 'command'">
      <rect x="3" y="4" width="18" height="16" rx="2.5" />
      <path d="m7.5 9.5 2.5 2.5-2.5 2.5" />
      <path d="M12.5 14.5h4" />
    </template>
    <!-- change: a pencil — "this file was edited" -->
    <template v-else-if="props.kind === 'change'">
      <path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z" />
      <path d="m15 5 4 4" />
    </template>
    <template v-else-if="props.kind === 'read'">
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z" />
      <path d="M14 2v6h6M8 13h8M8 17h6" />
    </template>
    <template v-else-if="props.kind === 'list'">
      <path d="M3 7V5a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" />
      <path d="M7 11h10M7 15h7" />
    </template>
    <template v-else-if="props.kind === 'browser'">
      <rect x="2" y="3" width="20" height="18" rx="2" />
      <path d="M2 8h20M6 5.5h.01M10 5.5h.01M8 12l-3 3 3 3M16 12l3 3-3 3" />
    </template>
    <template v-else-if="props.kind === 'office'">
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8ZM14 2v6h6" />
      <path d="M8 12h8v7H8ZM8 15.5h8M12 12v7" />
    </template>
    <template v-else-if="props.kind === 'todo'">
      <path d="m3 6 2 2 3-4M11 6h10M3 13h5M11 13h10M3 20h5M11 20h10" />
    </template>
    <template v-else-if="props.kind === 'shortcut'">
      <path d="m10 13 4-4M8 16l-1 1a4 4 0 0 1-6-6l5-5a4 4 0 0 1 6 0M12 18a4 4 0 0 0 6 0l5-5a4 4 0 0 0-6-6l-1 1" transform="translate(0 -1)" />
    </template>
    <!-- A Web service's steps (boards 54, 56): the service is a rack of two, a build its box, a test a tick,
         a version proposed an arrow going up; a step that did not pass is a circle with a cross. -->
    <template v-else-if="props.kind === 'service'">
      <rect x="3.5" y="4" width="17" height="7" rx="2" />
      <rect x="3.5" y="13" width="17" height="7" rx="2" />
      <path d="M7.5 7.5h.01M7.5 16.5h.01M11 7.5h5M11 16.5h5" />
    </template>
    <template v-else-if="props.kind === 'build'">
      <path d="M4 8h16v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1z" />
      <path d="M3 4h18v4H3zM10 12h4" />
    </template>
    <template v-else-if="props.kind === 'test'">
      <path d="M5 12.5l4.5 4.5L19 7.5" />
    </template>
    <template v-else-if="props.kind === 'propose'">
      <path d="M12 19V5M5 12l7-7 7 7" />
    </template>
    <template v-else-if="props.kind === 'failed'">
      <circle cx="12" cy="12" r="8.5" />
      <path d="M9.5 9.5l5 5M14.5 9.5l-5 5" />
    </template>
    <template v-else-if="props.kind === 'background'">
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v5l3 2" />
    </template>
  </svg>
</template>

<style scoped>
.glyph {
  display: block;
  width: 100%;
  height: 100%;
}
</style>
