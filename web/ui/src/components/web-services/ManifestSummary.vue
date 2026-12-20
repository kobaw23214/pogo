<script setup lang="ts">
import { computed } from "vue";
import { memorySize } from "@/api/webServiceErrors";
import type { UnitManifest } from "@/api/webUnits";
import { commandLine, languageName, startLine } from "./model";
import { useServiceWords } from "./useServiceWords";

/** What the manifest says, a line a thing (ui-details 52): nobody has to read JSON to know how a service is built and started. */
const props = defineProps<{ manifest: UnitManifest }>();
const { say, locale } = useServiceWords();
interface Part { text: string; code?: boolean; dim?: boolean }
const code = (text: string): Part => ({ text, code: true });
const dim = (text: string): Part => ({ text, dim: true });
const plain = (text: string): Part => ({ text });
const number = (value: number) => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 2 }).format(value);
const rows = computed(() => {
  const m = props.manifest, out: { label: string; parts: Part[] }[] = [];
  const step = (label: string, entry: { argv: string[]; workdir?: string }) => out.push({ label, parts: [code(commandLine(entry.argv)), ...(entry.workdir && entry.workdir !== "." ? [dim(say("manifest.inDirAfter", { dir: entry.workdir }))] : [])] });
  out.push({ label: say("manifest.kind"), parts: [plain(languageName(m.profile, m.version))] });
  for (const entry of m.build ?? []) step(say("manifest.build"), entry);
  for (const entry of m.test ?? []) step(say("manifest.test"), entry);
  if (m.artifact) out.push({ label: say("manifest.result"), parts: [code(m.artifact.entry || (m.artifact.include ?? []).join(say("listSeparator")))] });
  out.push({ label: say("manifest.start"), parts: [code(startLine(m))] });
  if (m.health || m.start_timeout_seconds) out.push({ label: say("manifest.health"), parts: [...(m.health ? [code(m.health)] : []), ...(m.start_timeout_seconds ? [dim(`${m.health ? " · " : ""}${say("manifest.waits", { n: m.start_timeout_seconds }, m.start_timeout_seconds)}`)] : [])] });
  const env = m.env ?? [];
  if (env.length) {
    const shown = env.slice(0, 8), parts: Part[] = [];
    shown.forEach((entry, index) => {
      if (index) parts.push(dim(say("listSeparator")));
      parts.push(code(entry.name));
      if (entry.secret) parts.push(dim(say("manifest.secret")));
    });
    if (env.length > shown.length) parts.push(dim(" …"));
    out.push({ label: say("manifest.env"), parts });
  }
  const wants = m.resources;
  if (wants && (wants.cpus || wants.memory_mib || wants.pids)) out.push({ label: say("manifest.resources"), parts: [plain([wants.cpus ? say("overview.cores", { n: number(wants.cpus) }, wants.cpus === 1 ? 1 : 2) : "", wants.memory_mib ? memorySize(wants.memory_mib) : "", wants.pids ? say("manifest.pids", { n: wants.pids }, wants.pids) : ""].filter(Boolean).join(" · "))] });
  return out;
});
</script>

<template>
  <dl class="manifest" data-testid="web-service-manifest">
    <div v-for="(row, index) in rows" :key="index"><dt>{{ row.label }}</dt><dd><template v-for="(part, at) in row.parts" :key="at"><code v-if="part.code">{{ part.text }}</code><span v-else :class="{ dim: part.dim }">{{ part.text }}</span></template></dd></div>
  </dl>
</template>

<style scoped>
.manifest { margin: 0; padding: 6px 16px; overflow: auto; overscroll-behavior: contain; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.manifest > div { display: flex; align-items: center; gap: 8px; min-height: 36px; padding: 6px 0; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); min-width: 0; }
.manifest > div:last-child { border-bottom: 0; }
dt { flex: 0 0 76px; color: var(--el-text-color-secondary); }
dd { flex: 1 1 auto; min-width: 0; margin: 0; overflow-wrap: anywhere; }
code { font: var(--pg-font-note)/var(--pg-line-aux) var(--pg-mono); }
.dim { color: var(--el-text-color-secondary); }
</style>
