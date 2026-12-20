<script setup lang="ts">
// The file panel's code editor (CodeMirror 6): line numbers, highlighting,
// find and replace, indentation that follows the file. It only edits text: the
// panel reads, saves and settles conflicts around it as it did around the text
// box. It is loaded on demand (FilePreview), and so is each language.
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Compartment, EditorState, Transaction } from "@codemirror/state";
import { EditorView } from "@codemirror/view";
import { changeMarks } from "./changes";
import type { LineBreak } from "./fit";
import { indentOf } from "./indent";
import { languageOf, loadLanguage } from "./languages";
import { contentAttributes, createSlots, editability, editorExtensions, phrases, textOf } from "./setup";

const props = withDefaults(defineProps<{
  modelValue: string;
  /** The file's path: its extension picks the language. */
  path: string;
  /** The editor's accessible name. */
  label: string;
  /** The file's own line break, kept on save (editorFit). */
  lineBreak?: LineBreak;
  readonly?: boolean;
  /** The text the file had in the version it is compared with, where it is: changed lines are marked. */
  base?: string | null;
}>(), { lineBreak: "\n", readonly: false, base: null });
const emit = defineEmits<{ "update:modelValue": [value: string]; save: [] }>();
const { t, locale } = useI18n();
const host = ref<HTMLElement | null>(null);
const slots = createSlots();
let view: EditorView | undefined;
let syncing = false;
let languageRequest = 0;
const changes = new Compartment();
const changesOf = (base: string | null | undefined) => typeof base === "string" ? changeMarks(base) : [];

const translated = () => phrases(key => t(key));

function applyLanguage() {
  const request = ++languageRequest;
  void loadLanguage(languageOf(props.path)).then(extension => {
    if (!view || request !== languageRequest) return;
    view.dispatch({ effects: slots.language.reconfigure(extension ?? []) });
  });
}

onMounted(() => {
  if (!host.value) return;
  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: props.modelValue,
      extensions: [
        editorExtensions({
          label: props.label,
          indent: indentOf(props.modelValue, languageOf(props.path)),
          phrases: translated(),
          readonly: props.readonly,
          onSave: () => emit("save"),
        }, slots),
        changes.of(changesOf(props.base)),
        EditorView.updateListener.of(update => {
          if (update.docChanged && !syncing) emit("update:modelValue", textOf(update.state, props.lineBreak));
        }),
      ],
    }),
  });
  applyLanguage();
  // It opens because the user asked to edit: the caret goes in.
  if (!props.readonly) view.focus();
});

// A new text from outside (the panel reloaded the file) replaces the document
// without becoming an undo step.
watch(() => props.modelValue, value => {
  if (!view || value === textOf(view.state, props.lineBreak)) return;
  syncing = true;
  try {
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value }, annotations: Transaction.addToHistory.of(false) });
  } finally {
    syncing = false;
  }
});
watch(() => props.path, applyLanguage);
watch([() => props.label, locale], () => view?.dispatch({ effects: [
  slots.attributes.reconfigure(contentAttributes(props.label)),
  slots.phrases.reconfigure(EditorState.phrases.of(translated())),
] }));
watch(() => props.readonly, readonly => view?.dispatch({ effects: slots.editable.reconfigure(editability(readonly)) }));
watch(() => props.base, base => view?.dispatch({ effects: changes.reconfigure(changesOf(base)) }));
onBeforeUnmount(() => {
  languageRequest++;
  view?.destroy();
  view = undefined;
});
defineExpose({ focus: () => view?.focus() });
</script>

<template>
  <div ref="host" class="code-editor" data-testid="code-editor" />
</template>

<style scoped>
.code-editor {
  flex: 1;
  min-height: 0;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.code-editor :deep(.cm-editor) {
  flex: 1;
  min-height: 0;
}
</style>
