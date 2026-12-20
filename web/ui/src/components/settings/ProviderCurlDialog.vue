<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { ConfigProbeResult, VisionProbePreview, VisionProbeResult } from "@/api/types";
import CurlCommand from "./CurlCommand.vue";
import ModelMetadataProbe from "../ModelMetadataProbe.vue";
import { modelForProvider } from "./modelConfig";
import { buildProviderCurl, curlKeyEnv } from "./providerCurl";
import type { ModelServiceStore, ProviderRow } from "./useModelService";
import { toast } from "@/components/base";

// The curl preview of one provider: the minimal request the wire client
// would send, so a changed configuration can be checked by hand — or sent
// for real, through the server — before it is trusted to a session.
const props = defineProps<{ store: ModelServiceStore }>();
const { t } = useI18n();
const { rows, defaultModel } = props.store;

// ── curl 预览 ────────────────────────────────────────────────────────────────

const curlVisible = ref(false);
const previewOnly = ref(false);
const command = ref<InstanceType<typeof CurlCommand> | null>(null);
const curlRow = ref<ProviderRow | null>(null);
const curlMetadata = ref(false);
const metadataProbe = ref<InstanceType<typeof ModelMetadataProbe> | null>(null);
// Non-streaming by default: a single JSON answer is easier to eyeball. The
// toggle reproduces the agent's real streaming shape (curl -N, the Accept
// header, stream_options) for checking a gateway's SSE path.
const curlStream = ref(false);
// The vision variant of the same preview/send: checked, the body becomes the
// probe's first image question and the send button runs the three-question
// probe. Mutually exclusive with streaming — the grader reads one JSON body.
const curlVision = ref(false);

// The probe's own material (asks + inline image data URLs), fetched once per
// dialog open so the preview shows bytes the server will actually send.
const visionPreview = ref<VisionProbePreview["questions"]>([]);

// Checking one mode unchecks the other and drops both results: whatever is on
// screen must belong to the mode the preview is showing.
watch(curlStream, (v) => {
  if (v && curlVision.value) curlVision.value = false;
  resetProbe();
});
watch(curlVision, (v) => {
  if (v && curlStream.value) curlStream.value = false;
  resetProbe();
});

// The model the probe and the preview agree on: the one the dialog was opened
// for, else the provider's default when it has one, else its first.
const curlModel = ref("");
function modelFor(p: ProviderRow): string {
  return curlModel.value || modelForProvider(p, rows.models, defaultModel.value) || "MODEL_ID";
}

// Reads the live form state, so unsaved edits show, and recomputes when a
// toggle flips. The request itself is written out in providerCurl.ts.
function buildCurl(p: ProviderRow): string {
  return buildProviderCurl(p, modelFor(p), {
    stream: curlStream.value,
    vision: curlVision.value
      ? { ask: visionPreview.value[0]?.ask ?? t("settingsCoverage.probeLoading"), imageUrl: visionPreview.value[0]?.image_url ?? "" }
      : null,
  });
}

const curlName = computed(() => curlRow.value?.name || "?");
const curlText = computed(() => (curlRow.value ? buildCurl(curlRow.value) : ""));
const keyEnv = computed(() => curlRow.value ? curlKeyEnv(curlRow.value) : "");
const needsModel = computed(() => curlRow.value && !modelForProvider(curlRow.value, rows.models, defaultModel.value));

// ── Sending it for real ──────────────────────────────────────────────────────
// The probe goes through the server, not the browser: gateways live on
// networks only the server reaches, and custom headers would drown in CORS
// preflights anyway. The response block shows what came back.

const probing = ref(false);
const probe = ref<ConfigProbeResult | null>(null);

function resetProbe() {
  probe.value = null;
  visionRes.value = null;
}

async function sendProbe() {
  if (curlMetadata.value) { await metadataProbe.value?.send(); return; }
  const p = curlRow.value;
  if (!p || probing.value) return;
  // One send button, two modes: the vision checkbox decides which probe the
  // press runs; everything else about the send (key, headers, extra body) is
  // shared.
  if (curlVision.value) return sendVisionProbe();
  probing.value = true;
  probe.value = null;
  try {
    let extra: Record<string, unknown> = {};
    if (p.extraBody.trim()) {
      try {
        const parsed: unknown = JSON.parse(p.extraBody);
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          extra = parsed as Record<string, unknown>;
        }
      } catch {
        // already warned when the dialog opened; the request just omits it
      }
    }
    const headers: Record<string, string> = {};
    for (const h of p.headers) {
      if (h.k.trim()) headers[h.k.trim()] = h.v;
    }
    probe.value = await api.probeConfig({
      name: p.name,
      saved_as: p.savedName,
      base_url: p.baseUrl.trim(),
      key_env: p.keyEnv.trim(),
      key: p.keyValue.trim(), // typed this visit; the server falls back to key_env
      model: modelFor(p),
      headers,
      extra_body: extra,
      stream: curlStream.value,
    });
  } catch (err) {
    probe.value = { ok: false, error: err instanceof Error ? err.message : String(err) };
  } finally {
    probing.value = false;
  }
}

