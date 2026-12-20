<script setup lang="ts">
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import TodoMark from "./tools/TodoMark.vue";
import { Check, ChevronUp } from "@/components/icons/lineIcons";
import { formatDuration } from "@/agent/timeText";
import { vFold } from "@/agent/foldMotion";
import type { TodoItem } from "@/api/types";

/**
 * The plan, pinned above the composer.
 *
 * The task list used to exist only as a tool-call card inside the scrolling
 * transcript, which meant it scrolled away: a plan written on turn 7 was off
 * screen by turn 11, exactly when "which step are we on" is the question. Pinned,
 * it answers that without scrolling back, and the steps visibly tick over as the
 * run works through them.
 *
 * It lives in the composer column rather than in the scroller, so it is fixed by
 * position and needs no sticky rules — and it sits next to the other things
 * decided here (the context warning, the model picker) rather than in the topbar,
 * which is for facts about the session and not about this run.
 *
 * Collapsed is the default and it is not "hidden": one line carrying how far
 * along, what is being worked on, and whether anything is stuck. That is the
 * state it spends almost all its life in; expanding is for when the order of what
 * is left matters.
 *
 * The choice is not persisted, which is a reversal. It used to be remembered
 * across sessions on the grounds that it is a preference about screen space —
 * true, but the consequence was that opening it once left every later run
 * starting expanded, a checklist eating a third of the composer column before
 * anyone had asked it anything. Collapsed is right for the first look at a plan;
 * a fresh page gets it, and within the session the choice sticks.
 */
const props = defineProps<{
  todos: TodoItem[];
  /**
   * busy says a run is in flight. It only changes how the live step is drawn —
   * the breathing dot instead of a caret — and that is worth the prop: between
   * two of the model's own list writes nothing else here moves, and a still
   * bar during a four-minute tool call is indistinguishable from a stuck one.
   */
  busy?: boolean;
  /** When this plan's question was sent (epoch ms): "took 16 s" counts from here. */
  startedAt?: number;
  /**
   * When the list was last written (epoch ms), once the turn that wrote it has
   * settled: the step in progress began then. Absent while that turn is still
   * in flight — the bar saw the write happen and uses its own clock.
   */
  writtenAt?: number;
}>();

const { t } = useI18n();

// The old persisted preference. Removed rather than left behind: it is what makes
// a returning user's bar open by itself, and reading it here is the only thing
// that gave it meaning.
try { globalThis.localStorage?.removeItem("pogo.todoBar.open"); } catch { /* storage refused */ }

const open = ref(false);

const total = computed(() => props.todos.length);
// Cancelled counts as settled, not as outstanding: a plan of five with two
// dropped is 3/3 rather than 3/5 forever, and the alternative reads as a run that
// stalled. The list below still shows them struck through, so nothing is hidden.
//
// Blocked settles too. It is an outcome — the completion rule sends failures here
// — and a bar that treats it as outstanding says a finished run is unfinished,
// which is the same lie in the other direction. The badge is what makes sure it
// is not read as success.
const settled = computed(
  () => props.todos.filter((x) => x.status !== "pending" && x.status !== "in_progress").length,
);
const done = computed(() => props.todos.filter((x) => x.status === "completed").length);
const current = computed(() => props.todos.find((x) => x.status === "in_progress"));
const stuck = computed(() => props.todos.filter((x) => x.status === "blocked"));
const blocked = computed(() => stuck.value.length);
const allSettled = computed(() => total.value > 0 && settled.value === total.value);

/**
 * The fill, and the one place this component does not simply count.
 *
 * Counting settled items is honest and reads as broken: the model writes its list
 * when a step finishes, so a bar keyed to completions sits still for the entire
 * length of a step and then jumps a whole segment. On a four-item plan that is a
 * bar which is wrong — visibly behind what the header line says — most of the
 * time it is on screen.
 *
 * So a step in progress is worth part of a step. Not a fabricated ramp that
 * creeps forward on a timer, which would be inventing progress nobody reported:
 * one fixed fraction, moving exactly when the model says a step has started.
 * Starting step 3 of 4 shows half of the third segment filled, which is both what
 * the header says and the reading a person would give it unprompted.
 */
const IN_PROGRESS_CREDIT = 0.5;
const pct = computed(() => {
  if (!total.value) return 0;
  const credit = settled.value + (current.value ? IN_PROGRESS_CREDIT : 0);
  return Math.min(100, Math.round((credit / total.value) * 100));
});

