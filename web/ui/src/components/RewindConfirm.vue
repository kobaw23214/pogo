<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import { placeMenu } from "./base/menu";
import { vTip } from "./base/tip";

/**
 * "回到这里", asked beside the button that asked it (board 20): a small box,
 * not a page-wide dialog. It says how many turns go and which files come
 * back, offers to leave the files as they are, and starts on Cancel, so an
 * Enter pressed out of habit loses nothing. Esc and a click elsewhere also
 * answer no; focus goes back to the button.
 *
 *   回到这条消息之前？
 *   之后的 2 轮对话会被删除。这期间改过的文件也会还原：
 *   ┌ report.md                  新建的，会被删除 ┐
 *   └ README.md                  还原 14 行改动  ┘
 *   ☑ 同时还原文件                    [取消] [回到这里]
 *   ─────────────────────────────────────────────
 *   不删对话，只给模型腾出上下文：
 *   从这里往后整理 · 整理到这里为止
 *
 * The last two lines are the other thing a person at this button may want
 * (Claude Code's rewind menu lists them with the restores): nothing is
 * deleted, one side of the message becomes a summary for the model.
 */
export interface RewindChange { path: string; status: string; added: number; removed: number }

const props = defineProps<{
  anchor: HTMLElement | null;
  /** Turns that go: this message's and every one after it. */
  turns: number;
  /** What a restore would touch; null while it is being looked up. */
  changes: RewindChange[] | null;
  busy?: boolean;
  /**
   * Offer the two ways of keeping the conversation and having one side of
   * this message summarised instead (SummarizeConfirm asks the rest). Not in
   * a group conversation.
   */
  summarize?: boolean;
  /** A compaction is under way already: the two are there, and wait for it. */
  summarizeHeld?: boolean;
}>();
const restoreFiles = defineModel<boolean>("restoreFiles", { default: true });
const emit = defineEmits<{ cancel: []; confirm: []; summarize: [scope: "from" | "upto"] }>();
const { t } = useI18n();
const uid = useId();
const panel = ref<HTMLElement | null>(null);
const cancelButton = ref<{ $el: HTMLElement } | null>(null);
const position = ref<{ left: number; top: number } | null>(null);
const SHOWN = 5;

const hasFiles = computed(() => !!props.changes?.length);
const body = computed(() => t(hasFiles.value && restoreFiles.value ? "askActions.rewindBodyFiles" : "askActions.rewindBody", { n: props.turns }, props.turns));
function fileNote(change: RewindChange): string {
  if (change.status === "D") return t("askActions.fileDeleted");
  if (change.status !== "M") return t("askActions.fileCreated");
  const lines = change.added + change.removed;
  return lines > 0 ? t("askActions.fileModified", { n: lines }, lines) : t("askActions.fileBinary");
}

function place() {
  if (!props.anchor || !panel.value) return;
  const rect = props.anchor.getBoundingClientRect();
  const spot = placeMenu(
    { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
    { width: panel.value.offsetWidth, height: panel.value.offsetHeight },
    { width: document.documentElement.clientWidth, height: document.documentElement.clientHeight },
    "bottom-end",
  );
  position.value = { left: spot.left, top: spot.top };
}

function cancel() {
  if (props.busy) return;
  emit("cancel");
  props.anchor?.focus();
}
function onOutsidePointer(event: PointerEvent) {
  const target = event.target as Node | null;
  if (target && (panel.value?.contains(target) || props.anchor?.contains(target))) return;
  if (!props.busy) emit("cancel");
}
function onKeydown(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    cancel();
  }
}
const onResize = () => place();

onMounted(async () => {
  document.addEventListener("pointerdown", onOutsidePointer, true);
  window.addEventListener("resize", onResize);
  await nextTick();
  place();
  await nextTick();
  cancelButton.value?.$el?.focus();
});
onBeforeUnmount(() => {
  document.removeEventListener("pointerdown", onOutsidePointer, true);
  window.removeEventListener("resize", onResize);
});
// The list can arrive after the box opened, and unticking the files hides it:
// the box is placed again for its new height.
watch(() => [props.changes, restoreFiles.value], async () => { await nextTick(); place(); });
</script>

