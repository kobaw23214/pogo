<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base";
import ThemePicker from "@/components/ThemePicker.vue";
import NotificationSettings from "@/components/NotificationSettings.vue";
import type { ComponentVersion } from "@/api/client";
import { formatMoment } from "@/agent/timeText";
import { LOCALE_LABELS, SUPPORTED_LOCALES, setLocale, type Locale } from "@/i18n";
const props = withDefaults(defineProps<{
  /** Omitted on My account, where the existing preferences stay together. */
  section?: 'appearance' | 'notify' | 'about';
  buildVersion?: string;
  buildCommit?: string;
  buildTime?: string;
  componentVersions?: ComponentVersion[];
}>(), { buildVersion: "", buildCommit: "", buildTime: "" });
const { t: tr, locale } = useI18n();
// Stable component identifiers, independent of Compose's project and replica suffixes.
const components = new Map([
  ["app", { label: "studioShell.app", name: "pogo-base" }],
  ["worker", { label: "studioShell.browser", name: "pogo-browser" }],
  ["office", { label: "studioShell.office", name: "pogo-office" }],
  ["web-gateway", { label: "studioShell.gateway", name: "pogo-web-gateway" }],
  ["web-runner", { label: "studioShell.runner", name: "pogo-web-runner" }],
  ["web-deps", { label: "studioShell.dependencies", name: "pogo-web-deps" }],
  ["web-egress", { label: "studioShell.egress", name: "pogo-web-egress" }],
  ["plugin-runtime", { label: "pluginCenter.title", name: "pogo-plugin-runtime" }],
]);
const versions = computed(() => {
  const entries = props.componentVersions ?? [];
  if (!entries.length) return [];
  const app = entries.find(entry => entry.role === "app");
  return [
    { role: "app", version: props.buildVersion, image_id: app?.image_id },
    ...entries.filter(entry => entry.role !== "app"),
  ].map(entry => ({ ...entry, component: components.get(entry.role) }));
});
const showImageID = computed(() => versions.value.some(entry => entry.image_id));
const buildTip = computed(() => {
  const time = Date.parse(props.buildTime);
  return Number.isFinite(time)
    ? tr('studioShell.versionBuiltAt', { time: formatMoment(time, locale.value) })
    : null;
});
</script>

