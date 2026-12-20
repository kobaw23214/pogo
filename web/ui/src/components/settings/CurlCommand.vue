<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import { toast } from "@/components/base";
import { tokenize } from "../highlight";

defineOptions({ inheritAttrs: false });
const props = defineProps<{ text: string }>();
const { t } = useI18n();
const preview = ref<HTMLElement | null>(null);
// Keep actual line breaks in the DOM, including shell continuations, so a
// manual selection copies exactly the same command as the button.
const tokens = computed(() => tokenize(props.text, "shell"));
const manual = ref(false);
watch(() => props.text, () => { manual.value = false; });

async function copy() {
  const target = preview.value;
  const text = props.text;
  if (!target || !text) return;
  const copied = await copyPlainText(text, target.parentElement);
  if (!target.isConnected || preview.value !== target || text !== props.text) return;
  manual.value = !copied;
  if (copied) {
    toast(t("common.copied"), { tone: "success" });
    return;
  }
  target.focus({ preventScroll: true });
  window.getSelection()?.selectAllChildren(target);
}

defineExpose({ copy });
</script>

<template>
  <pre ref="preview" v-bind="$attrs" class="curl-pre" tabindex="0" dir="ltr"><code><span
    v-for="(token, i) in tokens" :key="i" :class="token.kind">{{ token.text }}</span></code></pre>
  <p v-if="manual" class="hint curl-manual" role="status">{{ t("modelSettings.curlManual") }}</p>
</template>
