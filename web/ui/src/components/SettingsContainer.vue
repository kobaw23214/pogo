<script setup lang="ts">
import { computed } from "vue";

// The one place that knows settings can render two ways: the legacy
// fullscreen dialog (attrs spread onto the dialog box, teleported to body)
// or an inline section that fills a Studio module's content area. Everything
// inside — body and the named footer controls — is the caller's real
// implementation, passed through untouched, so the two modes cannot fork.
const props = defineProps<{
  modelValue: boolean;
  embedded?: boolean;
  title?: string;
  beforeClose?: (done: () => void) => void;
  footerVisible?: boolean;
}>();
const emit = defineEmits<{ "update:modelValue": [boolean] }>();

const visible = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v),
});
</script>

<template>
  <el-dialog
    v-if="!embedded"
    v-model="visible"
    :title="title"
    fullscreen
    append-to-body
    :before-close="beforeClose"
    class="settings-dialog"
  >
    <slot />
    <template #footer><slot name="footer" /></template>
  </el-dialog>

  <!-- Inline Studio module content: same .settings-dialog name so every
       existing token-based rule in settings/settingsShared.scss keeps applying, plus
       the chrome the dialog used to provide — a definite height and a floor
       under the same footer controls. No overlay, no title, no close X. -->
  <section v-else class="settings-dialog settings-dialog-embed">
    <div class="settings-dialog-embed-body"><slot /></div>
    <footer v-if="$slots.footer && footerVisible !== false" class="settings-dialog-embed-footer">
      <slot name="footer" />
    </footer>
  </section>
</template>

<style lang="scss">
/* Unscoped, matching the settings pages' stylesheets: the embedded branch renders
   inline (no teleport), but it deliberately reuses the .settings-dialog
   class so the shared descendant rules (split, nav, panes, sections) apply
   in both modes. Only the dialog-chrome equivalents live here. */
.settings-dialog-embed {
  height: 100%;
  min-height: 0;
  overflow: hidden;
  border-radius: 0;
  background: var(--el-bg-color);

  /* Mirrors .settings-dialog .el-dialog__body: the pane scrolls, not this
     box, and .settings-split's height: 100% resolves against it. */
  .settings-dialog-embed-body {
    flex: 1;
    min-height: 0;
    overflow: hidden;
  }

  /* The same floor the dialog footer provided, so named footer controls
     (save buttons) stay reachable while the pane scrolls. Adjacent
     .el-button spacing comes from Element Plus's own sibling rule. */
  .settings-dialog-embed-footer {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: flex-end;
    padding: 10px 16px;
    border-top: 1px solid var(--el-border-color-lighter);
    background: var(--el-bg-color);
  }
  /* Narrow screens need no override here: the media rules in
     settings/settingsShared.scss reflow the split itself, exactly as inside the
     fullscreen dialog. */
}

/* The settings forms drop the outline from every input they style, which
   suits a text field — its border changes on focus — and left a checkbox or a
   radio with nothing at all to show a keyboard where it is. Those two take
   the app's ring back; important, because the rules that remove it are
   nested several classes deep. */
.settings-dialog input[type="checkbox"]:focus-visible,
.settings-dialog input[type="radio"]:focus-visible {
  outline: 2px solid var(--el-color-primary) !important;
  outline-offset: 2px;
}

/* Studio already has the workspace sidebar. Use a compact tab row for a
   module's subsections instead of placing a second sidebar beside it. */
.settings-dialog.settings-dialog-embed {
  .settings-split { flex-direction: column; gap: 0; }
  /* Drawn as the Studio's tabs (ui-details 36, base/PgTabs): 36 high, 20
     apart, the current one in ink at weight 500 over a 2px ink underline —
     no fill and no accent. */
  .settings-nav {
    flex: 0 0 auto;
    flex-direction: row;
    align-items: stretch;
    gap: 20px;
    min-height: 36px;
    padding: 0 24px;
    overflow-x: auto;
    overflow-y: hidden;
    border-bottom: 1px solid var(--el-border-color-lighter);
    scrollbar-width: none;

    &::-webkit-scrollbar { display: none; }
    .nav-group { display: none; }
    .nav-item {
      flex: 0 0 auto;
      display: inline-flex;
      align-items: center;
      margin: 0;
      padding: 0;
      border-radius: 0;
      border-bottom: 2px solid transparent;
      white-space: nowrap;
      background: transparent;
      color: var(--el-text-color-regular);
      font-size: var(--pg-font-ui);
      line-height: var(--pg-line-ui);
      font-weight: 400;
    }
    .nav-item:hover {
      background: transparent;
      color: var(--el-text-color-primary);
    }
    .nav-item.on {
      background: transparent;
      border-bottom-color: var(--el-text-color-primary);
      color: var(--el-text-color-primary);
      font-weight: 500;
    }
    /* The row scrolls sideways when it must, so it clips: the ring goes inside. */
    .nav-item:focus-visible {
      outline-offset: -2px;
      border-radius: var(--pg-radius-tag);
    }
    /* Sheet-level actions pinned to the tab row's right end — this embedded
       page has no footer bar for the MCP-serve sheet, so its save/export
       buttons live here. Sticky, so a narrow window's horizontal nav scroll
       can never hide them. */
    .nav-actions {
      margin-left: auto;
      flex: 0 0 auto;
      display: flex;
      align-items: center;
      gap: 8px;
      position: sticky;
      right: 0;
      padding: 6px 0 6px 16px;
      background: var(--el-bg-color);
    }
  }
  .settings-pane { height: auto; min-height: 0; padding: 24px; }

  @media (max-width: 720px) {
    .settings-nav { padding: 0 12px; }
    .settings-pane { padding: 18px 14px; }
  }
}
</style>
