<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import { placeMenu } from "./base/menu";

/**
 * "从这里往后整理" and "整理到这里为止", asked beside the button the person
 * came from (RewindConfirm offers the two; docs/compact-at.md). Nothing on
 * the page is deleted: one side of the message becomes a summary for the
 * model, and the box says which side and that the conversation stays. One
 * line may say what the summary should keep.
 *
 *   从这条消息起整理成摘要？
 *   这条消息和它之后的对话会整理成一段摘要交给模型，这条消息之前的内容
 *   原样保留。页面上的对话都还在，也还能回到其中任何一条。
 *   摘要里要留什么（可选）
 *   [ 例如：保留测试命令和还没解决的问题            ]
 *                                         [取消] [整理]
 *
 * It opens on the field, since typing there or pressing Enter are the two
 * things to do next; Esc and a click elsewhere answer no, and focus goes back
 * to the button.
 */
const props = defineProps<{
  anchor: HTMLElement | null;
  scope: "from" | "upto";
  busy?: boolean;
}>();
const keep = defineModel<string>("keep", { default: "" });
const emit = defineEmits<{ cancel: []; confirm: [] }>();
const { t } = useI18n();
const uid = useId();
const panel = ref<HTMLElement | null>(null);
const field = ref<HTMLInputElement | null>(null);
const position = ref<{ left: number; top: number } | null>(null);

const title = computed(() => t(props.scope === "from" ? "askActions.summarizeFromTitle" : "askActions.summarizeUpToTitle"));
const body = computed(() => t(props.scope === "from" ? "askActions.summarizeFromBody" : "askActions.summarizeUpToBody"));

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
function confirm() {
  if (!props.busy) emit("confirm");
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
  field.value?.focus();
});
onBeforeUnmount(() => {
  document.removeEventListener("pointerdown", onOutsidePointer, true);
  window.removeEventListener("resize", onResize);
});
</script>

<template>
  <Teleport to="body">
    <section
      ref="panel"
      class="summarize-confirm"
      role="dialog"
      :aria-labelledby="`${uid}-title`"
      :aria-describedby="`${uid}-body`"
      :data-scope="scope"
      data-testid="summarize-confirm"
      :style="{ left: `${position?.left ?? 0}px`, top: `${position?.top ?? 0}px`, visibility: position ? undefined : 'hidden' }"
      @keydown="onKeydown"
    >
      <h3 :id="`${uid}-title`" class="sc-title">{{ title }}</h3>
      <p :id="`${uid}-body`" class="sc-body">{{ body }}</p>
      <form class="sc-form" @submit.prevent="confirm">
        <label :for="`${uid}-keep`" class="sc-label">{{ t("askActions.summarizeKeep") }}</label>
        <input
          :id="`${uid}-keep`"
          ref="field"
          v-model="keep"
          class="sc-field"
          type="text"
          maxlength="500"
          autocomplete="off"
          :placeholder="t('askActions.summarizeKeepHint')"
          :disabled="busy"
          data-testid="summarize-keep"
        />
        <div class="sc-foot">
          <PgButton :disabled="busy" data-testid="summarize-cancel" @click="cancel">{{ t("askActions.cancel") }}</PgButton>
          <PgButton variant="solid" type="submit" :loading="busy" data-testid="summarize-confirm-button">{{ t("askActions.summarizeConfirm") }}</PgButton>
        </div>
      </form>
    </section>
  </Teleport>
</template>

<style scoped>
.summarize-confirm {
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
  animation: summarize-confirm-in var(--pg-dur-fast) var(--pg-ease);
}
@keyframes summarize-confirm-in {
  from { opacity: 0; transform: translateY(4px); }
}
.sc-title {
  margin: 0;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}
.sc-body {
  margin: 6px 0 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.sc-form { margin: 12px 0 0; }
.sc-label {
  display: block;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.sc-field {
  box-sizing: border-box;
  width: 100%;
  height: 32px;
  margin-top: 6px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
}
.sc-field::placeholder { color: var(--el-text-color-placeholder); }
.sc-field:disabled { background: var(--el-fill-color-light); color: var(--el-text-color-disabled); }
.sc-foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 14px;
}
</style>
