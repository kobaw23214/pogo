import { shallowRef, type ShallowRef } from "vue";

/**
 * The toast's state: what is showing, and its clock.
 *
 * One at a time. A second toast replaces the first instead of stacking above
 * it — a toast is a receipt for the thing just done, and the receipt for the
 * previous thing stopped mattering when the next thing happened. It stays four
 * seconds, and the clock stops while the pointer or focus is on it, so its one
 * action can always be reached.
 *
 * Kept apart from the component and from the document so it can be tested as
 * plain state with a clock the test controls.
 */

export type ToastTone = "plain" | "success" | "error";

export interface ToastAction {
  label: string;
  run: () => void;
}

export interface ToastOptions {
  /** success draws a tick, error a warning sign and is announced at once. */
  tone?: ToastTone;
  /** One action at most — "Undo", "Retry". Running it closes the toast. */
  action?: ToastAction;
  /** Milliseconds on screen; four seconds unless said otherwise. */
  duration?: number;
}

export interface ToastEntry {
  id: number;
  message: string;
  tone: ToastTone;
  action?: ToastAction;
}

export interface ToastClock {
  set(run: () => void, ms: number): unknown;
  clear(handle: unknown): void;
  now(): number;
}

/** How long a toast stays when the caller does not say. */
export const TOAST_DURATION = 4000;

const realClock: ToastClock = {
  set: (run, ms) => setTimeout(run, ms),
  clear: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  now: () => Date.now(),
};

export interface ToastStore {
  /** The toast on screen, or null. */
  readonly current: Readonly<ShallowRef<ToastEntry | null>>;
  /** Show a toast, replacing any other. Returns its id. */
  show(message: string, options?: ToastOptions): number;
  /** Close the toast — only the one with this id, when an id is given. */
  dismiss(id?: number): void;
  /** Run the current toast's action and close it. */
  act(): void;
  /** Stop the clock (pointer or focus is on the toast). */
  pause(): void;
  /** Start it again with whatever time was left. */
  resume(): void;
}

export function createToastStore(clock: ToastClock = realClock): ToastStore {
  const current = shallowRef<ToastEntry | null>(null);
  let nextId = 1;
  let timer: unknown;
  let remaining = 0;
  let startedAt = 0;
  let paused = false;

  const stop = () => {
    if (timer !== undefined) clock.clear(timer);
    timer = undefined;
  };
  const start = () => {
    stop();
    startedAt = clock.now();
    const id = current.value?.id;
    timer = clock.set(() => {
      timer = undefined;
      if (current.value?.id === id) current.value = null;
    }, remaining);
  };

  return {
    current,
    show(message, options = {}) {
      const entry: ToastEntry = { id: nextId++, message, tone: options.tone ?? "plain", action: options.action };
      current.value = entry;
      remaining = Math.max(0, options.duration ?? TOAST_DURATION);
      // A replacement arrives under a pointer that may still be resting on the
      // old one; it keeps the pause it inherits until the pointer leaves.
      if (paused) stop();
      else start();
      return entry.id;
    },
    dismiss(id) {
      if (!current.value || (id !== undefined && current.value.id !== id)) return;
      stop();
      current.value = null;
    },
    act() {
      const entry = current.value;
      if (!entry) return;
      stop();
      current.value = null;
      entry.action?.run();
    },
    pause() {
      if (paused) return;
      paused = true;
      if (timer === undefined) return;
      remaining = Math.max(0, remaining - (clock.now() - startedAt));
      stop();
    },
    resume() {
      if (!paused) return;
      paused = false;
      if (current.value) start();
    },
  };
}

/** The app's one toast. */
export const toastStore = createToastStore();
