<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, triggerRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { announce } from "@/a11y/announce";
import { usePhoneLayout } from "@/agent/phoneLayout";
import type { ConflictChoice, DependencyReview, ImportResult } from "@/api/webDependencies";
import { PgButton, toast } from "@/components/base";
import { Clock } from "@/components/icons/lineIcons";
import DialogSteps from "./DialogSteps.vue";
import ImportCheck, { type Room } from "./ImportCheck.vue";
import ImportEach, { type Compared } from "./ImportEach.vue";
import ImportOutcome from "./ImportOutcome.vue";
import ImportPick, { type PickProblem } from "./ImportPick.vue";
import { adminProblem, dependencyReason } from "./adminProblem";
import { sayBytes } from "./amounts";
import { amountIn } from "./cacheScope";
import { askFill } from "./seekCard";
import type { DependenciesStore } from "./useDependencies";
import { sayWhen } from "./whenWords";
import "./depsDialog.scss";

/**
 * Bringing dependencies in (ui-details 63): one dialog, three steps. ① the
 * file, and nothing else; ② what it has and where it goes, which waits here
 * until it is chosen, with nothing changed meanwhile; ③ what became of it.
 * Files that are different are chosen one by one in ② where that is asked for
 * (63 二), and the dialog widens for it. `resume` opens it at ② on the import
 * that waits. A proxy that cannot wait for a summary takes an export in one
 * step, as it always did.
 */
