import { nativeDisplayRect, nativePickMatches, type NativeBrowserPick, type NativeBrowserPickRequest, type NativeBrowserRect, type NativeBrowserViewport } from "./nativeBrowser";

/** A newer screenshot the worker captured and certified at the previewed
 * point. The element and rect belong to it, not to the displayed frame. */
export interface BrowserPickPreviewFrame { version: string; identity: string; jpeg: string }
export interface BrowserPickPreview {
  context_ref: string; tab_id: string; version: string; viewport: NativeBrowserViewport;
  preview_token?: string; expires_in_ms?: number;
  element: { tag: string; role: string; rect: NativeBrowserRect; fallback?: "frame" } | null;
  frame?: BrowserPickPreviewFrame;
}
export interface BrowserPickerFrame { context_ref: string; tab_id: string; version: string; viewport: NativeBrowserViewport; pixels: string }
export interface BrowserPickerPoint { x: number; y: number }
export type BrowserPickCommitRequest = NativeBrowserPickRequest & { preview_token: string };
export function pickPreviewMatches(value: BrowserPickPreview, frame: BrowserPickerFrame | null): boolean {
  if (!frame || !value || value.frame !== undefined || value.context_ref !== frame.context_ref || value.tab_id !== frame.tab_id || value.version !== frame.version || !value.viewport || value.viewport.width !== frame.viewport.width || value.viewport.height !== frame.viewport.height) return false;
  if (value.element === null) return value.preview_token === undefined;
  const element = value.element;
  return !!element && typeof element.tag === "string" && element.tag.length <= 80 && typeof element.role === "string" && element.role.length <= 80 &&
    (element.fallback === undefined || element.fallback === "frame") && /^pv_[a-f0-9]{48}$/.test(value.preview_token ?? "") &&
    typeof value.expires_in_ms === "number" && value.expires_in_ms > 0 && value.expires_in_ms <= 3000 &&
    !!element.rect && [element.rect.x, element.rect.y, element.rect.width, element.rect.height].every(Number.isFinite) &&
    !!nativeDisplayRect(element.rect, frame.viewport, frame.viewport);
}
/** The certified frame a preview carries, when its shape is acceptable: the
 * reply names that frame's version (so an older client sees a mismatch and
 * draws nothing), which differs from the screenshot the request was about. */
export function pickPreviewFrame(value: BrowserPickPreview, requested: string): BrowserPickPreviewFrame | null {
  const frame = value?.frame;
  if (!frame || typeof frame.version !== "string" || !frame.version || frame.version.length > 256 || frame.version !== value.version || frame.version === requested ||
    typeof frame.identity !== "string" || !frame.identity || typeof frame.jpeg !== "string" || !frame.jpeg || !value.element || !value.preview_token) return null;
  return frame;
}
const samePoint = (a: BrowserPickerPoint | undefined, b: BrowserPickerPoint) => a?.x === b.x && a.y === b.y;
const sameFrame = (a: BrowserPickerFrame, b: BrowserPickerFrame | null) => !!b && a.context_ref === b.context_ref && a.tab_id === b.tab_id && a.version === b.version && a.pixels === b.pixels && a.viewport.width === b.viewport.width && a.viewport.height === b.viewport.height;
const copyFrame = (frame: BrowserPickerFrame): BrowserPickerFrame => ({ ...frame, viewport: { ...frame.viewport } });
const inside = (point: BrowserPickerPoint, rect: NativeBrowserRect) => point.x >= rect.x && point.y >= rect.y && point.x < rect.x + rect.width && point.y < rect.y + rect.height;
interface Intent { serial: number; epoch: number; kind: "hover" | "commit"; point: BrowserPickerPoint; frame: BrowserPickerFrame; at: number }
export interface BrowserPickerStatus { loading: boolean; committing: boolean; pending: boolean }
export interface BrowserPickerOptions {
  frame: () => BrowserPickerFrame | null;
  preview: (request: NativeBrowserPickRequest) => Promise<BrowserPickPreview>;
  commit: (request: BrowserPickCommitRequest) => Promise<NativeBrowserPick>;
  /** Display a certified newer screenshot. Resolve with the frame now shown,
   * or null when it was not shown (superseded, another document, failed). */
  adopt?: (frame: BrowserPickPreviewFrame) => Promise<BrowserPickerFrame | null>;
  previewed: (preview: BrowserPickPreview | null, point?: BrowserPickerPoint) => void;
  committed: (pick: NativeBrowserPick) => void;
  status: (status: BrowserPickerStatus) => void;
  error: (error: unknown, kind: "hover" | "commit") => void;
  now?: () => number;
  schedule?: (callback: () => void, milliseconds: number) => ReturnType<typeof setTimeout>;
  cancel?: (timer: ReturnType<typeof setTimeout>) => void;
}

