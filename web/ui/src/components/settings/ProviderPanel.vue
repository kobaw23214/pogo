<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, useId, watch } from "vue";
import { watchDebounced } from "@vueuse/core";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { vTip } from "@/components/base/tip";
import PgField from "@/components/base/PgField.vue";
import { IconCheck, IconChevronDown, IconChevronRight, IconClose, IconPlus, IconWarning } from "./icons";
import { effectiveKeyEnv, formatTokens, keyEnvFor, keyLostOnRestart, listedModelState, looksLikeOllama, modelForProvider, parseExtraBody, providerHost } from "./modelConfig";
import { certHelp, nextStep, providerStatus, testVerdict } from "./modelPresentation";
import PairRows from "./PairRows.vue";
import { holdsSavedSecret } from "./savedSecret";
import type { ListedProviderModel, ProviderHealth } from "./providerHealth";
import type { ModelServiceStore, ProviderRow } from "./useModelService";

/**
 * One provider on the Models page (ui-details 38): a row that says what it is
 * and whether it answers, and — opened — the form behind it.
 *
 * Closed, the row shows the name, the host of its address, how many models
 * use it and its status. Opened, the things most providers need (name,
 * address, key, and where a restart reads the key from) and the test, whose
 * answer is said in place: the models found, each with "Add"; a certificate
 * problem, and for the company's own CA how to install it; what to do next
 * for the rest (board 65). Everything a gateway might need on top sits behind
 * "Advanced", closed until asked for.
 *
 * The installation's placeholder (board 65) opens to why it is there and two
 * ways on: add the company's provider, or delete it.
 *
 * THE KEY is never shown again once saved: the row says "Saved" with a way to
 * replace it. What is typed here goes to the server's memory on save, not
 * into the file. The same holds for a header named for a credential, and for
 * a password or a key written into the address: the server sends a stand-in
 * (savedSecret.ts), the header's value reads "Saved", and the address keeps
 * the stand-in where the secret is.
 */
const props = defineProps<{
  provider: ProviderRow;
  store: ModelServiceStore;
  open: boolean;
}>();
const emit = defineEmits<{ toggle: []; remove: []; addProvider: []; previewCurl: [] }>();

const { t } = useI18n();
const { rows, defaultModel, path, healthOf, testing, testProvider, renameProvider, addListedModel, askOllamaWindow, keyEnvFromEnvironment, askKeyEnv } = props.store;

const bodyId = useId();
const advancedId = useId();
const lostId = useId();
const certId = useId();

const host = computed(() => providerHost(props.provider.baseUrl));
const modelCount = computed(() => rows.models.filter((m) => m.provider === props.provider.name && m.id.trim()).length);
const status = computed(() => providerStatus(props.provider, healthOf(props.provider)));

// ── the key ──
const replacing = ref(false);
const keyInput = ref<{ focus(): void } | null>(null);
/** The server holds a key for this provider, in the variable it names. */
const keySaved = computed(() => props.provider.saved && props.provider.configured && !!props.provider.keyEnv.trim());

async function replaceKey() {
  replacing.value = true;
  await nextTick();
  keyInput.value?.focus();
}

function keepKey() {
  props.provider.keyValue = "";
  replacing.value = false;
}

// ── where a restart reads the key from ──
// Whether the variable has a value in the environment the server started with
// is asked once a name is settled; a key held for this run only is then said
// to be lost on a restart, with what to write where (board 65).
watchDebounced(
  () => (props.open && !props.provider.placeholder ? effectiveKeyEnv(props.provider) : ""),
  (env) => {
    if (env && keyEnvFromEnvironment(props.provider) === undefined) void askKeyEnv(env);
  },
  { debounce: 400, immediate: true },
);
const lostEnv = computed(() => keyLostOnRestart(props.provider, keyEnvFromEnvironment(props.provider)));

// ── the test ──
/** What the test button last found, this visit. Cleared when what it tested changes. */
const lastTest = ref<ProviderHealth | null>(null);
const rawModelsOpen = ref(false);
const listedModels = computed(() => lastTest.value?.state === "ok" ? lastTest.value.listedModels ?? [] : []);
const modelsResponse = computed(() => lastTest.value?.state === "ok" ? lastTest.value.modelsResponse : undefined);
const formattedModelsJson = computed(() => {
  if (!rawModelsOpen.value || !modelsResponse.value) return "";
  const body = modelsResponse.value.body;
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    // A bounded or nonstandard response is still useful as plain text.
    return body;
  }
});