// A JSON answer is pretty-printed for reading; SSE and anything else stay raw.
const prettyProbeBody = computed(() => {
  const raw = probe.value?.body ?? "";
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
});

// ── The vision probe ─────────────────────────────────────────────────────────
// The connectivity probe above says the gateway answers; this one says
// whether the model reads pixels — three multiple-choice questions about
// embedded test images (colour / digit / count), sent through the same
// server-side path with the same key resolution, graded on return. The
// verdict is what the model's "vision" switch in the editor wants to be.

const visionProbing = ref(false);
const visionRes = ref<VisionProbeResult | null>(null);

async function sendVisionProbe() {
  const p = curlRow.value;
  if (!p || visionProbing.value) return;
  visionProbing.value = true;
  visionRes.value = null;
  try {
    let extra: Record<string, unknown> = {};
    if (p.extraBody.trim()) {
      try {
        const parsed: unknown = JSON.parse(p.extraBody);
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          extra = parsed as Record<string, unknown>;
        }
      } catch {
        // save()'s check reports this; the request just omits it
      }
    }
    const headers: Record<string, string> = {};
    for (const h of p.headers) {
      if (h.k.trim()) headers[h.k.trim()] = h.v;
    }
    visionRes.value = await api.visionProbe({
      name: p.name,
      saved_as: p.savedName,
      base_url: p.baseUrl.trim(),
      key_env: p.keyEnv.trim(),
      key: p.keyValue.trim(),
      model: modelFor(p),
      headers,
      extra_body: extra,
    });
  } catch (err) {
    visionRes.value = {
      ok: false,
      questions: [],
      error: err instanceof Error ? err.message : String(err),
    };
  } finally {
    visionProbing.value = false;
  }
}

// The ask's first line is the question proper; the options follow on their own lines.
function askLabel(q: VisionProbeResult["questions"][number]): string {
  return q.ask.split("\n")[0];
}

/** Opens the preview for one provider — for one of its models when the caller
 *  names it, and on the vision or the model-information test when asked. */
function openCurl(p: ProviderRow, options: { model?: string; mode?: "preview" | "request" | "vision" | "metadata" } = {}) {
  if (p.extraBody.trim()) {
    try {
      const parsed: unknown = JSON.parse(p.extraBody);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new Error("not an object");
    } catch {
      toast(t("settingsDialog.extraBodyBadJson", { name: p.name || "?" }), { tone: "error" });
    }
  }
  previewOnly.value = options.mode === "preview";
  curlRow.value = p;
  curlModel.value = options.model ?? "";
  curlMetadata.value = options.mode === "metadata";
  curlStream.value = false;
  curlVision.value = options.mode === "vision";
  resetProbe();
  curlVisible.value = true;
  if (previewOnly.value) return;
  // The vision preview's material: one small fetch per open, best-effort —
  // a failure leaves the placeholder text, and the probe itself still works.
  api
    .visionProbeQuestions()
    .then((r) => (visionPreview.value = r.questions))
    .catch(() => {});
}

function copyCurl() {
  return curlMetadata.value ? metadataProbe.value?.copy() : command.value?.copy();
}

defineExpose({ open: openCurl });
</script>

