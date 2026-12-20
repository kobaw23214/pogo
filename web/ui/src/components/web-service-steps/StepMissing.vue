<script setup lang="ts">
import { computed, inject, ref } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import type { BriefMissing, BuildBrief } from "@/agent/webServiceSteps";
import { failureText } from "@/api/webServiceErrors";
import { downloadMissingList } from "@/api/webUnits";
import { PgButton, toast } from "@/components/base";
import { openDependencyFill } from "@/components/web-services/missingDeps";
import { webServicesPanelKey } from "@/components/web-services/panelKey";

/**
 * A build that did not get its dependencies, opened in the conversation (ui-details 60, F2): one package
 * a row — its name in the code face, then the version asked for, why it was not got and the versions
 * that a build here gets — three at most; then what happens next, which the Agent read too, and one way
 * on for the account: an administrator takes the list to fill it in, anyone else hands it over.
 */
const props = defineProps<{ brief: BuildBrief; unitId: string }>();
const { t } = useI18n();
const panel = inject(webServicesPanelKey, null);
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSteps.missing.${key}`, params);
const words = (key: string, params: Record<string, unknown> = {}) => t(`webServicePanel.build.missing.${key}`, params);
const SHOWN = 3;
const items = computed(() => (props.brief.missing ?? []).slice(0, SHOWN));
const more = computed(() => (props.brief.missing?.length ?? 0) - items.value.length + (props.brief.missing_more ?? 0));
/** Something a build here could take instead. */
const choice = computed(() => (props.brief.missing ?? []).some(item => (item.available?.length ?? 0) > 0));
const admin = computed(() => !!panel?.admin.value);
const reason = (item: BriefMissing) => item.reason === "absent" || item.reason === "no-match" ? words(`why.${item.reason}`) : words("why.other");
const asked = (item: BriefMissing) => [item.version ? words("wants", { version: item.version }) : "", reason(item)].filter(Boolean).join(" · ");
const next = computed(() => choice.value ? [say("agentSees"), say(admin.value ? "keepAdmin" : "keep")].join("") : words(`next.fill${admin.value ? "Admin" : ""}`));
const busy = ref(false), problem = ref("");
async function download() {
  if (busy.value) return;
  busy.value = true; problem.value = "";
  try {
    // The server writes it, with the platform and Python the build had, as the settings page's filling-in reads it.
    if (!props.unitId) throw new Error("no service");
    await downloadMissingList(props.unitId, props.brief.build_id);
  } catch (cause) { problem.value = failureText(cause); } finally { busy.value = false; }
}
async function copy() {
  const text = (props.brief.missing ?? []).map(item => [item.kind, item.name, item.version ?? ""].filter(Boolean).join(" ")).join("\n");
  if (await copyPlainText(text)) toast(words("copied"));
  else toast(t("webServicePanel.action.copyFailed"), { tone: "error" });
}
</script>

<template>
  <div class="step-missing" data-testid="step-missing">
    <ul class="packages" :aria-label="words('title')">
      <li v-for="item in items" :key="`${item.kind}:${item.name}:${item.version ?? ''}`">
        <code class="package">{{ item.name }}</code>
        <span class="facts">{{ asked(item) }} · <template v-if="item.available?.length">{{ words("available") }} {{ item.available.join(t("webServicePanel.listSeparator")) }}</template><span v-else-if="item.available" class="none">{{ say("none") }}</span><template v-else>{{ say("unknown") }}</template></span>
      </li>
      <li v-if="more > 0" class="more">{{ words("more", { n: more }) }}</li>
    </ul>
    <p class="next">{{ next }}</p>
    <div class="acts">
      <template v-if="admin">
        <PgButton size="sm" :loading="busy" :disabled="!unitId" data-testid="step-missing-download" @click="download">{{ words("download") }}</PgButton>
        <PgButton size="sm" data-testid="step-missing-fill" @click="openDependencyFill">{{ words("goFill") }}</PgButton>
      </template>
      <template v-else>
        <PgButton size="sm" :loading="busy" :disabled="!unitId" data-testid="step-missing-download" @click="download">{{ words("download") }}</PgButton>
        <PgButton size="sm" variant="text" data-testid="step-missing-copy" @click="copy">{{ words("copy") }}</PgButton>
      </template>
    </div>
    <p v-if="problem" class="problem" role="alert">{{ problem }}</p>
  </div>
</template>

<style scoped>
.step-missing { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.packages { margin: 0; padding: 0 12px; list-style: none; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); }
.packages li { display: flex; flex-direction: column; padding: 8px 0; min-width: 0; }
.packages li + li { border-top: 1px solid var(--el-border-color-extra-light); }
.package { font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.facts { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.none { color: var(--pg-danger-text); }
.more { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.next { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.acts { display: flex; flex-wrap: wrap; gap: 8px; }
.problem { margin: 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
