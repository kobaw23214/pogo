<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import { confirmAction } from "./base/confirm";
import { toast } from "./base/toast";
import { api } from "@/api/client";
import type { SharedLink } from "@/api/types";
import { formatRelativeTime } from "@/agent/timeText";

/**
 * The share-link dialog: the full URL and one-click copy, and the
 * conversation's shares, each of which can be taken back ("停止分享").
 *
 * The URL shown is absolute (location.origin + the server's path): the point
 * is to paste it somewhere else. A link is a snapshot in the server's shares
 * store; taking it back makes it answer like a link that never existed
 * (core-review, GET/DELETE /api/sessions/{sid}/shares). A server without the
 * list leaves the dialog as it was: the link, its old hint, and no list.
 */
const props = defineProps<{
  modelValue: boolean;
  /** The server's public path, e.g. "/share/abc…". */
  path?: string;
  /** The conversation the link was made in, whose shares are listed. */
  sessionId?: string | null;
}>();

const emit = defineEmits<{
  "update:modelValue": [boolean];
}>();

const { t, locale } = useI18n();
const copied = ref(false);
const urlInput = ref<HTMLInputElement | null>(null);
const listEl = ref<HTMLElement | null>(null);
const body = ref<HTMLElement | null>(null);
const listId = `share-list-${useId()}`;

const open = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v),
});

/** The conversation's shares; null until read, or where the server has no list. */
const shares = ref<SharedLink[] | null>(null);
/** Taken back while this dialog was open: the link just made may be one. */
const stoppedHere = ref<ReadonlySet<string>>(new Set());
const currentId = computed(() => props.path?.split("/").filter(Boolean).pop() ?? "");
const currentStopped = computed(() => !!currentId.value && stoppedHere.value.has(currentId.value));
const url = computed(() => (props.path && !currentStopped.value ? location.origin + props.path : ""));

let loads = 0;
async function load() {
  const sid = props.sessionId;
  const mine = ++loads;
  if (!sid) { shares.value = null; return; }
  try {
    const listed = await api.listShares(sid);
    if (mine === loads) shares.value = [...(listed.shares ?? [])].sort((a, b) => b.created_at - a.created_at);
  } catch {
    // An older server has no list: the dialog stays the link alone.
    if (mine === loads) shares.value = null;
  }
}

watch(open, (v) => {
  if (!v) return;
  copied.value = false;
  stoppedHere.value = new Set();
  void load();
}, { immediate: true });
// A second answer shared while the dialog is open: the list follows.
watch(() => props.path, () => { if (open.value) void load(); });

async function copy() {
  if (!url.value) return;
  try {
    await navigator.clipboard.writeText(url.value);
    copied.value = true;
    window.setTimeout(() => (copied.value = false), 1500);
  } catch {
    // Clipboard access can be denied; the input stays selectable as the fallback.
  }
}

const what = (share: SharedLink) => share.question?.trim() || t("shareDialog.untitled");
const when = (share: SharedLink) => formatRelativeTime(share.created_at, Date.now(), locale.value);

const stopping = ref("");
async function stop(share: SharedLink) {
  const sid = props.sessionId;
  if (!sid || stopping.value) return;
  const sure = await confirmAction({
    title: t("shareDialog.stopTitle"), body: t("shareDialog.stopBody"),
    confirm: t("shareDialog.stop"), cancel: t("common.cancel"), danger: true,
  });
  if (!sure) return;
  stopping.value = share.id;
  try {
    await api.revokeShare(sid, share.id);
    await gone(share.id);
  } catch (error) {
    // 404: taken back already, from another tab or by the conversation going.
    if ((error as { status?: number } | null)?.status === 404) await gone(share.id);
    else toast(t("shareDialog.stopFailed", { reason: error instanceof Error ? error.message : String(error) }), { tone: "error" });
  } finally {
    stopping.value = "";
  }
}
async function gone(id: string) {
  const at = shares.value?.findIndex(share => share.id === id) ?? -1;
  shares.value = shares.value?.filter(share => share.id !== id) ?? null;
  stoppedHere.value = new Set([...stoppedHere.value, id]);
  toast(t("shareDialog.stopped"));
  // The button that had the focus is gone: the next row's takes it. The last
  // row goes with the list, and then the dialog's own close button does —
  // what is left to press — not the page under the dialog.
  await nextTick();
  const buttons = listEl.value?.querySelectorAll<HTMLElement>('[data-testid="share-stop"]');
  const next = buttons?.length ? buttons[Math.min(Math.max(at, 0), buttons.length - 1)] : null;
  (next ?? body.value?.closest(".el-dialog")?.querySelector<HTMLElement>(".el-dialog__headerbtn"))?.focus();
}
</script>