<template>
  <section v-if="!props.section || props.section === 'appearance'" class="preferences" :aria-label="tr('studioManagement.text500')">
    <div class="preferences-copy"><h2>{{ tr('studioManagement.text500') }}</h2><p>{{ tr('studioManagement.text501') }}</p></div>
    <div class="preference-control"><span>{{ tr('studioManagement.text502') }}</span><ThemePicker placement="bottom-start" /></div>
    <div class="preference-control">
      <label for="studio-language">{{ tr('studioManagement.text503') }}</label>
      <select id="studio-language" :value="locale" @change="setLocale(($event.target as HTMLSelectElement).value as Locale)">
        <option v-for="language in SUPPORTED_LOCALES" :key="language" :value="language">{{ LOCALE_LABELS[language] }}</option>
      </select>
    </div>
  </section>
  <div v-if="!props.section || props.section === 'notify'" class="preferences-notify"><NotificationSettings /></div>
  <section v-if="(!props.section || props.section === 'about') && props.buildVersion" class="preferences-about" :aria-label="tr('studioShell.about')">
    <h2>{{ tr('studioShell.about') }}</h2>
    <table v-if="versions.length" class="component-versions" :aria-label="tr('studioShell.componentVersions')">
      <thead>
        <tr>
          <th scope="col">{{ tr('studioShell.component') }}</th>
          <th scope="col">{{ tr('studioShell.version') }}</th>
          <th v-if="showImageID" scope="col" class="image-column">{{ tr('studioShell.imageId') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="entry in versions" :key="entry.role">
          <th scope="row">
            {{ entry.component ? tr(entry.component.label) : entry.role }}
            <code v-if="entry.component" class="component-name">{{ entry.component.name }}</code>
          </th>
          <td>
            <span v-tip="entry.role === 'app' ? buildTip : null" class="build-version">{{ entry.version }}</span>
            <span v-if="entry.role === 'app' && props.buildCommit" class="build-commit">{{ tr('studioShell.versionCommit') }} {{ props.buildCommit }}</span>
          </td>
          <td v-if="showImageID"><code>{{ entry.image_id || '—' }}</code></td>
        </tr>
      </tbody>
    </table>
    <dl v-else class="build-info">
      <dt>{{ tr('studioShell.version') }}</dt>
      <dd>
        <span v-tip="buildTip" class="build-version">{{ props.buildVersion }}</span>
        <span v-if="props.buildCommit" class="build-commit"><span class="pg-sr-only">{{ tr('studioShell.versionCommit') }} </span>{{ props.buildCommit }}</span>
      </dd>
    </dl>
  </section>
</template>

<style scoped>
/* The band runs the page's width; what is in it stops at 968, the width of
   the other configuration pages (settings/configPanels.scss .cfg-page). On a
   1440 window the skin and language controls stood 900px to the right of the
   words that name them. */
.preferences{display:flex;align-items:center;flex-wrap:wrap;gap:20px 32px;padding:22px max(24px,calc(100% - 968px)) 22px 24px;border-bottom:1px solid var(--el-border-color-lighter);background:var(--el-bg-color)}
.preferences-copy{flex:1 1 240px}.preferences-copy h2,.preferences-about h2{font-size:0.875rem;font-weight:600;margin:0 0 6px}.preferences-copy p{margin:0;color:var(--el-text-color-secondary);font-size:0.75rem}
.preference-control{display:flex;align-items:center;gap:12px;font-size:0.75rem;color:var(--el-text-color-regular)}
select{font:inherit;color:var(--el-text-color-primary);border:1px solid var(--el-border-color);border-radius:var(--pg-radius-control);background:var(--el-bg-color);padding:7px 10px;min-width:96px}
select:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:3px}
.preferences-notify{padding:20px 24px}
.preferences-about{padding:20px 24px;border-top:1px solid var(--el-border-color-lighter)}
.build-info{display:flex;align-items:baseline;flex-wrap:wrap;gap:8px 12px;margin:12px 0 0;font-size:var(--pg-font-aux);line-height:var(--pg-line-aux);color:var(--el-text-color-regular)}
.build-info dt{color:var(--el-text-color-secondary)}
.build-info dd{display:flex;align-items:baseline;flex-wrap:wrap;gap:8px;margin:0}
.build-version{font-variant-numeric:tabular-nums}
.build-commit{font-size:var(--pg-font-note);line-height:var(--pg-line-note);color:var(--el-text-color-secondary)}
.component-versions{width:100%;max-width:920px;table-layout:fixed;border-collapse:collapse;margin-top:12px;font-size:var(--pg-font-aux);line-height:var(--pg-line-aux);text-align:start;overflow-wrap:anywhere}
.component-versions th,.component-versions td{padding:12px 12px 12px 0;border-bottom:1px solid var(--el-border-color-lighter);text-align:start;font-weight:400}
.component-versions th:last-child,.component-versions td:last-child{padding-right:0}
.component-versions .image-column{width:24%;min-width:12ch}
.component-versions thead th{color:var(--el-text-color-secondary);padding-block:8px}
.component-versions tbody th{font-weight:500}
.component-versions code,.component-versions .build-version{font-family:var(--pg-mono)}
.component-versions code{font-size:var(--pg-font-note);color:var(--el-text-color-regular)}
.component-versions .component-name,.component-versions .build-commit{display:block;margin-top:2px;font-weight:400;color:var(--el-text-color-secondary)}
@media(max-width:520px){.component-versions .image-column{width:13ch}.component-versions th,.component-versions td{padding-right:6px}}
@media(max-width:720px){.preferences-notify,.preferences-about{padding:16px 14px}.preferences{padding:18px 14px;gap:14px 24px}.preferences-copy{flex-basis:100%}}
</style>