// The count is completions over total, unchanged: "3/4" is the plainest possible
// statement and the one the transcript's inline cards make too. Settled-but-not-
// completed items are the badge's job, not this number's.
const label = computed(() => `${done.value} / ${total.value}`);

// Which of the four states the head is in. One computed rather than four
// conditions in the template, so the glyph, the tint and the text cannot end up
// describing different things.
//
// None of them is an alarm (user, 2026-12-04: a run that finished with a hitch
// on the way is not to wear the warning mark). What the bar knows is the plan,
// and no state of a plan needs someone this second: a confirmation or a
// question that does has its own card above the composer.
//
//   done     every step settled, none blocked: done, or done and dropped.
//   held     every step settled and some blocked. The run has gone as far as
//            it can, and what happens to the blocked step is the person's to
//            say — "等你决定", in the accent that says a thing waits on them
//            (the sidebar's 等你确认, board 01), not in the warning's amber.
//   running  a step in progress and a run on it.
//   idle     between two steps, or stopped with steps left.
const phase = computed<"done" | "held" | "running" | "idle">(() => {
  // Cancelled steps settle a plan without completing it; a plan with nothing
  // completed at all is not shown as a success.
  if (allSettled.value) return blocked.value ? "held" : done.value ? "done" : "idle";
  if (current.value) return props.busy ? "running" : "idle";
  return "idle";
});
// "3 步全部完成", or what was done and what was dropped.
const doneText = computed(() => done.value === total.value
  ? t("todoBar.allDone", { n: total.value })
  : t("todoBar.doneCancelled", { done: done.value, n: total.value - done.value }));
// Held, the line names the step that is waiting — or how many are.
const heldText = computed(() => blocked.value === 1 ? stuck.value[0].task : t("todoBar.blocked", { n: blocked.value }));

// One segment per step (board 03): done, the live one, the rest.
const segments = computed(() => props.todos.map((x) => x.status === "completed" ? "done" : x.status === "in_progress" ? "live" : x.status === "blocked" ? "blocked" : x.status === "cancelled" ? "cancelled" : "todo"));

// Finished, the bar says so for a moment and then gives its place back (board
// 03; acceptance 3: it used to stay as "4 个步骤已全部完成" for the rest of the
// conversation). A plan that was already finished when the bar appeared — an
// older conversation, a reload — is not shown at all. The bar is keyed by the
// plan, so a new plan brings it back.
const LINGER_MS = 4000;
const hidden = ref(phase.value === "done" && !props.busy);
let lingerTimer: ReturnType<typeof setTimeout> | undefined;
watch([phase, () => props.busy], ([now, busy]) => {
  clearTimeout(lingerTimer);
  if (now === "done" && !busy) lingerTimer = setTimeout(() => { hidden.value = true; }, LINGER_MS);
  else hidden.value = false;
});
onBeforeUnmount(() => clearTimeout(lingerTimer));

// "用时 16 秒" on the finished bar (board 03): from the question to the moment
// the last step was ticked, which this bar saw happen — a plan that was already
// finished when it appeared is never shown.
const took = ref("");
watch(phase, (now) => {
  if (now !== "done") { took.value = ""; return; }
  const span = props.startedAt ? Date.now() - props.startedAt : 0;
  const text = formatDuration(span);
  took.value = text ? t("todoBar.took", { time: text }) : "";
}, { immediate: true });

// "进行中 · 8 秒" on the open list's live row: since the write that started the
// step. It only counts while it can be seen — the list open, a run in flight.
const seenAt = ref(Date.now());
watch(() => current.value?.task, () => { seenAt.value = Date.now(); });
const now = ref(Date.now());
let clock: ReturnType<typeof setInterval> | undefined;
watch([open, () => props.busy, current], ([isOpen, busy, step]) => {
  clearInterval(clock);
  if (!isOpen || !busy || !step) return;
  now.value = Date.now();
  clock = setInterval(() => { now.value = Date.now(); }, 1000);
}, { immediate: true });
onBeforeUnmount(() => clearInterval(clock));
const stepState = computed(() => {
  const since = props.writtenAt ?? seenAt.value;
  const text = props.busy ? formatDuration(now.value - since) : "";
  return text ? t("todoBar.inProgressFor", { time: text }) : t("todoBar.inProgress");
});
</script>