<template>
  <el-dialog v-model="open" :title="t('shareDialog.title')" width="520px">
    <div ref="body" class="share-body">
      <template v-if="url">
        <!-- "Until you stop sharing" only where stopping is offered: a server
             without the list keeps the old words. -->
        <p class="hint">{{ shares ? t("shareDialog.hintRevocable") : t("shareDialog.hint") }}</p>
        <div class="row">
          <input ref="urlInput" class="url" :value="url" readonly @focus="urlInput?.select()" />
          <el-button type="primary" @click="copy">
            {{ copied ? t("common.copied") : t("common.copy") }}
          </el-button>
        </div>
        <p class="warn">{{ t("shareDialog.noLogin") }}</p>
      </template>
      <p v-else-if="currentStopped" class="hint" data-testid="share-current-stopped">{{ t("shareDialog.currentStopped") }}</p>

      <!-- The conversation's shares, newest first; each can be taken back. -->
      <section v-if="shares && shares.length" class="shares" :aria-labelledby="listId" data-testid="share-list">
        <h3 :id="listId" class="shares-title">{{ t("shareDialog.listTitle") }}</h3>
        <ul ref="listEl" class="shares-rows">
          <li v-for="share in shares" :key="share.id" class="share-row" :data-share-id="share.id">
            <span class="share-text">
              <span class="share-q">{{ what(share) }}</span>
              <span class="share-meta">{{ when(share) }}<template v-if="share.id === currentId"> · {{ t("shareDialog.current") }}</template></span>
            </span>
            <PgButton variant="text" size="sm" danger :loading="stopping === share.id" :disabled="!!stopping"
              :aria-label="t('shareDialog.stopLabel', { what: what(share) })" data-testid="share-stop" @click="stop(share)">
              {{ t("shareDialog.stop") }}
            </PgButton>
          </li>
        </ul>
      </section>
    </div>
    <template #footer>
      <a v-if="url" class="open" :href="url" target="_blank" rel="noopener">{{
        t("shareDialog.open")
      }}</a>
    </template>
  </el-dialog>
</template>

<style scoped lang="scss">
.share-body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.hint {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--el-text-color-regular);
}

.row {
  display: flex;
  gap: 8px;
}

.url {
  flex: 1;
  min-width: 0;
  font: var(--pg-font-aux)/1.5 var(--pg-mono);
  padding: 7px 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-primary);
}

.warn {
  margin: 0;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}

.shares {
  margin-top: 6px;
  padding-top: 12px;
  border-top: 1px solid var(--el-border-color-lighter);
}

.shares-title {
  margin: 0 0 6px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-weight: 600;
  color: var(--el-text-color-primary);
}

.shares-rows {
  display: flex;
  flex-direction: column;
  max-height: 240px;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  list-style: none;

  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: var(--pg-radius-tag); }
}

.share-row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 44px;
  padding: 4px 0;

  & + & { border-top: 1px solid var(--el-border-color-extra-light); }
}

.share-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.share-q {
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.share-meta {
  color: var(--el-text-color-secondary);
  font-size: 0.75rem;
  line-height: 1.5;
}

.open {
  font-size: 0.8125rem;
  color: var(--pg-accent-text);
  text-underline-offset: 2px;
}
</style>
