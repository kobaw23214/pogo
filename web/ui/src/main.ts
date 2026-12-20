import { createApp } from "vue";
// The Element Plus components the app uses, with their styles. First, so that
// everything below can override them.
import { installElementPlus } from "./elementPlus";
// Element's dark variables, scoped to html.dark by the framework, so a light skin
// never sees them. Imported even though src/theme sets the same variables inline:
// this file also carries the couple of dozen tokens no skin declares (the mask
// ramps, the overlay tints), and on a dark skin those are better off dark than
// left at their light defaults. Inline properties still win wherever both exist.
import "element-plus/theme-chalk/dark/css-vars.css";
// Vue Flow's default chrome (workflow canvas). Imported before styles.scss so
// the token overrides there win: every Vue Flow class that carries a colour is
// re-stated against --pg-wf-* tokens, and the skins inherit it whole.
import "@vue-flow/core/dist/style.css";
import "@vue-flow/core/dist/theme-default.css";
import "@vue-flow/controls/dist/style.css";
import "@vue-flow/minimap/dist/style.css";
import "./styles.scss";
import App from "./App.vue";
import { i18n, localeReady } from "./i18n";
import { initTheme } from "./theme";
import { installAnnouncer } from "./a11y/announce";
import { installRegionKeys } from "./a11y/regions";
import { installAppSupport } from "./agent/appInstall";

// The skin is written onto <html> before the app mounts, so the first frame is
// already in the right colours — applying it from a component's onMounted would
// paint the fallback skin once and then repaint, which on a dark skin is a white
// flash in a dark room.
initTheme();

import { isStaleChunkError, reloadOnceForStaleChunk, clearStaleChunkGuard } from "./staleChunk";

// The xterm chunk loads lazily from the shell panel and reports through the
// global error event rather than a runtime catch — same healing, same guard.
window.addEventListener("error", (e) => {
  if (isStaleChunkError(e.message)) reloadOnceForStaleChunk();
});

// Only the language about to be shown is fetched, and it is a chunk of its
// own. Mounting has to wait for it: a frame rendered before its strings are in
// would show message keys. index.html preloads that chunk, so the wait is
// normally over by the time this module runs.
void localeReady.then(() => {
  createApp(App).use(i18n).use(installElementPlus).mount("#app");
  // Keyboard and screen reader (ui-details 45, 46): F6 between the page's
  // areas, and the one pair of live regions, there before anything is said.
  installRegionKeys();
  installAnnouncer();
  // On a home screen (parity list #2): the service worker, the browser's
  // install offer, and the skin's page colour in the address bar.
  installAppSupport();

  // The app booted with fresh chunks: a later stale-tab reload is legitimate
  // again, so the loop guard only ever covers one page life.
  clearStaleChunkGuard();
});