<template>
  <div v-if="!hidden" class="todo-bar" :class="[{ open }, `is-${phase}`]">
    <!-- One button whether the list is open or not, so focus stays where it
         was when it is toggled. -->
    <button
      type="button"
      class="head"
      :aria-expanded="open"
      :aria-label="open ? t('todoBar.collapse') : t('todoBar.expand')"
      @click="open = !open"
    >
      <!-- Open, the bar is the list's heading: its name and how far along. -->
      <template v-if="open">
        <span class="title">{{ t("todoBar.title") }}</span>
        <span class="count">{{ label }}</span>
        <span v-if="blocked" class="badge bad">{{ t("todoBar.blocked", { n: blocked }) }}</span>
        <span class="grow" />
      </template>
      <template v-else>
        <!-- The glyph is the status: a breathing dot while a step is being
             worked on, a tick when everything is done, a ring in the accent
             when a blocked step waits on the person, a hollow grey ring in
             the gap between two steps. -->
        <span class="glyph" aria-hidden="true">
          <Check v-if="phase === 'done'" class="tick" />
          <span v-else-if="phase === 'held'" class="ring held" />
          <PgBreathingDot v-else-if="phase === 'running'" halo />
          <span v-else class="ring" />
        </span>

        <!-- The live item at full strength, because it is the whole reason the
             bar is here. Finished, it says so instead: a bar that keeps naming
             the last step it worked on is the version of this that made a
             completed run look like it was still going. Held, it names the
             step that waits. With nothing in progress and work left, the gap
             between two steps is a real state and gets said out loud, because
             a blank line reads as a bug. -->
        <span v-if="phase === 'done'" class="cur">{{ doneText }}</span>
        <span v-else-if="phase === 'held'" class="cur">{{ heldText }}</span>
        <span v-else-if="current" class="cur">{{ current.task }}</span>
        <span v-else class="cur meta">{{ t("todoBar.noCurrent") }}</span>

        <!-- Blocked survives completion: it is where the completion rule sends
             a failure, so an unread blocked item is how a failed check becomes
             a silent success. While steps are going it is a quiet count; once
             the run has gone as far as it can, the step is named on the line
             and this says whose move it is. -->
        <span v-if="phase === 'held' && !busy" class="badge ask">{{ t("todoBar.decide") }}</span>
        <span v-else-if="blocked && phase !== 'held'" class="badge bad">{{ t("todoBar.blocked", { n: blocked }) }}</span>

        <!-- Finished: how long it took, and nothing left to count. -->
        <span v-if="phase === 'done'" class="count">{{ took }}</span>
        <template v-else>
          <span class="count">{{ label }}</span>
          <span class="track" role="progressbar" :aria-valuenow="pct" aria-valuemin="0" aria-valuemax="100" :aria-valuetext="label">
            <span v-for="(seg, i) in segments" :key="i" class="seg" :class="seg" />
          </span>
        </template>
      </template>
      <!-- The list opens upward, so the arrow points up; open, it points back down. -->
      <ChevronUp v-if="open || phase !== 'done'" class="caret" :class="{ open }" />
    </button>

    <!-- Capped and scrollable: the composer column steals its height from the
         conversation, so a twenty-item plan must not push the transcript off
         screen just because someone opened it once. -->
    <!-- It folds open and shut like the work it summarises (v-fold): the
         list used to be there, or gone, in one frame, a jump of a hundred and
         fifty pixels beside folds that are all drawn. -->
    <ol v-fold="open" class="list">
      <li v-for="(x, i) in todos" :key="i" :class="[x.status, { live: busy && x.status === 'in_progress' }]">
        <TodoMark :status="x.status" :live="busy" />
        <span class="task">{{ x.task }}</span>
        <span v-if="x.status === 'in_progress'" class="state">{{ stepState }}</span>
      </li>
    </ol>
  </div>
</template>

<style scoped lang="scss">
/* Board 03. Closed: one line 36 high on the composer's measure, a light line
   round it, radius 12. Open: the same box with eight of padding, a 32px
   heading and rows of 36, lifted by the composer's shadow. A card floating
   over the conversation, like the confirmation card and the input card it is
   stacked with: on a dark skin the lighter surface, and no shadow (board 12). */
.todo-bar {
  box-sizing: border-box;
  min-width: 0;
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);

  &.open {
    padding: 8px;
    box-shadow: var(--pg-shadow-float);
  }
}