// ── adding a model from the list ──
/** The rows added from this list, which are not saved yet, and whether their
 *  context is the default. One taken out of the table again no longer counts. */
const addedHere = ref<{ uid: number; assumed: boolean }[]>([]);
const addedRows = computed(() => rows.models.filter((m) => addedHere.value.some((added) => added.uid === m.uid)));
const addedCount = computed(() => addedRows.value.length);
/** The limits a model was just added with, and where they came from. */
function addedNote(id: string): string {
  const row = addedRows.value.find((m) => m.id === id.trim());
  if (!row) return "";
  const assumed = addedHere.value.some((added) => added.uid === row.uid && added.assumed);
  return t(assumed ? "modelSettings.testModelAssumed" : "modelSettings.testModelStated", { context: formatTokens(row.contextWindow), output: formatTokens(row.maxTokens) });
}
/** The list with what can be done about each, in place under the test. */
const modelRows = computed(() =>
  listedModels.value.map((model) => ({ ...model, at: listedModelState(model.id, props.provider, rows.models), note: addedNote(model.id) })),
);
/** The models whose window is being asked for before they are added. */
const asking = reactive(new Set<string>());
const listId = useId();
const modelsList = ref<HTMLElement | null>(null);
const rawToggle = ref<HTMLElement | null>(null);

async function addFromList(model: ListedProviderModel, event: MouseEvent) {
  const pressed = event.currentTarget as HTMLElement;
  const canAdd = () => listedModelState(model.id, props.provider, rows.models).state === "new";
  if (asking.has(model.id) || !canAdd()) return;
  let listed = model;
  if (model.contextWindow === undefined && looksLikeOllama(props.provider)) {
    const mine = testEpoch;
    asking.add(model.id);
    const contextWindow = await askOllamaWindow(props.provider, model.id);
    asking.delete(model.id);
    // The list it was pressed in may be gone by now, or the model added otherwise.
    if (mine !== testEpoch || !canAdd()) return;
    if (contextWindow !== undefined) listed = { ...model, contextWindow };
  }
  const { row, assumed } = addListedModel(props.provider, listed);
  addedHere.value = [...addedHere.value, { uid: row.uid, assumed }];
  // The button just pressed is gone now ("Added" stands in its place). From
  // the keyboard (a click with no pointer behind it) focus goes on to the
  // next one that is still there, else to the line under the list; a mouse
  // stays where it is, and the list does not move under it.
  if (event.detail !== 0) return;
  await nextTick();
  const free = [...(modelsList.value?.querySelectorAll<HTMLElement>("button:not(:disabled)") ?? [])];
  const next = free.find((button) => pressed.compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING) ?? free[0];
  (next ?? rawToggle.value)?.focus();
}

/** What a model of the list is for, in words: chat, or what it cannot do. */
function kindText(kind: ListedProviderModel["kind"]): string {
  if (kind === "embedding") return t("modelSettings.kindEmbedding");
  if (kind === "rerank") return t("modelSettings.kindRerank");
  return t("modelSettings.kindChat");
}

const isTesting = computed(() => testing.has(props.provider.uid));
let testEpoch = 0;
const verdict = computed(() => {
  const view = lastTest.value && testVerdict(lastTest.value);
  if (!view) return null;
  const reason = view.reasonKey ? t(`modelSettings.${view.reasonKey}`, view.params) : "";
  const params = { ...view.params, reason };
  const text = view.count === undefined ? t(`modelSettings.${view.key}`, params) : t(`modelSettings.${view.key}`, params, view.count);
  return { tone: view.tone, text, detail: view.detail };
});
/** The second half of a failed test: what to do about it (board 65). */
const next = computed(() => {
  const step = lastTest.value && nextStep(lastTest.value);
  if (!step) return "";
  return t(`modelSettings.${step.key}`, { url: `${props.provider.baseUrl.trim().replace(/\/+$/, "")}/models` });
});
/** A certificate the server has no root for: how to install the company's CA. */
const showCertHelp = computed(() => !!lastTest.value && certHelp(lastTest.value));
const certOpen = ref(true);

