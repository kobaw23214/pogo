import { computed, ref, watch } from "vue";
import { isDelegatedEmbed } from "@/api/delegated";
import { cssVar, themeVersion } from "@/theme";

// Putting Pogo on a home screen (parity list #2, 11-15). The manifest
// (public/manifest.json) names the app and its icons; the service worker
// (public/sw.js) is registered so the browser will install it, and so a
// notification can be shown where a page cannot construct one itself (a
// phone's browser, an app opened from the home screen). The worker caches
// nothing and handles no requests.
//
// Where the browser hands its install offer to the page (Chrome, Edge, their
// Android versions) the notification settings offer "安装"; iPhone and iPad
// Safari have no such offer, so the settings say where the share sheet's
// "添加到主屏幕" is — on those, a page gets system notifications only once it
// is opened from the home screen.

/** The browser's install offer (beforeinstallprompt), kept until it is used. */
interface InstallOffer extends Event {
  prompt(): Promise<void>;
  userChoice: Promise<{ outcome: "accepted" | "dismissed" }>;
}

const offer = ref<InstallOffer | null>(null);
/** Installed while this page was open, or opened as the installed app. */
export const appInstalled = ref(false);

/** Whether the page can offer to install itself: the browser has handed its offer over. */
export const canInstall = computed(() => !!offer.value && !appInstalled.value);

/** Whether this page was opened as the installed app: from a home screen or in an app window of its own. */
export function openedAsApp(
  media: ((query: string) => { matches: boolean }) | undefined = typeof matchMedia === "function" ? matchMedia : undefined,
  nav: { standalone?: boolean } | undefined = typeof navigator === "undefined" ? undefined : (navigator as unknown as { standalone?: boolean }),
): boolean {
  if (nav?.standalone === true) return true;
  return !!media && ["standalone", "fullscreen", "minimal-ui", "window-controls-overlay"].some((mode) => media(`(display-mode: ${mode})`).matches);
}

/**
 * Whether this is Safari on an iPhone or iPad, not yet opened from the home
 * screen: the one place the way in is the share sheet, said in words. An iPad
 * may present itself as a Mac; it gives itself away by its touch points.
 */
export function addToHomeByHand(
  ua: string = typeof navigator === "undefined" ? "" : navigator.userAgent,
  touchPoints: number = typeof navigator === "undefined" ? 0 : navigator.maxTouchPoints || 0,
  asApp: boolean = openedAsApp(),
): boolean {
  if (asApp) return false;
  const apple = /iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && touchPoints > 1);
  // Other browsers on iOS say who they are; only Safari adds to the home screen there.
  const safari = /Safari\//.test(ua) && !/CriOS|FxiOS|EdgiOS|OPiOS|YaBrowser|DuckDuckGo/.test(ua);
  return apple && safari;
}

/** The browser's install offer arrived: kept for the settings' "安装". The browser's own mini-bar on a phone is left alone. */
export function keepInstallOffer(event: Event): void {
  if (typeof (event as Partial<InstallOffer>).prompt === "function") offer.value = event as InstallOffer;
}

/** Shows the browser's own install dialog. True when the person said yes. */
export async function installApp(): Promise<boolean> {
  const pending = offer.value;
  if (!pending) return false;
  offer.value = null; // an offer can be shown once
  try {
    await pending.prompt();
    const { outcome } = await pending.userChoice;
    if (outcome === "accepted") appInstalled.value = true;
    return outcome === "accepted";
  } catch {
    return false;
  }
}

let worker: Promise<ServiceWorkerRegistration | null> = Promise.resolve(null);

/** The app's service worker once it is running, or null where there is none (an insecure address, an embedded page). */
export function appWorker(): Promise<ServiceWorkerRegistration | null> {
  return worker;
}

/**
 * Registers the worker, listens for the browser's install offer, and keeps the
 * address bar (and an installed app's title bar) in the skin's page colour.
 * Once, from main.ts. A page inside another site's frame does none of it.
 */
export function installAppSupport(): void {
  if (typeof window === "undefined" || isDelegatedEmbed) return;
  let framed = true;
  try { framed = window.top !== window; } catch { /* a cross-origin parent: framed */ }
  if (framed) return;
  appInstalled.value = openedAsApp();
  window.addEventListener("beforeinstallprompt", keepInstallOffer);
  window.addEventListener("appinstalled", () => {
    appInstalled.value = true;
    offer.value = null;
  });
  const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
  if (meta) watch(themeVersion, () => { meta.content = cssVar("--el-bg-color-page", meta.content); }, { immediate: true });
  if (!window.isSecureContext || !("serviceWorker" in navigator)) return;
  worker = navigator.serviceWorker
    .register("/sw.js", { scope: "/", updateViaCache: "none" })
    .then(() => navigator.serviceWorker.ready)
    .catch(() => null);
}
