import { computed, nextTick, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { ConfigMetadataProbeRequest, ConfigProviderInfo } from "@/api/types";
import { ollamaWindow } from "../modelMetadata";
import type { Unmodeled } from "./carry";
import {
  addedLimits,
  blankModelRow,
  blankProviderRow,
  buildConfigEnv,
  buildConfigFile,
  countChanges,
  effectiveKeyEnv,
  extraBodyProblem,
  fileRest,
  insecureHttpRefused,
  isEnvName,
  keyLostOnRestart,
  modelForProvider,
  modelIdentities,
  modelRowFromEntry,
  providerNeedsKey,
  retargetModelReferences,
  providerRowFromEntry,
  snapshotForm,
  type ModelConfigForm,
  type ModelRow,
  type ProviderRow,
} from "./modelConfig";
import { failReason, inconclusive, readModelList, readPing, type ListedProviderModel, type ProviderHealth } from "./providerHealth";
import { renamedFrom } from "./savedSecret";
import { explainSaveError } from "./modelPresentation";
import { toast } from "@/components/base";
import { announce } from "@/a11y/announce";

export type { ModelRow, ProviderRow } from "./modelConfig";

// The model service page: model endpoint configuration (providers.json) edited in
// place and applied live. Two modes over the same file —
//
//   表单: the common fields (base URL, which variable holds the key, the model
//         list, the default), plus a key-value input per provider that writes
//         the server's process memory so the change is effective immediately;
//   JSON: the raw file, parsed with the same strict decoder a restart uses.
//
// What lands on disk never contains a key (see the server's config package
// for the line this draws); the values typed into the key inputs go only into
// the request, and from there into the environment.
//
// What is saved is write-only from here: the server sends no key back, and a
// credential the file itself holds — a header named for one, the password of
// an address — arrives as a stand-in and goes back as one (savedSecret.ts).
// A save or a test says which saved provider a renamed row was, so the server
// can put the values back.
//
// Each provider row can be tested (does it answer, how many models does it
// list) and has a curl of the minimal request the wire client would send, so a
// changed configuration can be checked before it is trusted to a session.

export interface ModelServiceOptions {
  /** The file on disk does not parse: the raw editor is where it gets fixed. */
  onParseError: () => void;
  /** A save landed and the server has reloaded its catalog. */
  onSaved: () => void;
}

/** The state of the model-service page: providers.json as form rows and as
 *  raw text, which of the two was edited last, and the load and save that
 *  keep them in step with the server. One instance per settings dialog. */
export function useModelService(options: ModelServiceOptions) {
  const { t } = useI18n();

  // Dirty state. The three config views edit one file, so one flag covers them
  // and the dot shows on each — honest everywhere it appears, the file really
  // does have unsaved changes. It feeds the shell's close guard, the
  // dialog-shaped equivalent of a beforeunload.
  const snapshotFormJSON = ref("");
  const snapshotRaw = ref("");

  function currentConfigJSON(): string {
    try {
      return JSON.stringify({ file: buildFile(), env: buildEnv() });
    } catch {
      // An extra body still being typed does not parse. That is dirty by
      // definition — and never equal to a snapshot of a saved file, which is
      // all this string is ever compared against.
      return "\u0000unparsed";
    }
  }
  const configDirty = computed(
    () => currentConfigJSON() !== snapshotFormJSON.value || rawText.value !== snapshotRaw.value,
  );

  // Providers, models and the raw file are three views of one providers.json in
  // one sheet, so their edits need a referee: whoever was edited last is what a
  // save sends, and the other view says it is behind instead of pretending.
  // null means clean — save then sends the form, which equals the disk anyway.
  const lastEdited = ref<"form" | "raw" | null>(null);

  // Programmatic rebuilds (load, save, cross-view sync) must not trip the
  // edit watchers; applySync runs them with the flag up and lowers it only
  // after the watchers have flushed.
  let syncing = false;
  async function applySync(fn: () => void) {
    syncing = true;
    fn();
    await nextTick();
    syncing = false;
  }

  const rawBehind = computed(() => lastEdited.value === "form");

  // The raw JSON editor can take over the whole viewport via the button in its
  // top-right corner. Esc leaves that fullscreen without closing the dialog —
  // the keydown is stopped only while fullscreen is on, so the dialog's own
  // esc-to-close keeps working during ordinary inline editing.
  const rawFullscreen = ref(false);
  function onRawKeydown(e: KeyboardEvent) {
    if (e.key === "Escape" && rawFullscreen.value) {
      e.stopPropagation();
      rawFullscreen.value = false;
    }
  }

  // The raw file has two faces: a read-only pretty tree (vue-json-pretty) for
  // reading, and the textarea for editing. Editing marks the text dirty in the
  // tree too — a text that no longer parses simply shows the source, which is
  // where the mistake gets fixed anyway.
  const rawView = ref<"pretty" | "source">("pretty");
  const rawParsed = computed(() => {
    try {
      // Cast to the two shapes vue-json-pretty's data prop admits; anything else
      // JSON.parse could return is filtered by showRawPretty's object check.
      return { ok: true, data: JSON.parse(rawText.value) as Record<string, unknown> | unknown[] };
    } catch {
      return { ok: false, data: null };
    }
  });
  const showRawPretty = computed(
    () =>
      rawView.value === "pretty" &&
      rawParsed.value.ok &&
      typeof rawParsed.value.data === "object" &&
      rawParsed.value.data !== null,
  );

  const loading = ref(false);
  const loadError = ref("");
  // True once a load pass has put a server file on screen. Entering the module
  // (or saving, which re-syncs) then refreshes in place instead of tearing the
  // pane down to a lone "loading" note — that teardown was the flash users saw
  // on every visit to 模型配置.
  const configReady = ref(false);
  const path = ref("");
  const parseError = ref("");

  const rows = reactive<{ providers: ProviderRow[]; models: ModelRow[] }>({ providers: [], models: [] });
  // The file's top-level fields beyond the four the form edits, written back
  // untouched by a save (carry.ts); the rows carry their own.
  const topRest = ref<Unmodeled>({});
  // The form as it was last loaded: what "N changes not saved yet" is counted
  // against, and what discarding goes back to.
  const savedForm = ref<ModelConfigForm | null>(null);
  const defaultModel = ref("");
  const visionModel = ref("");
  const rawText = ref("");
  const saving = ref(false);
  const warnings = ref<string[]>([]);
  watch(
    () => [rows.providers, rows.models, defaultModel.value, visionModel.value],
    () => {
      if (!syncing && lastEdited.value !== "form") lastEdited.value = "form";
    },
    { deep: true },
  );
  watch(rawText, () => {
    if (!syncing && lastEdited.value !== "raw") lastEdited.value = "raw";
  });

  // Leaving the raw view with raw edits rebuilds the form from it, so the form
  // never shows a stale world. Fields the form does not model (aliases,
  // prices, timeouts) ride along on the rows, so a later save from the form
  // still writes them. A raw text that does not parse leaves the rows alone;
  // the save path will say so.
  function rowsFromRaw() {
    let file: { providers?: Record<string, unknown>; models?: unknown[]; default?: string; vision_model?: string };
    try {
      file = JSON.parse(rawText.value);
    } catch {
      return;
    }
    const prev = new Map(rows.providers.map((p) => [p.name, p]));
    const identity = modelIdentities(rows.models);
    void applySync(() => {
      // What the server said about a provider (its key) stays with its name,
      // and so does the row's identity: the same rows, read again.
      rows.providers = Object.entries(file.providers ?? {}).map(([name, pf]) => providerRowFromEntry(name, pf, prev.get(name)));
      rows.models = (Array.isArray(file.models) ? file.models : []).map((entry) => modelRowFromEntry(entry, identity(idOf(entry))));
      topRest.value = fileRest(file);
      defaultModel.value = file.default ?? "";
      visionModel.value = file.vision_model ?? "";
    });
  }

  async function load() {
    loading.value = true;
    loadError.value = "";
    warnings.value = [];
    try {
      const cfg = await api.getConfig();
      path.value = cfg.path;
      parseError.value = cfg.parse_error ?? "";
      rawText.value = cfg.raw;
      const info = new Map(cfg.providers.map((p: ConfigProviderInfo) => [p.name, p]));
      // A row keeps its identity across a reload (the one after a save, say),
      // so what the page remembers about it — that it is open — still applies.
      const uidByName = new Map(rows.providers.map((p) => [p.name.trim(), p.uid]));
      const identity = modelIdentities(rows.models);
      rows.providers = Object.entries(cfg.file?.providers ?? {})
        .map(([name, pf]) =>
          providerRowFromEntry(name, pf, {
            uid: uidByName.get(name),
            savedName: name,
            configured: info.get(name)?.configured ?? false,
            keyEnvFromEnvironment: info.get(name)?.key_env_from_environment,
          }),
        )
        .sort((a, b) => a.name.localeCompare(b.name));
      rows.models = (cfg.file?.models ?? []).map((entry) => modelRowFromEntry(entry, identity(idOf(entry))));
      topRest.value = fileRest(cfg.file);
      await applySync(() => {
        defaultModel.value = cfg.file?.default ?? cfg.default ?? "";
        visionModel.value = cfg.file?.vision_model ?? "";
        lastEdited.value = null;
      });
      snapshotFormJSON.value = currentConfigJSON();
      snapshotRaw.value = cfg.raw;
      savedForm.value = snapshotForm(currentForm());
      configReady.value = true;
      // What the environment holds may have been asked about a name since
      // typed; the file just read says it again for the ones saved.
      envFromLaunch.clear();
      checkSavedProviders();
      // A file the strict decoder cannot read still has a raw form to fix.
      if (parseError.value) options.onParseError();
    } catch (err) {
      loadError.value = err instanceof Error ? err.message : String(err);
    } finally {
      loading.value = false;
    }
  }

  const providerNames = computed(() => rows.providers.map((p) => p.name));
  const modelIds = computed(() => rows.models.map((m) => m.id));

  function addProvider(): ProviderRow {
    rows.providers.push(blankProviderRow());
    return rows.providers[rows.providers.length - 1];
  }

  function addModel(): ModelRow {
    rows.models.push(blankModelRow(providerNames.value.find((name) => name.trim()) ?? ""));
    return rows.models[rows.models.length - 1];
  }

  /** Adds a model the provider lists: its name, its provider, and its two
   *  limits (addedLimits). Answers the row, and whether its context is the
   *  default because nobody stated one. */
  function addListedModel(p: ProviderRow, model: ListedProviderModel): { row: ModelRow; assumed: boolean } {
    const { contextWindow, maxTokens, assumed } = addedLimits(model);
    rows.models.push({ ...blankModelRow(p.name.trim()), id: model.id.trim(), contextWindow, maxTokens });
    return { row: rows.models[rows.models.length - 1], assumed };
  }

  /** The window an Ollama server gives one of its models, when it says. */
  async function askOllamaWindow(p: ProviderRow, model: string): Promise<number | undefined> {
    try {
      const result = await api.probeConfigMetadata(metadataRequest(p, "ollama-show", model));
      return result.ok && result.body ? ollamaWindow(result.body) : undefined;
    } catch {
      return undefined;
    }
  }

  // ── Edits that reach past one row ──────────────────────────────────────────
  // A model names its provider, the two model choices name a model, and a model
  // can name others for its subagents and follow-up suggestions (in its rest).
  // Renaming or removing the thing named would leave a reference to nothing,
  // which the server refuses or drops at save with a message about a field the
  // user never typed. So the reference follows a rename, and a removal clears
  // it — and says so (removeModel's answer).

  function renameProvider(p: ProviderRow, name: string) {
    const before = p.name;
    p.name = name;
    // Only when the old name was this row's alone: two rows that share a name
    // (one being typed) must not steal each other's models.
    if (!before.trim() || rows.providers.some((other) => other !== p && other.name === before)) return;
    for (const m of rows.models) if (m.provider === before) m.provider = name;
  }

  function removeProvider(p: ProviderRow) {
    const at = rows.providers.indexOf(p);
    if (at >= 0) rows.providers.splice(at, 1);
    health.delete(p.uid);
  }

  function renameModel(m: ModelRow, id: string) {
    const before = m.id;
    m.id = id;
    if (!before.trim() || rows.models.some((other) => other !== m && other.id === before)) return;
    if (defaultModel.value === before) defaultModel.value = id;
    if (visionModel.value === before) visionModel.value = id;
    // An emptied name is a name being retyped, not a model that is gone.
    if (id.trim()) retargetModelReferences(rows.models, before, id.trim());
  }

  /** Removes a model. Answers the models that named it for their subagents or
   *  follow-up suggestions: they now use themselves, as the server would have
   *  made them, and the page says so instead of a warning after the save. */
  function removeModel(m: ModelRow): ModelRow[] {
    const at = rows.models.indexOf(m);
    if (at >= 0) rows.models.splice(at, 1);
    if (rows.models.some((other) => other.id === m.id)) return [];
    if (defaultModel.value === m.id) defaultModel.value = "";
    if (visionModel.value === m.id) visionModel.value = "";
    return retargetModelReferences(rows.models, m.id, "");
  }

  // ── What changed, and going back ───────────────────────────────────────────

  function currentForm(): ModelConfigForm {
    return {
      providers: rows.providers,
      models: rows.models,
      defaultModel: defaultModel.value,
      visionModel: visionModel.value,
      rest: topRest.value,
    };
  }

  /** How many things a save would change. The file edited as text is one
   *  thing: its lines are not counted. */
  const changeCount = computed(() => {
    if (!savedForm.value) return 0;
    if (lastEdited.value === "raw") return rawText.value !== snapshotRaw.value ? 1 : 0;
    return countChanges(savedForm.value, currentForm()) || (configDirty.value ? 1 : 0);
  });

  /** Back to what was last loaded, without asking the server again. */
  async function discard() {
    const saved = savedForm.value;
    if (!saved) return;
    await applySync(() => {
      const copy = snapshotForm(saved);
      rows.providers = copy.providers;
      rows.models = copy.models;
      defaultModel.value = copy.defaultModel;
      visionModel.value = copy.visionModel;
      topRest.value = copy.rest;
      rawText.value = snapshotRaw.value;
      lastEdited.value = null;
    });
  }

  // ── Does a provider answer ─────────────────────────────────────────────────
  // Two probes, both sent by the server (gateways live on networks only it
  // reaches): listing the provider's models, which costs nothing, and — only
  // from the test button, and only when the list says neither yes nor no — a
  // one-word chat request. providerHealth.ts reads their answers.

  const health = reactive(new Map<number, ProviderHealth>());
  const testing = reactive(new Set<number>());

  function healthOf(p: ProviderRow): ProviderHealth {
    return health.get(p.uid) ?? { state: "idle" };
  }

  function requestHeaders(p: ProviderRow): Record<string, string> {
    const headers: Record<string, string> = {};
    for (const h of p.headers) {
      if (h.k.trim()) headers[h.k.trim()] = h.v;
    }
    return headers;
  }

  function failed(err: unknown): ProviderHealth {
    const detail = err instanceof Error ? err.message : String(err);
    return { state: "fail", reason: failReason(detail), detail };
  }

  function metadataRequest(p: ProviderRow, preset: ConfigMetadataProbeRequest["preset"], model: string): ConfigMetadataProbeRequest {
    return {
      name: p.name,
      saved_as: p.savedName,
      base_url: p.baseUrl.trim(),
      key_env: effectiveKeyEnv(p),
      key: p.keyValue.trim(), // typed this visit; the server falls back to the variable
      model,
      headers: requestHeaders(p),
      preset,
    };
  }

  async function listModels(p: ProviderRow): Promise<ProviderHealth> {
    try {
      return readModelList(await api.probeConfigMetadata(metadataRequest(p, "vllm", "")));
    } catch (err) {
      return failed(err);
    }
  }

  async function pingModel(p: ProviderRow, model: string): Promise<ProviderHealth> {
    let extra: Record<string, unknown> = {};
    try {
      const parsed: unknown = p.extraBody.trim() ? JSON.parse(p.extraBody) : null;
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) extra = parsed as Record<string, unknown>;
    } catch {
      // reported where it is typed; the request just omits it
    }
    try {
      return readPing(
        await api.probeConfig({
          name: p.name,
          saved_as: p.savedName,
          base_url: p.baseUrl.trim(),
          key_env: effectiveKeyEnv(p),
          key: p.keyValue.trim(),
          model,
          headers: requestHeaders(p),
          extra_body: extra,
          stream: false,
        }),
      );
    } catch (err) {
      return failed(err);
    }
  }

  /** The quiet check behind each row's status, run when the page loads: list
   *  the models of every provider the server could reach with what it has. */
  function checkSavedProviders() {
    const alive = new Set(rows.providers.map((p) => p.uid));
    for (const uid of [...health.keys()]) if (!alive.has(uid)) health.delete(uid);
    for (const p of rows.providers) {
      // No address, or no key where one is needed: the answer is known. The
      // installation's placeholder has nothing behind it to ask.
      if (!p.baseUrl.trim() || providerNeedsKey(p) || p.placeholder) {
        health.delete(p.uid);
        continue;
      }
      if (!health.has(p.uid)) health.set(p.uid, { state: "checking" });
      void listModels(p).then((verdict) => {
        if (rows.providers.some((row) => row.uid === p.uid)) health.set(p.uid, verdict);
      });
    }
  }

  /** The test button: with the form's current values, saved or not. */
  async function testProvider(p: ProviderRow): Promise<ProviderHealth> {
    if (testing.has(p.uid)) return healthOf(p);
    // Plain http to a remote host is refused at save (config/file.go): said
    // now, before a key is sent over it (board 65).
    if (insecureHttpRefused(p)) {
      const verdict: ProviderHealth = { state: "fail", reason: "insecureHttp", detail: "" };
      health.set(p.uid, verdict);
      return verdict;
    }
    testing.add(p.uid);
    try {
      let verdict = await listModels(p);
      const model = modelForProvider(p, rows.models, defaultModel.value);
      if (inconclusive(verdict) && model) verdict = await pingModel(p, model);
      health.set(p.uid, verdict);
      return verdict;
    } finally {
      testing.delete(p.uid);
    }
  }

  // ── Will the key still be there after a restart ────────────────────────────
  // A key pasted here lives in the server's memory; a restart reads it from the
  // variable the provider names, which deploy.env has to fill. The server says
  // whether the environment it was started with gives that variable a value —
  // only that (board 65). Saved providers come with the answer; a name typed
  // since is asked about once while the page is open.
  const envFromLaunch = reactive(new Map<string, boolean>());
  const envAsking = new Set<string>();

  function keyEnvFromEnvironment(p: ProviderRow): boolean | undefined {
    const env = effectiveKeyEnv(p);
    if (!env || !isEnvName(env)) return undefined;
    if (p.saved && p.keyEnv.trim() === env && p.keyEnvFromEnvironment !== undefined) return p.keyEnvFromEnvironment;
    return envFromLaunch.get(env);
  }

  async function askKeyEnv(env: string) {
    if (!isEnvName(env) || envFromLaunch.has(env) || envAsking.has(env)) return;
    envAsking.add(env);
    try {
      envFromLaunch.set(env, (await api.configKeyEnv(env)).from_environment);
    } catch {
      // Not known: the note stays away rather than guess.
    } finally {
      envAsking.delete(env);
    }
  }

  // The file and the key values a save sends. Fields the form does not model
  // are written back as they were loaded (modelConfig.ts).
  function buildFile() {
    return buildConfigFile({
      providers: rows.providers,
      models: rows.models,
      defaultModel: defaultModel.value,
      visionModel: visionModel.value,
      rest: topRest.value,
    });
  }

  function buildEnv(): Record<string, string> {
    return buildConfigEnv(rows.providers);
  }

  // extra_body is free-form JSON in a textarea, so it is checked before the save
  // leaves the browser: a JSON object, not an array or a bare scalar, and nothing
  // the strict server decoder would have to re-reject after a round trip.
  function validateExtraBody(): string {
    const bad = extraBodyProblem(rows.providers);
    if (!bad) return "";
    return t(bad.reason === "json" ? "settingsDialog.extraBodyBadJson" : "settingsDialog.extraBodyNotObject", { name: bad.name });
  }

  async function save() {
    saving.value = true;
    warnings.value = [];
    try {
      let res;
      // The last-edited view is what the user means; the other may be behind
      // and is labelled as such rather than silently overridden.
      if (lastEdited.value === "raw") {
        res = await api.saveConfig({ raw: rawText.value });
      } else {
        const bad = validateExtraBody();
        if (bad) {
          toast(bad, { tone: "error" });
          return;
        }
        // A model whose provider is gone would be refused by the server in
        // words about the file; say it in words about the page.
        const orphan = rows.models.find((m) => m.id.trim() && m.provider && !rows.providers.some((row) => row.name.trim() === m.provider));
        if (orphan) {
          toast(t("modelSettings.saveNeedsProvider", { model: orphan.id.trim() }), { tone: "error" });
          return;
        }
        // A renamed row tells the server which saved provider it was: its
        // hidden values are still under the old name there.
        const renamed = renamedFrom(rows.providers);
        res = await api.saveConfig({
          file: buildFile(),
          env: buildEnv(),
          ...(Object.keys(renamed).length ? { restore_from: { providers: renamed } } : {}),
        });
      }
      warnings.value = res.warnings ?? [];
      if (warnings.value.length) {
        toast(t("settingsDialog.savedWithWarnings", { n: warnings.value.length }));
      } else {
        toast(t("settingsDialog.saved"), { tone: "success" });
      }
      options.onSaved();
      // GitHub's settings rule: saving keeps you on the page. A reload (not a
      // close) re-syncs what the server normalized — configured flags, the
      // trimmed file — and refreshes the snapshots, so the dots go out.
      await load();
      // Saved with a key a restart will not find: read once, the save stands.
      const lost = rows.providers.map((p) => keyLostOnRestart(p, keyEnvFromEnvironment(p))).find(Boolean);
      if (lost) announce(t("modelSettings.keyEnvEmpty", { env: lost }));
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      const known = explainSaveError(message);
      toast(known ? t(`modelSettings.${known.key}`, known.params) : t("settingsDialog.saveFailed", { msg: message }), { tone: "error" });
    } finally {
      saving.value = false;
    }
  }

  function downloadSample() {
    // The bailian gateway is the shape worth handing a newcomer: an intranet
    // endpoint with a vendor header, beside three ordinary https providers, so
    // both grammars are on the page. Mirrors 补充资料/百炼专属版-providers示例.json.
    const sample = {
      default: "qwen-max",
      providers: {
        bailian: {
          base_url: "http://10.0.0.1:8080/xlm-gateway-xxxx/sfm-api-gateway/gateway/compatible-mode/v1",
          key_env: "BAILIAN_API_KEY",
          headers: { "X-DashScope-SSE": "enable" },
          extra_body: { parameters: {} },
        },
        zhipu: { base_url: "https://open.bigmodel.cn/api/coding/paas/v4", key_env: "ZHIPU_API_KEY" },
      },
      models: [
        { id: "qwen-max", provider: "bailian", aliases: ["qwen"], context_window: 32768, max_tokens: 8192 },
        { id: "glm-5.3", provider: "zhipu", aliases: ["glm"], context_window: 1048576, max_tokens: 16384 },
      ],
    };
    const blob = new Blob([JSON.stringify(sample, null, 2)], { type: "application/json" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = "providers.sample.json";
    a.click();
    URL.revokeObjectURL(a.href);
  }

  return {
    rows, defaultModel, visionModel, rawText, saving, warnings,
    loading, loadError, configReady, path, parseError,
    snapshotFormJSON, configDirty, lastEdited, rawBehind,
    rawFullscreen, onRawKeydown, rawView, rawParsed, showRawPretty,
    providerNames, modelIds, addProvider, addModel, addListedModel, askOllamaWindow,
    renameProvider, removeProvider, renameModel, removeModel,
    changeCount, discard, healthOf, testing, testProvider, keyEnvFromEnvironment, askKeyEnv,
    rowsFromRaw, load, save, downloadSample,
  };
}

export type ModelServiceStore = ReturnType<typeof useModelService>;

/** The id a model entry of the file names, as text. */
function idOf(entry: unknown): string {
  const id = entry !== null && typeof entry === "object" ? (entry as { id?: unknown }).id : undefined;
  return typeof id === "string" ? id.trim() : "";
}