/** One actual observation at a time, plus one newest pointer intent. Pointer
 * movement invalidates results, never aborts a backend read and pretends it
 * drained. A click preempts queued hovers and always obtains a fresh token.
 * A preview may return a newer certified screenshot: its box is shown only
 * once that screenshot is displayed, and a click answered that way is not
 * committed, since the user clicked on the older pixels. */
export function createBrowserPicker(options: BrowserPickerOptions) {
  const now = options.now ?? (() => performance.now()), schedule = options.schedule ?? setTimeout, cancel = options.cancel ?? clearTimeout;
  // Hover requests start at most every SPACING ms. While the page keeps
  // changing (the last hover needed a newly certified capture), a hover also
  // waits until the pointer has rested SETTLE ms, so passing points do not
  // each cost a capture ahead of the point the pointer stops at.
  const SPACING = 24, SETTLE = 20;
  // A hover answered "the element here is changing" is asked again while the
  // pointer rests on that point, with growing delays: a carousel step, an
  // animation or a burst of updates there usually ends within a second.
  const RETRY = [150, 300, 600, 1200];
  let busy = false;
  let epoch = 0, serial = 0, closed = false, paused = false, lastStarted = -Infinity;
  let timer: ReturnType<typeof setTimeout> | undefined, retryTimer: ReturnType<typeof setTimeout> | undefined;
  let retryPoint: BrowserPickerPoint | undefined, retries = 0;
  let queued: Intent | undefined, flight: Intent | undefined;
  let pointer: BrowserPickerPoint | undefined, preview: BrowserPickPreview | null = null;
  let displayedFrame: BrowserPickerFrame | undefined;
  const publish = () => options.status({ loading: !!flight || !!queued, committing: flight?.kind === "commit" || queued?.kind === "commit", pending: paused });
  const clearPreview = () => { if (preview) { preview = null; displayedFrame = undefined; options.previewed(null); } };
  const current = (intent: Intent) => !closed && intent.epoch === epoch && intent.serial === serial;
  const active = (intent: Intent) => current(intent) && sameFrame(intent.frame, options.frame());
  const request = (intent: Intent): NativeBrowserPickRequest => ({ context_ref: intent.frame.context_ref, tab_id: intent.frame.tab_id, version: intent.frame.version, ...intent.point });
  const stopTimer = () => { if (timer !== undefined) cancel(timer); timer = undefined; };
  const stopRetry = () => { if (retryTimer !== undefined) cancel(retryTimer); retryTimer = undefined; };
  const retry = (intent: Intent) => {
    if (closed || paused || intent.kind !== "hover" || !samePoint(pointer, intent.point)) return;
    if (!samePoint(retryPoint, intent.point)) { retryPoint = { ...intent.point }; retries = 0; }
    if (retries >= RETRY.length) return;
    stopRetry();
    retryTimer = schedule(() => {
      retryTimer = undefined;
      const point = retryPoint;
      if (closed || paused || !point || !samePoint(pointer, point) || flight || queued) return;
      enqueue("hover", point, true);
    }, RETRY[retries++]!);
  };
  const stale = (message: string, code?: string) => Object.assign(new Error(message), { status: 409, ...(code ? { code } : {}) });
  const show = (intent: Intent, hit: BrowserPickPreview, frame: BrowserPickerFrame) => {
    // A click remains an explicit selection if the pointer moves, but an
    // asynchronously returned outline must not jump back under it.
    if (samePoint(pointer, intent.point)) { preview = hit; displayedFrame = frame; options.previewed(hit, intent.point); }
  };
  const pump = () => {
    if (closed || paused || flight || !queued) return;
    stopTimer();
    let wait = queued.kind === "commit" ? 0 : Math.max(0, SPACING - (now() - lastStarted));
    if (queued.kind === "hover" && busy) wait = Math.max(wait, SETTLE - (now() - queued.at));
    if (wait > 0) { timer = schedule(() => { timer = undefined; pump(); }, wait); return; }
    const intent = queued; queued = undefined;
    // The newest hover asks about whatever screenshot is displayed when its
    // request starts (a certified one may have replaced the earlier frame).
    // A click stays bound to the pixels it was made on.
    const shown = options.frame();
    if (intent.kind === "hover" && current(intent) && shown && !sameFrame(intent.frame, shown)) intent.frame = copyFrame(shown);
    if (!active(intent)) { publish(); return; }
    flight = intent; lastStarted = now(); publish();
    void (async () => {
      try {
        let hit = await options.preview(request(intent));
        if (intent.kind === "hover") busy = hit?.frame !== undefined;
        if (!active(intent)) return;
        const certified = pickPreviewFrame(hit, intent.frame.version);
        if (hit?.frame !== undefined) {
          if (!certified || !options.adopt) throw stale("Browser preview no longer matches the displayed frame");
          const adopted = await options.adopt(certified);
          if (closed || intent.epoch !== epoch || !adopted || adopted.version !== certified.version || !sameFrame(adopted, options.frame())) return;
          hit = { ...hit, frame: undefined };
          intent.frame = copyFrame(adopted);
          if (!pickPreviewMatches(hit, intent.frame) || hit.element && !inside(intent.point, hit.element.rect)) throw stale("Browser preview no longer matches the displayed frame");
          if (intent.kind === "commit") {
            // The page changed under the click. Show what is there now, with
            // its outline, and let the user confirm with another click.
            show(intent, hit, intent.frame);
            throw stale("The page changed before selection; check the refreshed frame and click again", "PICK_REVIEW");
          }
          if (intent.serial !== serial) return;
          show(intent, hit, intent.frame);
          return;
        }
        if (!pickPreviewMatches(hit, intent.frame) || hit.element && !inside(intent.point, hit.element.rect)) throw stale("Browser preview no longer matches the displayed frame");
        show(intent, hit, intent.frame);
        if (intent.kind === "commit") {
          if (!hit.element || !hit.preview_token) throw Object.assign(new Error("There is no selectable element here"), { code: "PICK_EMPTY" });
          const pick = await options.commit({ ...request(intent), preview_token: hit.preview_token });
          if (!active(intent)) return;
          if (!nativePickMatches(pick, intent.frame)) throw stale("Browser element changed before selection");
          options.committed(pick);
        }
      } catch (error) {
        const code = (error as { code?: string })?.code;
        // An old request can still reveal an underlying reader lock. Pause
        // all new observations until a fresh state read proves it drained.
        if (!closed && code === "PICK_OBSERVATION_PENDING") {
          paused = true; queued = undefined; serial++; clearPreview(); options.error(error, intent.kind);
        } else if (!closed && code === "PICK_REVIEW") options.error(error, intent.kind);
        else if (active(intent)) { clearPreview(); options.error(error, intent.kind); if (code === "PICK_TARGET_CHANGING") retry(intent); }
      } finally { if (flight === intent) flight = undefined; if (!closed) { publish(); pump(); } }
    })();
  };
  function enqueue(kind: Intent["kind"], point: BrowserPickerPoint, retrying = false) {
    if (closed) return;
    if (!retrying) stopRetry();
    if (!samePoint(retryPoint, point)) { retryPoint = undefined; retries = 0; }
    if (preview?.element && (!inside(point, preview.element.rect) || !displayedFrame || !sameFrame(displayedFrame, options.frame()))) clearPreview();
    const previous = pointer; pointer = point;
    if (flight?.kind === "commit" || queued?.kind === "commit") return;
    const frame = options.frame();
    if (!frame || ![point.x, point.y].every(Number.isFinite) || point.x < 0 || point.y < 0 || point.x >= frame.viewport.width || point.y >= frame.viewport.height) { invalidate(); return; }
    if (paused) return;
    if (kind === "hover" && samePoint(previous, point) && (queued || flight || preview) && (!displayedFrame || sameFrame(displayedFrame, frame))) return;
    queued = { serial: ++serial, epoch, kind, point: { ...point }, frame: copyFrame(frame), at: now() };
    if (kind === "commit") stopTimer();
    publish(); pump();
  }
  function invalidate() { epoch++; serial++; queued = undefined; pointer = undefined; stopTimer(); stopRetry(); retryPoint = undefined; retries = 0; clearPreview(); if (!closed) publish(); }
  return {
    hover(point: BrowserPickerPoint) { enqueue("hover", point); },
    click(point: BrowserPickerPoint) { enqueue("commit", point); },
    invalidate,
    get pending() { return paused; },
    /** Call only after a newly requested bound state reports pending=false. */
    drained() {
      if (!paused || closed) return;
      paused = false;
      const point = pointer; pointer = undefined;
      publish(); if (point) enqueue("hover", point);
    },
    close() { if (closed) return; closed = true; invalidate(); },
  };
}