async function runTest() {
  if (isTesting.value) return;
  clearTest();
  const mine = testEpoch;
  const provider = props.provider;
  const result = await testProvider(provider);
  if (mine === testEpoch && provider === props.provider) lastTest.value = result;
}

function clearTest() {
  testEpoch++;
  rawModelsOpen.value = false;
  certOpen.value = true;
  addedHere.value = [];
  lastTest.value = null;
}

watch(
  () => JSON.stringify([
    props.provider.name, props.provider.savedName, props.provider.baseUrl,
    props.provider.keyValue, props.provider.keyEnv, props.provider.headers,
    props.provider.extraBody, props.provider.allowInsecureHttp,
  ]),
  clearTest,
  { flush: "sync" },
);
// The model a test says a word to (testProvider). A list of models was had
// without one, so it stands when the table changes — as it does each time a
// model is added to the table from that list.
watch(
  () => modelForProvider(props.provider, rows.models, defaultModel.value),
  () => {
    if (lastTest.value?.state !== "ok" || lastTest.value.models === undefined) clearTest();
  },
  { flush: "sync" },
);
watch(() => props.open, open => { if (!open) rawModelsOpen.value = false; });
onBeforeUnmount(clearTest);

// ── advanced ──
const advancedOpen = ref(false);
const storageOpen = ref(false);
const extraBody = computed(() => {
  if (!props.provider.extraBody.trim()) return { error: "", ok: "" };
  const parsed = parseExtraBody(props.provider.extraBody);
  if (parsed.ok) return { error: "", ok: t("modelSettings.jsonOk") };
  return { error: t(parsed.reason === "json" ? "modelSettings.jsonBad" : "modelSettings.jsonNotObject"), ok: "" };
});

// A reload (after a save) or a discard hands this row a new object: what the
// page remembered about the old one's key and test no longer describes it.
watch(
  () => props.provider,
  () => {
    replacing.value = false;
    clearTest();
  },
  { flush: "sync" },
);

// A row that was just added opens with the cursor in its name.
const nameInput = ref<{ focus(): void } | null>(null);
onMounted(async () => {
  if (props.open && !props.provider.saved && !props.provider.name) {
    await nextTick();
    nameInput.value?.focus();
  }
});
</script>