const props = defineProps<{ open: boolean; resume?: boolean; store: DependenciesStore }>();
const emit = defineEmits<{ close: []; clean: [] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.cache.importing.${key}`, params);
const sayReview = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.cache.reviewing.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const phone = usePhoneLayout();

/** A proxy that waits for a summary of every import; an older one takes an export at once. */
const checked = computed(() => props.store.hasSummary.value);
const step = ref<"pick" | "check" | "done" | "gone">("pick");
const file = shallowRef<File | null>(null);
const phase = ref<"" | "sending" | "checking">("");
const part = ref(0);
const problem = shallowRef<PickProblem | null>(null);
const review = shallowRef<DependencyReview | null>(null);
const loading = ref(false);
/** Where it goes, and what becomes of the files that are different. */
const intoBase = ref(false);
const choice = ref<"keep" | "take" | "each">("keep");
/** What the files that are not chosen one by one get: the last "all" that was chosen. */
const rest = ref<ConflictChoice>("keep");
const choices = shallowRef(new Map<string, ConflictChoice>());
const busy = ref<"" | "commit" | "discard">("");
const error = ref("");
const result = shallowRef<ImportResult | null>(null);
const resultBase = ref(false);
const compared = shallowRef(new Map<string, Compared>());
const body = ref<HTMLElement | null>(null);
const pick = ref<InstanceType<typeof ImportPick> | null>(null);
let abort: AbortController | null = null;

// While a file goes up, a click beside the dialog does not throw it away: Cancel does.
const shown = computed({ get: () => props.open, set: (on) => { if (!on && props.open && !busy.value && !phase.value) close(); } });
const each = computed(() => step.value === "check" && choice.value === "each");
const width = computed(() => (step.value === "check" ? (each.value ? 880 : 720) : 456));

function reset() {
  abort?.abort();
  abort = null;
  step.value = "pick";
  file.value = null;
  phase.value = "";
  part.value = 0;
  problem.value = null;
  review.value = null;
  intoBase.value = false;
  choice.value = "keep";
  rest.value = "keep";
  choices.value = new Map();
  busy.value = "";
  error.value = "";
  result.value = null;
  compared.value = new Map();
}
watch(() => props.open, (now) => {
  reset();
  if (now && props.resume) void resumeReview();
}, { immediate: true });
onBeforeUnmount(() => abort?.abort());
function close() {
  reset();
  emit("close");
}

// ── ① the file ──────────────────────────────────────────────────────────────
function picked(chosen: File) {
  file.value = chosen;
  problem.value = null;
}

/** Of a refusal: what to say, and the one thing to do about it. */
function problemOf(cause: unknown): PickProblem {
  const refused = adminProblem(cause);
  const said = (cause as { details?: { details?: Record<string, string> } } | null)?.details?.details;
  switch (refused.code) {
    case "INVALID_ARCHIVE":
      switch (said?.why) {
        case "unknown":
          return { text: say("unrecognized"), action: "choose" };
        case "npm-cache":
          return { text: say("npmCache"), action: "fill" };
        case "link":
          return { text: say("link", { path: said.path ?? "" }), action: "choose" };
        case "path":
          return { text: say("unsafePath", { path: said.path ?? "" }), action: "choose" };
        case "members":
          return { text: say("tooManyMembers", { most: Number(said.most ?? 0).toLocaleString(String(locale.value)) }), action: "choose" };
      }
      return { text: say(props.store.hasLocal.value ? "damaged" : "invalid"), action: "choose" };
    case "CACHE_LIMIT":
      if (said?.most_entries) return { text: say("tooMany", { most: Number(said.most_entries).toLocaleString(String(locale.value)), base: Number(said.base_entries ?? 0).toLocaleString(String(locale.value)) }), action: "clean" };
      return { text: say("tooLarge", { limit: size(props.store.state.value?.cache.limit_bytes ?? 0) }), action: "clean" };
    case "BUSY":
      return { text: say("busy"), action: "retry" };
    case "REVIEW_WAITING":
      return { text: say("waiting"), action: "review" };
    case "NETWORK":
      return { text: say("network"), action: "retry" };
    case "DEPENDENCIES_UNAVAILABLE":
      return { text: say("down"), action: "retry" };
    default:
      return { text: say("failed", { reason: dependencyReason(refused) }), action: "retry" };
  }
}

/** Where it goes to begin with: a machine without repositories keeps what it is
 *  given in the base library; one with them, in the cache (decided 11-27). */
const firstPlace = () => props.store.hasBase.value && props.store.noRepositories.value;

async function send() {
  if (!file.value || phase.value) return;
  const mine = new AbortController();
  abort = mine;
  phase.value = "sending";
  part.value = 0;
  problem.value = null;
  try {
    const options = checked.value ? { summary: true, base: firstPlace() } : {};
    const done = await props.store.api.importArchive(file.value, {
      signal: mine.signal,
      onProgress: (now) => {
        part.value = now;
        if (now >= 1 && phase.value === "sending") {
          phase.value = "checking";
          announce(say("checking"));
        }
      },
      ...options,
    });
    if (mine.signal.aborted) return;
    void props.store.refresh();
    if (done.review) await begin(done.review);
    else finish(done, false);
  } catch (cause) {
    if (!mine.signal.aborted) problem.value = problemOf(cause);
  } finally {
    if (abort === mine) {
      abort = null;
      phase.value = "";
    }
  }
}
/** Nothing has been taken in before all of it has arrived and been read. */
function stop() {
  abort?.abort();
  abort = null;
  phase.value = "";
}

/** What a refusal asks for: another file, another place, once more. */
function act(action: NonNullable<PickProblem["action"]>) {
  switch (action) {
    case "choose":
      pick.value?.choose();
      break;
    case "retry":
      void send();
      break;
    case "review":
      void resumeReview();
      break;
    case "fill":
      close();
      // Once the dialog has given the focus back.
      setTimeout(() => askFill(), 320);
      break;
    case "clean":
      close();
      emit("clean");
      break;
  }
}

// ── ② what it has, and where it goes ───────────────────────────────────────
async function begin(waiting: DependencyReview) {
  review.value = waiting;
  const fits = waiting.fits;
  intoBase.value = fits && !fits.base ? false : fits && !fits.cache ? true : waiting.base;
  rest.value = waiting.default ?? "keep";
  choice.value = rest.value;
  choices.value = new Map();
  step.value = "check";
  await nextTick();
  // Where the keyboard goes on: the first thing of the check (63, keyboard).
  focusIn(body.value, "[data-testid=ws-admin-cache-review] :is(input, button, [tabindex='0'])");
}

async function resumeReview() {
  loading.value = true;
  problem.value = null;
  try {
    const waiting = await props.store.api.review();
    await begin(waiting);
  } catch (cause) {
    if (adminProblem(cause).code === "NO_REVIEW") step.value = "gone";
    else problem.value = problemOf(cause);
  } finally {
    loading.value = false;
  }
}

watch(choice, (now) => { if (now !== "each") { rest.value = now; choices.value = new Map(); } });
const files = computed(() => review.value?.files ?? []);
const choiceOf = (key: string): ConflictChoice => choices.value.get(key) ?? rest.value;
function chooseOne(key: string, one: ConflictChoice) {
  if (one === rest.value) choices.value.delete(key);
  else choices.value.set(key, one);
  triggerRef(choices);
}
const unlisted = computed(() => Math.max(0, (review.value?.conflicts ?? 0) - files.value.length));
/** Of the files that are different, how many stay as they are here and how many are taken. */
const counts = computed(() => {
  const all = review.value?.conflicts ?? 0;
  const take = choice.value === "each" ? files.value.filter((one) => choiceOf(one.key) === "take").length + (rest.value === "take" ? unlisted.value : 0) : choice.value === "take" ? all : 0;
  return { take, keep: all - take };
});
const room = computed<Room>(() => {
  const cache = props.store.state.value?.cache;
  if (!cache || cache.limit_entries === undefined) return {};
  return { base: cache.limit_entries - (cache.base_entries ?? 0), cache: cache.limit_bytes - amountIn(cache, "cache").bytes };
});

async function look(key: string) {
  const one = files.value.find((other) => other.key === key);
  if (!one?.text || compared.value.has(key) || !review.value) return;
  compared.value.set(key, null);
  triggerRef(compared);
  let found: Compared;
  try {
    found = await props.store.api.reviewDiff(review.value.id, key);
  } catch (cause) {
    found = { problem: adminProblem(cause).code === "NOT_TEXT" ? sayReview("notText") : sayReview("failed", { reason: dependencyReason(adminProblem(cause)) }) };
  }
  compared.value.set(key, found);
  triggerRef(compared);
}

function reasonOf(cause: unknown): string {
  const refused = adminProblem(cause);
  if (refused.code === "NO_REVIEW") return sayReview("gone");
  if (refused.code === "CACHE_LIMIT") return problemOf(cause).text;
  return sayReview("failed", { reason: dependencyReason(refused) });
}

async function commit() {
  if (!review.value || busy.value) return;
  busy.value = "commit";
  error.value = "";
  const take: string[] = [];
  const keep: string[] = [];
  if (choice.value === "each") for (const [key, one] of choices.value) (one === "take" ? take : keep).push(key);
  try {
    const where = checked.value ? { base: intoBase.value } : {};
    const done = await props.store.api.commitReview({ id: review.value.id, default: rest.value, ...(take.length ? { take } : {}), ...(keep.length ? { keep } : {}), ...where });
    void props.store.refresh();
    finish(done, checked.value ? intoBase.value : review.value.base);
  } catch (cause) {
    if (adminProblem(cause).code === "NO_REVIEW") step.value = "gone";
    else error.value = reasonOf(cause);
  } finally {
    busy.value = "";
  }
}

async function discard() {
  if (!review.value || busy.value) return;
  busy.value = "discard";
  error.value = "";
  try {
    await props.store.api.discardReview(review.value.id);
    toast(sayReview("discarded"), { tone: "success" });
    void props.store.refresh();
    busy.value = "";
    close();
  } catch (cause) {
    error.value = reasonOf(cause);
  } finally {
    busy.value = "";
  }
}

/** It waits; the card says so, and the tab of the settings has a dot. */
function later() {
  close();
}

// ── ③ what became of it ────────────────────────────────────────────────────
function finish(done: ImportResult, base: boolean) {
  result.value = done;
  resultBase.value = base;
  step.value = "done";
  void nextTick(() => focusIn(body.value?.closest?.(".el-dialog") ?? null, "[data-testid=ws-admin-cache-import-close]"));
}

/** Puts the focus on the first match below an element, where there is a page to put it on. */
function focusIn(root: Element | null | undefined, selector: string) {
  if (typeof root?.querySelector === "function") root.querySelector<HTMLElement>(selector)?.focus();
}

const steps = computed(() => [say("step.pick"), say("step.check"), say("step.done")]);
const at = computed(() => ({ pick: 0, check: 1, done: 2, gone: 1 })[step.value]);
const until = computed(() => (review.value ? sayReview("expires", { when: sayWhen(t, Date.parse(review.value.expires)) }) : ""));
const yes = computed(() => (counts.value.take ? sayReview("yesTaking", { n: counts.value.take }, counts.value.take) : sayReview("yes")));
</script>

<template>
  <el-dialog v-model="shown" :title="say('title')" :width="`min(${width}px, calc(100vw - 32px))`" class="deps-dialog" append-to-body :show-close="false" :close-on-click-modal="!phase && !busy" :close-on-press-escape="!busy" data-testid="ws-admin-cache-import-dialog">
    <div ref="body" class="import">
      <p v-if="!checked && step === 'pick'" class="import__old" data-testid="ws-admin-cache-import-old">{{ say("oldProxy") }}</p>
      <DialogSteps v-else-if="step !== 'gone'" :steps="steps" :current="at" />

      <ImportPick v-if="step === 'pick'" ref="pick" :file="file" :phase="phase" :part="part" :problem="problem" :local="store.hasLocal.value" :old="!checked" @pick="picked" @act="act" />

      <template v-else-if="step === 'check' && review">
        <ImportCheck v-model:base="intoBase" v-model:choice="choice" :review="review" :file-name="file?.name" :file-size="file?.size" :room="room" :limit="store.state.value?.cache.limit_bytes ?? 0" :placeable="checked && !!review.fits" :each="each" :phone="phone" :counts="counts">
          <template #each>
            <ImportEach v-if="each" :files="files" :total="review.conflicts" :choice-of="choiceOf" :rest="rest" :compared="(key) => compared.get(key)" :phone="phone" @choose="chooseOne" @look="look" />
          </template>
        </ImportCheck>
        <p class="import__until"><Clock class="import__clock" aria-hidden="true" />{{ until }}</p>
        <p v-if="error" class="import__error" role="alert">{{ error }}</p>
      </template>

      <ImportOutcome v-else-if="step === 'done' && result" :result="result" :base="resultBase" />

      <p v-else-if="step === 'gone'" class="import__gone" role="status" data-testid="ws-admin-cache-import-gone"><Clock class="import__clock" aria-hidden="true" />{{ sayReview("gone") }}</p>
      <p v-if="loading" class="import__loading" role="status">{{ sayReview("loading") }}</p>
    </div>

    <template #footer>
      <div class="import__foot" :class="`is-${step}`">
        <template v-if="step === 'pick'">
          <PgButton :disabled="false" data-testid="ws-admin-cache-import-cancel" @click="phase ? stop() : close()">{{ t("common.cancel") }}</PgButton>
          <PgButton variant="solid" :loading="!!phase" :disabled="!file || !!phase" data-testid="ws-admin-cache-import-yes" @click="send">{{ checked ? say("yesCheck") : say("yes") }}</PgButton>
        </template>
        <template v-else-if="step === 'check'">
          <PgButton danger class="import__discard" :loading="busy === 'discard'" :disabled="!!busy" data-testid="ws-admin-cache-review-discard" @click="discard">{{ sayReview("discard") }}</PgButton>
          <span class="import__gap" />
          <PgButton :disabled="!!busy" data-testid="ws-admin-cache-review-later" @click="later">{{ sayReview("later") }}</PgButton>
          <PgButton variant="solid" :loading="busy === 'commit'" :disabled="!!busy" data-testid="ws-admin-cache-review-yes" @click="commit">{{ yes }}</PgButton>
        </template>
        <template v-else-if="step === 'gone'">
          <PgButton data-testid="ws-admin-cache-import-again" @click="reset">{{ say("again") }}</PgButton>
          <PgButton variant="solid" data-testid="ws-admin-cache-import-close" @click="close">{{ say("close") }}</PgButton>
        </template>
        <PgButton v-else variant="solid" data-testid="ws-admin-cache-import-close" @click="close">{{ say("close") }}</PgButton>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.import {
  color: var(--el-text-color-primary);
}

.import__old {
  margin: 0 0 14px;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.import__until,
.import__gone {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 14px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.import__gone {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.import__clock {
  flex: none;
  width: 13px;
  height: 13px;
  margin-top: 3px;
}

.import__error,
.import__loading {
  margin: 10px 0 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.import__loading {
  color: var(--el-text-color-secondary);
}

.import__foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.import__gap {
  flex: 1 1 auto;
}
</style>
