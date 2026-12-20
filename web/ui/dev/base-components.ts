import { createApp } from "vue";
import ElementPlus from "element-plus";
import "element-plus/dist/index.css";
import "element-plus/theme-chalk/dark/css-vars.css";
import "../src/styles.scss";
import { i18n, setLocale } from "../src/i18n";
import { applyTheme } from "../src/theme";
import BaseComponents from "./BaseComponents.vue";

// The base components (src/components/base) and the tokens they are drawn
// against, on one page, in any skin: /dev/base-components.html?theme=graphite
// No server, model or session is involved; every label is sample copy.
const query = new URLSearchParams(location.search);
applyTheme(query.get("theme") || "paper", false);
// A language pack is fetched before it is shown; mount once it is in.
void setLocale(query.get("locale") || "zh-CN").then(() => createApp(BaseComponents).use(i18n).use(ElementPlus).mount("#app"));