<template>
  <div class="provider" :class="{ 'is-placeholder': provider.placeholder }">
    <button type="button" class="cfg-row" :aria-expanded="open" :aria-controls="bodyId" @click="emit('toggle')">
      <component :is="open ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
      <span class="cfg-row__name" :class="{ 'is-blank': !provider.name.trim() }">{{ provider.name.trim() || t("modelSettings.unnamed") }}</span>
      <span v-if="host" class="cfg-row__host">{{ host }}</span>
      <!-- In words, not only a colour (board 65): read as "company, placeholder, …". -->
      <span v-if="provider.placeholder" class="provider__tag">{{ t("modelSettings.tagPlaceholder") }}</span>
      <span class="cfg-space" />
      <span class="cfg-row__meta">{{ t("modelSettings.modelsOf", { n: modelCount }, modelCount) }}</span>
      <span class="cfg-status" :class="`is-${status.tone}`"><span v-if="status.dot" class="cfg-dot" />{{ t(`modelSettings.${status.key}`) }}</span>
    </button>

    <!-- The installation's placeholder: why it is here, and the two ways on. -->
    <div v-if="open && provider.placeholder" :id="bodyId" class="cfg-body provider__placeholder" data-testid="provider-placeholder">
      <p class="provider__placeholder-text">{{ t("modelSettings.placeholderBody") }}</p>
      <div class="provider__placeholder-acts">
        <PgButton variant="solid" data-testid="provider-placeholder-add" @click="emit('addProvider')"><template #icon><IconPlus /></template>{{ t("modelSettings.placeholderAdd") }}</PgButton>
        <PgButton variant="text" danger @click="emit('remove')">{{ t("modelSettings.removeProvider") }}</PgButton>
      </div>
    </div>

    <div v-else-if="open" :id="bodyId" class="cfg-body pg-form">
      <div class="cfg-grid">
        <PgField :label="t('modelSettings.name')" :hint="t('modelSettings.nameHint')">
          <template #default="{ id, describedby }">
            <el-input
              :id="id"
              ref="nameInput"
              :model-value="provider.name"
              :aria-describedby="describedby"
              spellcheck="false"
              autocapitalize="off"
              @update:model-value="renameProvider(provider, $event)"
            />
          </template>
        </PgField>
        <PgField :label="t('modelSettings.baseUrl')" :hint="t(holdsSavedSecret(provider.baseUrl) ? 'modelSettings.baseUrlSaved' : 'modelSettings.baseUrlHint')">
          <template #default="{ id, describedby }">
            <el-input
              :id="id"
              v-model="provider.baseUrl"
              class="is-code"
              :aria-describedby="describedby"
              placeholder="https://api.example.com/v1"
              spellcheck="false"
              autocapitalize="off"
            />
          </template>
        </PgField>
      </div>

      <!-- The key, and beside it where a restart reads it from (board 65):
           out of "Advanced", because a key pasted here lives in memory only. -->
      <div class="cfg-grid">
        <PgField :label="t('modelSettings.key')" :hint="t('modelSettings.keyHint')" :group="keySaved && !replacing">
          <template #default="{ id, describedby }">
            <div v-if="keySaved && !replacing" class="provider__key">
              <IconCheck class="provider__key-tick" />
              <span class="provider__key-text">{{ t("modelSettings.keySaved") }}</span>
              <button type="button" class="cfg-link" @click="replaceKey">{{ t("modelSettings.keyReplace") }}</button>
            </div>
            <div v-else class="provider__key-edit">
              <el-input
                :id="id"
                ref="keyInput"
                v-model="provider.keyValue"
                class="is-code"
                type="password"
                autocomplete="new-password"
                :aria-describedby="lostEnv ? `${describedby} ${lostId}` : describedby"
                :placeholder="t('modelSettings.keyPlaceholder')"
                spellcheck="false"
              />
              <button v-if="keySaved" type="button" class="cfg-link" @click="keepKey">{{ t("modelSettings.keyKeep") }}</button>
            </div>
          </template>
        </PgField>
        <PgField :label="t('modelSettings.keyEnv')" :hint="t('modelSettings.keyEnvHint')">
          <template #default="{ id, describedby }">
            <el-input
              :id="id"
              v-model="provider.keyEnv"
              class="is-code"
              :aria-describedby="describedby"
              :placeholder="keyEnvFor(provider.name) || 'MY_PROVIDER_API_KEY'"
              spellcheck="false"
              autocapitalize="off"
            />
          </template>
        </PgField>
      </div>

      <div class="provider__test">
        <PgButton :loading="isTesting" @click="runTest">{{ isTesting ? t("modelSettings.testing") : t("modelSettings.test") }}</PgButton>
        <!-- Always in the tree, so a result that arrives is announced. -->
        <span class="provider__verdict" role="status">
          <span v-if="verdict" v-tip="verdict.detail" class="cfg-verdict" :class="`is-${verdict.tone}`" data-testid="provider-verdict">
            <IconCheck v-if="verdict.tone === 'ok'" /><IconWarning v-else-if="verdict.tone === 'warn'" /><IconClose v-else />{{ verdict.text }}
          </span>
        </span>
        <button type="button" class="cfg-link" data-testid="provider-curl-open" aria-haspopup="dialog" @click="emit('previewCurl')">{{ t("modelSettings.viewCurl") }}</button>
      </div>
      <p v-if="next" class="provider__next" data-testid="provider-next">{{ next }}</p>

      <!-- The company's own CA, not trusted yet: what to get, where it goes,
           how to restart. Nothing here teaches skipping the check. -->
      <div v-if="showCertHelp" class="provider__help" data-testid="provider-cert-help">
        <button type="button" class="provider__help-head" :aria-expanded="certOpen" :aria-controls="certId" @click="certOpen = !certOpen">
          <component :is="certOpen ? IconChevronDown : IconChevronRight" class="provider__help-chevron" />
          <span>{{ t("modelSettings.certHelpTitle") }}</span>
        </button>
        <div v-if="certOpen" :id="certId">
          <ol class="provider__help-steps">
            <li>{{ t("modelSettings.certHelp1") }}</li>
            <li><i18n-t keypath="modelSettings.certHelp2" scope="global"><template #dir><code>init/ca/</code></template><template #file><code>init/ca/company-ca.pem</code></template></i18n-t></li>
            <li><i18n-t keypath="modelSettings.certHelp3" scope="global"><template #command><code>bash deploy.sh restart</code></template></i18n-t></li>
          </ol>
          <p class="provider__help-note">{{ t("modelSettings.certHelpNote") }}</p>
        </div>
      </div>

      <!-- What the test found, in place: one row a model, each with "Add". -->
      <div v-if="listedModels.length" class="provider__found" data-testid="provider-tested-model-list">
        <p v-if="!provider.name.trim()" class="provider__found-note">{{ t("modelSettings.testModelsNameFirst") }}</p>
        <ul v-if="!rawModelsOpen || !modelsResponse" ref="modelsList" class="provider__found-list">
          <li v-for="(model, index) in modelRows" :key="`${index}:${model.id}`" class="provider__found-item">
            <span class="provider__found-text">
              <code v-if="model.id" :id="`${listId}-model-${index}`">{{ model.id }}</code>
              <span v-else class="provider__found-sub">{{ t("modelSettings.testModelUnnamed") }}</span>
              <span class="provider__found-sub" :class="{ 'is-off': model.kind && model.kind !== 'chat' }">{{ kindText(model.kind) }}</span>
              <span v-if="model.at.state === 'elsewhere'" class="provider__found-sub">{{ t("modelSettings.testModelElsewhere", { provider: model.at.provider }) }}</span>
              <span v-else-if="model.note" class="provider__found-sub">{{ model.note }}</span>
            </span>
            <span v-if="model.at.state === 'added'" class="provider__found-added"><IconCheck />{{ t("modelSettings.testModelAdded") }}</span>
            <!-- Named by its own word and the model's: "添加 qwen3-32b". -->
            <PgButton v-else-if="model.id && model.at.state !== 'elsewhere'" :id="`${listId}-add-${index}`" size="sm" :disabled="model.at.state !== 'new' || asking.has(model.id)"
              :aria-labelledby="`${listId}-add-${index} ${listId}-model-${index}`" @click="addFromList(model, $event)">{{ t("modelSettings.addListed") }}</PgButton>
          </li>
        </ul>
        <template v-else>
          <p class="provider__found-note">{{ t("modelSettings.testModelsRawLabel") }}</p>
          <p v-if="modelsResponse.truncated" class="provider__found-note" role="status">{{ t("modelSettings.testModelsRawTruncated") }}</p>
          <pre class="provider__found-json" tabindex="0" :aria-label="t('modelSettings.testModelsRawLabel')" data-testid="provider-tested-model-json"><code>{{ formattedModelsJson }}</code></pre>
        </template>
        <div class="provider__found-foot">
          <!-- Always in the tree, so what is added is announced. -->
          <span class="provider__found-sub" role="status" data-testid="provider-tested-models-added">{{ addedCount ? t("modelSettings.testModelsUnsaved", { n: addedCount }, addedCount) : "" }}</span>
          <button v-if="modelsResponse" ref="rawToggle" type="button" class="cfg-link" :aria-pressed="rawModelsOpen" data-testid="provider-models-json-toggle" @click="rawModelsOpen = !rawModelsOpen">{{
            t(rawModelsOpen ? "modelSettings.testModelsRawHide" : "modelSettings.testModelsRawShow") }}</button>
        </div>
      </div>

      <!-- A key this run holds and a restart will not find: only empty or
           not is known here, never what the variable holds. -->
      <div v-if="lostEnv" :id="lostId" class="provider__lost" data-testid="provider-key-lost">
        <IconWarning class="provider__lost-sign" />
        <div class="provider__lost-text">
          <p>{{ t("modelSettings.keyEnvEmpty", { env: lostEnv }) }}</p>
          <p class="provider__lost-how">
            <code>{{ lostEnv }}={{ t("modelSettings.keyEnvValue") }}</code>
            <i18n-t keypath="modelSettings.keyEnvWhere" tag="span" scope="global"><template #command><code>bash deploy.sh restart</code></template></i18n-t>
          </p>
        </div>
      </div>

      <button type="button" class="cfg-fold" :aria-expanded="advancedOpen" :aria-controls="advancedId" @click="advancedOpen = !advancedOpen">
        <component :is="advancedOpen ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
        <span class="cfg-fold__name">{{ t("modelSettings.advanced") }}</span>
        <span class="cfg-fold__note">{{ t("modelSettings.advancedNote") }}</span>
      </button>
      <div v-if="advancedOpen" :id="advancedId" class="cfg-grid provider__advanced">
        <div class="cfg-stack">
          <PgField :label="t('modelSettings.headers')" :hint="t('modelSettings.headersHint')" group>
            <PairRows
              :rows="provider.headers"
              :name-label="t('modelSettings.headerName')"
              :value-label="t('modelSettings.headerValue')"
              :remove-label="t('modelSettings.removeRow')"
              :add-label="t('modelSettings.addRow')"
              :saved-label="t('modelSettings.valueSaved')"
              :replace-label="t('modelSettings.valueReplace')"
              :keep-label="t('modelSettings.valueKeep')"
              name-placeholder="X-DashScope-SSE"
              value-placeholder="enable"
            />
          </PgField>
          <div class="provider__check">
            <el-checkbox v-model="provider.allowInsecureHttp">{{ t("modelSettings.allowHttp") }}</el-checkbox>
            <span class="provider__check-hint">{{ t("modelSettings.allowHttpHint") }}</span>
          </div>
        </div>
        <div class="cfg-stack">
          <PgField :label="t('modelSettings.extraBody')" :hint="t(holdsSavedSecret(provider.extraBody) ? 'modelSettings.extraBodySaved' : 'modelSettings.extraBodyHint')" :error="extraBody.error" :ok="extraBody.ok">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="provider.extraBody"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                type="textarea"
                :rows="3"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                placeholder='{ "parameters": { } }'
                spellcheck="false"
              />
            </template>
          </PgField>
          <div class="provider__where">
            <button type="button" class="cfg-link" :aria-expanded="storageOpen" @click="storageOpen = !storageOpen">{{ t("modelSettings.whereStored") }}</button>
            <p v-if="storageOpen" class="cfg-note">{{ t("modelSettings.whereStoredBody", { path }) }}</p>
          </div>
        </div>
      </div>

      <div class="provider__foot">
        <PgButton variant="text" danger size="sm" @click="emit('remove')">{{ t("modelSettings.removeProvider") }}</PgButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* The saved key: a filled, read-only row the height of an input — it holds a
   value, but not one to edit in place. */