<template>
  <el-dialog
    v-model="curlVisible"
    :title="t('settingsDialog.curlTitle', { name: curlName })"
    width="min(860px, calc(100vw - 32px))"
    destroy-on-close
    append-to-body
    class="settings-curl-dialog"
  >
    <div v-if="!previewOnly" class="curl-toggles">
      <el-checkbox v-if="!curlMetadata" v-model="curlStream" class="stream-toggle">{{ t("settingsDialog.curlStream") }}</el-checkbox>
      <el-checkbox v-if="!curlMetadata" v-model="curlVision" class="stream-toggle">{{ t("settingsDialog.curlVision") }}</el-checkbox>
      <button type="button" class="curl-metadata-toggle" :class="{ active: curlMetadata }" :disabled="probing || visionProbing || metadataProbe?.busy" :aria-pressed="curlMetadata" data-testid="curl-metadata-toggle" @click="curlMetadata = !curlMetadata">{{ t(curlMetadata ? 'modelMetadata.back' : 'modelMetadata.open') }}</button>
    </div>
    <ModelMetadataProbe v-if="curlVisible && curlMetadata && curlRow" ref="metadataProbe" :provider="curlRow" :model="modelFor(curlRow)" />
    <template v-if="!curlMetadata">
    <CurlCommand ref="command" :text="curlText" data-testid="provider-curl-command" />
    <p v-if="previewOnly" class="hint">
      {{ t("modelSettings.curlEnv", { env: keyEnv }) }}
      <template v-if="needsModel">{{ t("modelSettings.curlModel") }}</template>
    </p>
    <p v-else class="hint">{{ curlVision ? t("settingsDialog.curlVisionHint") : t("settingsDialog.curlHint") }}</p>

    <div v-if="!previewOnly && probe" class="probe-res" :class="{ bad: !probe.ok }">
      <div class="probe-head">
        <template v-if="probe.ok">
          <span class="probe-status">{{ probe.status_text || probe.status }}</span>
          <span v-if="probe.elapsed_ms !== undefined" class="probe-meta">{{ probe.elapsed_ms }}ms</span>
          <span v-if="probe.content_type" class="probe-meta">{{ probe.content_type }}</span>
          <span v-if="probe.truncated" class="probe-meta">{{ t("settingsDialog.probeTruncated") }}</span>
        </template>
        <template v-else>
          <span class="probe-status">{{ t("settingsDialog.probeFailed") }}</span>
          <span v-if="probe.elapsed_ms !== undefined" class="probe-meta">{{ probe.elapsed_ms }}ms</span>
        </template>
      </div>
      <pre v-if="prettyProbeBody" class="probe-body">{{ prettyProbeBody }}</pre>
      <!-- Transport errors carry the full URL and must wrap in their own block;
           the one-line flex head clipped them to a sliver. -->
      <pre v-else-if="!probe.ok && probe.error" class="probe-error">{{ probe.error }}</pre>
    </div>

    <!-- The vision verdict: one row per question, the model's reply beside the
         right answer, so a wrong mark can be eyeballed before it flips the
         model's vision switch. -->
    <div v-if="!previewOnly && visionRes" class="vision-res" :class="{ yes: visionRes.ok && visionRes.verdict === 'yes', no: visionRes.ok && visionRes.verdict === 'no' }">
      <div class="probe-head">
        <template v-if="visionRes.ok">
          <span class="probe-status">
            {{ visionRes.verdict === "yes" ? t("settingsDialog.visionVerdictYes") : t("settingsDialog.visionVerdictNo") }}
          </span>
          <span v-if="visionRes.rejected" class="probe-meta">{{ t("settingsDialog.visionRejected") }}</span>
          <span v-if="visionRes.elapsed_ms !== undefined" class="probe-meta">{{ visionRes.elapsed_ms }}ms</span>
        </template>
        <template v-else>
          <span class="probe-status">{{ t("settingsDialog.visionInconclusive") }}</span>
        </template>
      </div>
      <div v-for="(q, i) in visionRes.questions" :key="i" class="vision-q" :class="{ pass: q.pass }">
        <span class="vision-mark">{{ q.pass ? "✓" : "✗" }}</span>
        <span class="vision-ask">{{ askLabel(q) }}</span>
        <span class="vision-ans">{{ t("settingsDialog.visionReply", { reply: q.reply || "—" }) }}</span>
        <span class="vision-key">{{ t("settingsDialog.visionAnswer", { answer: q.answer }) }}</span>
      </div>
      <pre v-if="visionRes.note" class="probe-error">{{ visionRes.note }}</pre>
      <pre v-else-if="!visionRes.ok && visionRes.error" class="probe-error">{{ visionRes.error }}</pre>
      <p class="hint">{{ t("settingsDialog.visionProbeHint") }}</p>
    </div>
    </template>

    <template #footer>
      <el-button @click="curlVisible = false">{{ t(previewOnly ? "common.close" : "common.cancel") }}</el-button>
      <el-button data-testid="provider-curl-copy" :type="previewOnly ? 'primary' : 'default'" :disabled="curlMetadata && !metadataProbe?.canSend" @click="copyCurl">{{ t("common.copy") }}</el-button>
      <el-button v-if="!previewOnly" type="primary" :loading="curlMetadata ? metadataProbe?.busy : probing || visionProbing" :disabled="curlMetadata && !metadataProbe?.canSend" @click="sendProbe">
        {{ t(curlMetadata ? "modelMetadata.send" : "settingsDialog.sendProbe") }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style lang="scss">
/* The curl preview dialog: same teleport-to-body caveat as its parent, so it
   gets its own prefix and unscoped home too. */
.settings-curl-dialog {
  .curl-toggles {
    display: flex;
    align-items: center;
    gap: 16px;
    margin-bottom: 8px;
    flex-wrap: wrap;
  }

  .curl-metadata-toggle {
    margin-left: auto;
    border: 1px solid var(--el-border-color);
    border-radius: var(--pg-radius-control);
    padding: 6px 10px;
    background: var(--el-bg-color);
    color: var(--el-text-color-regular);
    font: inherit;
    font-size: 0.75rem;
    cursor: pointer;
    transition: color var(--pg-dur-fast) var(--pg-ease), border-color var(--pg-dur-fast) var(--pg-ease), background var(--pg-dur-fast) var(--pg-ease);
    &:hover:not(:disabled), &.active { color: var(--pg-accent-text); border-color: var(--el-color-primary); background: var(--el-color-primary-light-9); }
    &:disabled { opacity: .45; cursor: default; }
  }

  .stream-toggle {
    height: auto;
    margin-right: 0;
  }

  .curl-pre {
    margin: 0;
    padding: 10px;
    border-radius: var(--pg-radius-control);
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
    font-family: var(--pg-mono, monospace);
    font-size: 0.75rem;
    line-height: 1.6;
    white-space: pre-wrap;
    word-break: break-all;
    max-height: 40vh;
    overflow-y: auto;

    // Token colours from the same skin vars CodeBlock uses — the preview is a
    // code block in everything but name. Classes are the tokenizer's kinds.
    user-select: text;

    code { font: inherit; }

    .comment {
      color: var(--pg-syn-comment);
      font-style: italic;
    }

    .string {
      color: var(--pg-syn-string);
    }

    .number {
      color: var(--pg-syn-number);
    }

    .keyword {
      color: var(--pg-syn-keyword);
    }

    .type {
      color: var(--pg-syn-type);
    }

    .func {
      color: var(--pg-syn-func);
    }
  }

  .hint.curl-manual { color: var(--pg-warning-text); }

  .probe-res {
    margin-top: 10px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-control);
    overflow: hidden;

    &.bad {
      border-color: var(--el-color-danger-light-5, var(--el-color-danger));

      .probe-head {
        color: var(--pg-danger-text);
      }
    }

    .probe-head {
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 6px 10px;
      background: var(--el-fill-color-light);
      font-size: 0.75rem;
      color: var(--el-text-color-primary);

      .probe-meta {
        color: var(--el-text-color-secondary);
      }
    }

    .probe-body {
      margin: 0;
      padding: 10px;
      font-family: var(--pg-mono, monospace);
      font-size: 0.75rem;
      line-height: 1.55;
      white-space: pre-wrap;
      word-break: break-all;
      max-height: 30vh;
      overflow-y: auto;
      color: var(--el-text-color-primary);
    }

    .probe-error {
      margin: 0;
      padding: 10px;
      font-family: var(--pg-mono, monospace);
      font-size: 0.75rem;
      line-height: 1.55;
      white-space: pre-wrap;
      word-break: break-all;
      max-height: 30vh;
      overflow-y: auto;
      color: var(--pg-danger-text);
    }
  }

  /* The vision verdict block shares the probe's frame; the verdict colouring
     lands on the head and the marks, never on the question text itself. */
  .vision-res {
    margin-top: 10px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-control);
    overflow: hidden;

    &.yes .probe-head {
      color: var(--pg-success-text);
    }

    &.no .probe-head {
      color: var(--pg-danger-text);
    }

    .vision-q {
      display: flex;
      align-items: baseline;
      gap: 8px;
      padding: 5px 10px;
      font-size: 0.75rem;
      border-top: 1px solid var(--el-border-color-extra-light);

      .vision-mark {
        flex: none;
        font-weight: 600;
        color: var(--pg-danger-text);
      }

      &.pass .vision-mark {
        color: var(--pg-success-text);
      }

      .vision-ask {
        flex: 1;
        min-width: 0;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
        color: var(--el-text-color-regular);
      }

      .vision-ans {
        flex: none;
        max-width: 40%;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
        color: var(--el-text-color-secondary);
      }

      .vision-key {
        flex: none;
        color: var(--el-text-color-secondary);
      }
    }
  }

  .hint {
    font-size: var(--pg-font-note);
    color: var(--el-text-color-secondary);
    margin: 8px 0 0;
    line-height: 1.5;
  }
}
</style>
