// Element Plus, as much of it as the app uses.
//
// `app.use(ElementPlus)` registers every component the library has — about a
// hundred, table and date picker and tree among them — and its one stylesheet
// styles them all. The app uses eighteen. Naming those instead lets the
// bundler leave the rest out: the entry chunk went from 713 KB to 170 KB, the
// library's share of the stylesheet from 358 KB to 122 KB.
//
// A template that uses an Element component not listed here gets an unknown
// element where the component should be — nothing to see — and Vue only says
// so in a development console. elementPlus.test.ts reads every template in
// src and fails when a tag is missing from this file, or when this file still
// carries one that no template uses any more.
import { defineComponent, h, type App } from "vue";
import {
  ElButton, ElCheckbox, ElConfigProvider, ElDialog, ElDrawer, ElDropdown, ElEmpty, ElForm, ElIcon, ElImage, ElInput,
  ElInputNumber, ElMessage, ElMessageBox, ElPopover, ElRadio, ElSelect, ElSlider, ElSwitch, ElTooltip,
} from "element-plus";

// The styles of those components and of the parts they are built from: a
// select brings the popper, the scrollbar and the tag, a message its badge.
// The library says which stylesheets a component needs in
// es/components/<name>/style/css.mjs; the test follows those files and fails
// when this list falls short of them or carries one nothing needs.
//
// The order is the order these blocks have in the library's one stylesheet,
// dist/index.css, which is what the app used until now — shared variables and
// transitions first, the popper last. Keeping it means two rules of the same
// weight still win and lose as they did. The test holds that too.
//
// Checked against that stylesheet rule by rule when this list was made
// (scripts/element-plus-styles.mjs repeats the check): every rule in these
// files is in it unchanged, and of the 2,069 rules left out, one applies to
// anything the app renders — see elementPlus.css.
import "element-plus/theme-chalk/base.css";
import "element-plus/theme-chalk/el-badge.css";
import "element-plus/theme-chalk/el-button-group.css";
import "element-plus/theme-chalk/el-button.css";
import "element-plus/theme-chalk/el-checkbox-group.css";
import "element-plus/theme-chalk/el-checkbox.css";
import "element-plus/theme-chalk/el-config-provider.css";
import "element-plus/theme-chalk/el-dialog.css";
import "element-plus/theme-chalk/el-drawer.css";
import "element-plus/theme-chalk/el-dropdown.css";
import "element-plus/theme-chalk/el-dropdown-item.css";
import "element-plus/theme-chalk/el-dropdown-menu.css";
import "element-plus/theme-chalk/el-empty.css";
import "element-plus/theme-chalk/el-form-item.css";
import "element-plus/theme-chalk/el-form.css";
import "element-plus/theme-chalk/el-image-viewer.css";
import "element-plus/theme-chalk/el-image.css";
import "element-plus/theme-chalk/el-input.css";
import "element-plus/theme-chalk/el-input-number.css";
import "element-plus/theme-chalk/el-message-box.css";
import "element-plus/theme-chalk/el-message.css";
import "element-plus/theme-chalk/el-overlay.css";
import "element-plus/theme-chalk/el-popover.css";
import "element-plus/theme-chalk/el-radio-button.css";
import "element-plus/theme-chalk/el-radio-group.css";
import "element-plus/theme-chalk/el-radio.css";
import "element-plus/theme-chalk/el-scrollbar.css";
import "element-plus/theme-chalk/el-option.css";
import "element-plus/theme-chalk/el-option-group.css";
import "element-plus/theme-chalk/el-select.css";
import "element-plus/theme-chalk/el-slider.css";
import "element-plus/theme-chalk/el-switch.css";
import "element-plus/theme-chalk/el-tag.css";
import "element-plus/theme-chalk/el-tooltip.css";
import "element-plus/theme-chalk/el-popper.css";
import "./elementPlus.css";

/**
 * What the library's own installer does, for this list: a component installs
 * itself and the parts that only make sense inside it (a dropdown its menu
 * and items, a select its options, a form its items, a radio and a checkbox
 * their groups and buttons). The two services are installed so that what they
 * render — a message box with a component in it — belongs to this app and
 * finds its translations.
 */
export function installElementPlus(app: App): void {
  for (const component of [
    ElButton, ElCheckbox, ElConfigProvider, ElDialog, ElDrawer, ElDropdown, ElEmpty, ElForm, ElImage, ElInput,
    ElInputNumber, ElPopover, ElRadio, ElSelect, ElSlider, ElSwitch, ElTooltip,
  ]) app.use(component);
  // An icon is hidden from a screen reader unless it says so (ui-details 46):
  // it sits beside words, or in a button that has a name, and read out it is
  // only "image". <el-icon aria-hidden="false" aria-label="…"> for the rare
  // icon that stands alone.
  app.component("ElIcon", defineComponent({
    name: "ElIcon",
    inheritAttrs: false,
    setup(_, { attrs, slots }) {
      return () => h(ElIcon, { "aria-hidden": "true", ...attrs }, slots);
    },
  }));
  app.use(ElMessage);
  app.use(ElMessageBox);
}