.provider__key {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 6px 0 10px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

/* Board 38: the tick is ink and "replace" a small button inside the box, 26 high with 8 either side. */
.provider__key-tick {
  flex: none;
  color: var(--el-text-color-primary);
}
.provider__key .cfg-link {
  height: 26px;
  padding: 0 8px;
}

.provider__key-text {
  flex: 1 1 auto;
  color: var(--el-text-color-regular);
}

.provider__key-edit {
  display: flex;
  align-items: center;
  gap: 8px;
}

/* A row of its own under the two fields: the button, what it found, and the
   curl at the far end (board 65). */
.provider__test {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  min-height: 36px;
  margin-top: 16px;
}

.provider__verdict {
  flex: 1 1 0;
  min-width: 0;
}

/* The second half of a failed test: what to do about it. */
.provider__next {
  margin: 6px 0 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

/* The installation's placeholder: a tag in words beside its address. */
.provider__tag {
  flex: none;
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: 1.25rem;
  white-space: nowrap;
}
.provider__placeholder-text {
  margin: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}
.provider__placeholder-acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
  margin-top: 12px;
}

/* The company's own CA: a quiet fold with three numbered steps. */
.provider__help {
  margin-top: 12px;
  padding: 10px 14px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.provider__help-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 28px;
  margin: 0 0 0 -2px;
  padding: 0 2px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-weight: 600;
  text-align: left;
  cursor: pointer;
}
.provider__help-head:focus-visible { outline: none; box-shadow: var(--pg-ring); }
.provider__help-chevron { flex: none; }
.provider__help-steps {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
  counter-reset: help;
}
.provider__help-steps li {
  position: relative;
  margin-top: 4px;
  padding-left: 26px;
  color: var(--el-text-color-regular);
  counter-increment: help;
  overflow-wrap: anywhere;
}
.provider__help-steps li::before {
  content: counter(help);
  position: absolute;
  top: 1px;
  left: 0;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  background: var(--el-text-color-primary);
  color: var(--el-bg-color);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: 1.125rem;
  text-align: center;
}
.provider__help-note {
  margin: 8px 0 0;
  color: var(--el-text-color-secondary);
}
.provider__help code,
.provider__lost code {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  white-space: nowrap;
}

/* What the test found, in place: a framed list, one model a row. */
.provider__found {
  margin-top: 12px;
  padding: 0 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
}
.provider__found-list {
  display: grid;
  grid-template-columns: minmax(0, 1fr) max-content;
  column-gap: 12px;
  max-height: min(360px, 50dvh);
  margin: 0;
  padding: 0;
  overflow: hidden auto;
  overscroll-behavior: contain;
  list-style: none;
}
.provider__found-item {
  display: grid;
  grid-column: 1 / -1;
  grid-template-columns: subgrid;
  align-items: center;
  min-height: 44px;
  padding: 6px 0;
  box-sizing: border-box;
}
.provider__found-item + .provider__found-item {
  border-top: 1px solid var(--el-border-color-extra-light);
}
.provider__found-text {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 10px;
  min-width: 0;
  overflow-wrap: anywhere;
}
.provider__found-text code {
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  user-select: text;
}
.provider__found-sub,
.provider__found-note {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.provider__found-note {
  margin: 10px 0 0;
}
.provider__found-added {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--pg-success-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}
.provider__found-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 4px 12px;
  min-height: 32px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.provider__found-foot:has(> span:empty:only-child) {
  display: none;
}
.provider__found-foot .cfg-link {
  margin-left: auto;
}
.provider__found-json {
  max-height: min(360px, 50dvh);
  margin: 8px 0 0;
  padding: 12px;
  overflow: auto;
  overscroll-behavior: contain;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  line-height: 1.6;
  white-space: pre;
  tab-size: 2;
}
.provider__found-json code { font: inherit; }
.provider__found-json:focus-visible { outline: none; box-shadow: var(--pg-ring); }

/* A key a restart will not find: amber, with what to write where. */
.provider__lost {
  display: flex;
  gap: 8px;
  margin-top: 12px;
  padding: 10px 14px;
  border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.provider__lost-sign {
  flex: none;
  margin-top: 3px;
  color: var(--pg-warning-text);
}
.provider__lost-text {
  min-width: 0;
  overflow-wrap: anywhere;
}
.provider__lost-text p {
  margin: 0;
}
.provider__lost-text .provider__lost-how {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  margin-top: 6px;
  color: var(--el-text-color-regular);
}
.provider__lost-how > code {
  padding: 2px 8px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
}

.provider__advanced {
  margin-top: 8px;
}

.provider__check {
  display: flex;
  flex-direction: column;
}

.provider__check :deep(.el-checkbox) {
  height: 22px;
}

.provider__check-hint {
  padding-left: 24px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.provider__where {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}

.provider__where .cfg-link {
  padding: 0;
}

.provider__foot {
  display: flex;
  align-items: center;
  min-height: 32px;
  margin-top: 8px;
}

.provider__foot :deep(.pg-btn) {
  padding: 0;
}

@media (max-width: 860px) {
  .provider__test {
    flex-wrap: wrap;
  }
}

/* A phone (board 65): what the provider is on the first line, how it stands
   on the second, so a long status ("占位：安装包带来的，发不出消息") never
   squeezes the name out of its row. */
@media (max-width: 600px) {
  .provider > .cfg-row {
    flex-wrap: wrap;
    row-gap: 0;
    padding-top: 8px;
    padding-bottom: 8px;
  }
  .provider > .cfg-row > .cfg-space {
    flex: 1 0 100%;
  }
  .provider > .cfg-row > .cfg-row__meta {
    margin-left: 24px;
  }
  .provider > .cfg-row > .cfg-row__meta,
  .provider > .cfg-row > .cfg-status {
    margin-top: 2px;
  }
  .provider > .cfg-row > .cfg-status {
    flex: 0 1 auto;
    min-width: 0;
  }
  /* The test's answer gets a line of its own under the button and the curl,
     instead of three lines squeezed between them. */
  .provider__test > .cfg-link {
    order: 1;
    margin-left: auto;
  }
  .provider__test > .provider__verdict {
    order: 2;
    flex: 1 0 100%;
  }
}
</style>