.head {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 34px;
  padding: 0 12px;
  box-sizing: border-box;
  border: 0;
  border-radius: calc(var(--pg-radius-card) - 1px);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  text-align: left;
  cursor: pointer;
  transition: background var(--pg-transition);

  &:hover {
    background: var(--pg-float-fill);
  }

  /* The bar clips its corners, so the ring is drawn inside it. */
  &:focus-visible {
    outline-offset: -2px;
  }
}

/* Open, it is the list's heading: 32 high, eight in like the rows under it,
   the count right after the name. */
.open .head {
  gap: 8px;
  height: 32px;
  padding: 0 8px;
  border-radius: var(--pg-radius-control);
}

/* Phone-wide (board 13: nothing tapped is under 44 high) the bar is 44. */
@media (max-width: 599px) {
  .todo-bar:not(.open) .head {
    height: 42px;
  }

  .open .head {
    height: 44px;
  }
}

.title {
  flex: none;
  font-weight: 600;
}

.grow {
  flex: 1 1 auto;
}

/* The status: a 14px slot for the dot (eight across with three either side),
   sixteen for the tick. */
.glyph {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 14px;
  height: 16px;
}

.tick {
  width: 16px;
  height: 16px;
  color: var(--pg-success-text);
}

/* Between two steps, or stopped with steps left: a hollow ring. */
.ring {
  box-sizing: border-box;
  width: 12px;
  height: 12px;
  border: 1.5px solid var(--el-border-color-hover);
  border-radius: 50%;

  /* Held: the same ring in the accent, which is what waits on the person. */
  &.held {
    border-color: var(--el-color-primary);
  }
}

.cur {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cur.meta {
  color: var(--el-text-color-secondary);
}

.count {
  flex: none;
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-variant-numeric: tabular-nums;
  color: var(--el-text-color-secondary);
}

/* One short segment per step: done in the skin's success colour, the live one
   half filled with the accent, the rest pale; narrow on purpose — the text is
   what says what is happening. Done used to be the regular ink, which on a
   dark skin is near white and read as the empty ones (user, 2026-12-04). */
.track {
  flex: 0 1 auto;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
  overflow: hidden;
}

.seg {
  flex: none;
  width: 18px;
  height: 4px;
  border-radius: 2px;
  background: var(--el-fill-color-dark);
  transition: background var(--pg-dur-slow) var(--pg-ease);

  &.done {
    background: var(--el-color-success);
  }

  /* Half, as the bar counts it (IN_PROGRESS_CREDIT): a shape of its own, so
     it is told from a done one where the accent is a green too (Wisteria). */
  &.live {
    background: linear-gradient(90deg, var(--el-color-primary) 50%, var(--el-fill-color-dark) 50%);
  }

  &.blocked {
    background: var(--el-color-warning);
  }

  &.cancelled {
    background: var(--el-border-color);
  }
}

.caret {
  flex: none;
  width: 14px;
  height: 14px;
  color: var(--el-text-color-secondary);
  transition: transform var(--pg-dur-mid) var(--pg-ease);

  &.open {
    transform: rotate(180deg);
  }
}

.badge {
  flex: none;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  padding: 0 7px;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color);

  &.bad {
    background: var(--el-color-warning-light-9);
    color: var(--pg-warning-text);
  }

  /* "等你决定": the sidebar's 等你确认 chip — the accent on its wash. */
  &.ask {
    background: var(--pg-accent-wash);
    color: var(--pg-accent-text);
    font-weight: 500;
  }
}

.list {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: var(--todo-list-max-height, min(24dvh, 200px));
  overflow-y: auto;
  overscroll-behavior: contain;
  font-size: 0.875rem;
  line-height: 1.375rem;
}

/* Rows 36 high; the states are told apart by shape, not only colour: a tick,
   a dot, a hollow ring. */
.list li {
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 36px;
  padding: 0 8px;
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-regular);
}

.task {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.state {
  flex: none;
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 400;
  font-variant-numeric: tabular-nums;
  color: var(--pg-accent-text);
}

/* Done work recedes, the live item is the only one at full strength, blocked
   is the one state that shouts. */
li.completed {
  color: var(--el-text-color-secondary);
}

li.in_progress {
  background: var(--pg-float-fill);
  color: var(--el-text-color-primary);
  font-weight: 500;
}

li.cancelled {
  color: var(--el-text-color-disabled);

  .task {
    text-decoration: line-through;
  }
}

li.blocked {
  color: var(--pg-warning-text);
}
</style>