<template>
  <Teleport to="body">
    <section
      ref="panel"
      class="rewind-confirm"
      role="dialog"
      :aria-labelledby="`${uid}-title`"
      :aria-describedby="`${uid}-body`"
      data-testid="rewind-confirm"
      :style="{ left: `${position?.left ?? 0}px`, top: `${position?.top ?? 0}px`, visibility: position ? undefined : 'hidden' }"
      @keydown="onKeydown"
    >
      <h3 :id="`${uid}-title`" class="rc-title">{{ t("askActions.rewindTitle") }}</h3>
      <p :id="`${uid}-body`" class="rc-body">{{ body }}</p>
      <p v-if="changes === null" class="rc-checking">{{ t("askActions.rewindChecking") }}</p>
      <ul v-else-if="hasFiles && restoreFiles" class="rc-files">
        <li v-for="change in changes!.slice(0, SHOWN)" :key="change.path" class="rc-file">
          <!-- The name, which the end of a long path would lose; the path is the tip. -->
          <span class="rc-path" v-tip="change.path">{{ change.path.split("/").pop() || change.path }}</span>
          <span class="rc-note">{{ fileNote(change) }}</span>
        </li>
        <li v-if="changes!.length > SHOWN" class="rc-file rc-more">{{ t("askActions.moreFiles", { n: changes!.length - SHOWN }, changes!.length - SHOWN) }}</li>
      </ul>
      <!-- The choice on a line of its own, then the two answers at the right (board 20). -->
      <label v-if="hasFiles" class="rc-check">
        <input v-model="restoreFiles" type="checkbox" :disabled="busy" />
        <span>{{ t("askActions.alsoFiles") }}</span>
      </label>
      <div class="rc-foot">
        <PgButton ref="cancelButton" :disabled="busy" data-testid="rewind-cancel" @click="cancel">{{ t("askActions.cancel") }}</PgButton>
        <PgButton variant="solid" :loading="busy" data-testid="rewind-confirm-button" @click="emit('confirm')">{{ t("askActions.confirm") }}</PgButton>
      </div>
      <div v-if="summarize" class="rc-alt" role="group" :aria-labelledby="`${uid}-alt`">
        <p :id="`${uid}-alt`" class="rc-alt-label">{{ t("askActions.summarizeOr") }}</p>
        <div class="rc-alt-row">
          <button type="button" class="rc-alt-act" :disabled="busy || summarizeHeld" data-testid="summarize-from" @click="emit('summarize', 'from')">{{ t("askActions.summarizeFrom") }}</button>
          <button type="button" class="rc-alt-act" :disabled="busy || summarizeHeld" data-testid="summarize-upto" @click="emit('summarize', 'upto')">{{ t("askActions.summarizeUpTo") }}</button>
        </div>
      </div>
    </section>
  </Teleport>
</template>

<style scoped>
.rewind-confirm {
  position: fixed;
  z-index: var(--pg-z-popup);
  width: min(380px, calc(100vw - 16px));
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  color: var(--el-text-color-primary);
  /* It arrives as the other small boxes over the conversation do (the
     source card): a fade, rising 4px, on the fast step. It used to be
     there in one frame. */
  animation: rewind-confirm-in var(--pg-dur-fast) var(--pg-ease);
}
@keyframes rewind-confirm-in {
  from { opacity: 0; transform: translateY(4px); }
}
.rc-title {
  margin: 0;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}
.rc-body, .rc-checking {
  margin: 6px 0 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.rc-checking { color: var(--el-text-color-secondary); }
.rc-files {
  margin: 10px 0 0;
  padding: 0;
  list-style: none;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  overflow: hidden;
}
.rc-file {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  padding: 0 10px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.rc-file + .rc-file { border-top: 1px solid var(--el-border-color-extra-light); }
.rc-path {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-family: var(--pg-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rc-note { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.rc-more { color: var(--el-text-color-secondary); }
.rc-foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 14px;
}
.rc-check {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
}
.rc-check input { width: 16px; height: 16px; margin: 0; accent-color: var(--pg-solid); }
.rc-alt {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--el-border-color-lighter);
}
.rc-alt-label {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.rc-alt-row {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  margin-top: 4px;
}
.rc-alt-act {
  min-height: 28px;
  padding: 0 8px;
  margin-left: -8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-decoration-color: var(--el-border-color);
  text-underline-offset: 3px;
  cursor: pointer;
}
.rc-alt-act + .rc-alt-act { margin-left: 0; }
.rc-alt-act:hover:not(:disabled) { background: var(--el-fill-color-light); }
.rc-alt-act:disabled { color: var(--el-text-color-disabled); cursor: default; }
</style>
