import { computed } from "vue";
import { serviceReason } from "@/api/webServiceErrors";
import { buildOver, type BuildRun, type ServiceError } from "@/api/webUnits";
import { buildsSomething } from "./model";
import { useServiceWords } from "./useServiceWords";
import { versionName } from "./versionLabel";

/** What a build is shown with: the version it is for, where there are versions, the one that went on running, the service's current one, and that nothing of the service runs. */
export interface BuildSummaryOf {
  run: BuildRun;
  now: number;
  version?: number;
  running?: number;
  current?: number;
  idle?: boolean;
  /** What a version is called (versionLabel.ts): as the page knows its versions, else after its number. */
  named?: (n: number) => string;
}

/**
 * What is said of a build at the top of a service's versions (ui-details 52)
 * and on its own page (59): what it is doing, or how it ended, and what that
 * did to the version in use.
 */
export function useBuildSummary(of: () => BuildSummaryOf) {
  const { say, stepName, seconds } = useServiceWords();
  const run = computed(() => of().run);
  const ended = computed(() => buildOver(run.value));
  /** One that passed stands as it was for the moment until the service is said to be at its end too. */
  const over = computed(() => ended.value && run.value.state !== "succeeded");
  const rollback = computed(() => run.value.rollback);
  const failedStep = computed(() => run.value.steps.find(step => step.state === "failed"));
  const named = (n: number) => (of().named ?? (number => versionName(undefined, number)))(n);
  /** The same sentence about a version, and about a service that has none. */
  const said = (key: string, params: Record<string, unknown> = {}) => {
    const version = of().version;
    return version ? say(`build.${key}N`, { n: named(version), ...params }) : say(`build.${key}`);
  };
  const elapsed = computed(() => seconds(Math.max(1, ((ended.value && run.value.finished_at ? Date.parse(run.value.finished_at) : of().now) - Date.parse(run.value.created_at)) / 1000)));
  const title = computed(() => {
    const { version, current } = of();
    if (run.value.state === "activating" || run.value.state === "succeeded" || !buildsSomething(run.value)) {
      if (rollback.value) return said("restoring");
      if (!version) return say("state.starting");
      // The current one takes no other's place: it is started, for the first time or once more.
      return say(version === current ? "build.startingAgain" : "build.swappingN", { n: named(version) });
    }
    return said(run.value.purpose === "test" ? "testing" : "building");
  });
  /** One that got as far as being started took the other's place: nothing goes on. */
  const goesOn = computed(() => {
    const { idle, running } = of();
    if (idle || failedStep.value?.kind === "start") return "";
    return running ? say("build.goesOn", { n: named(running) }) : say("build.goesOnHere");
  });
  /** That it is not restarted any more is true of the version it was gone back from, not of the service. */
  const reason = (error: ServiceError | undefined) => error?.code === "SERVICE_RESTART_GAVE_UP" ? say("reason.exited") : serviceReason(error) || say("reason.notStarted");
  /** The other was stopped for it and is not started again by itself. */
  const standsStill = computed(() => {
    const { idle, current, version } = of();
    return failedStep.value?.kind === "start" && idle && current && current !== version ? say("build.standsStill", { reason: reason(run.value.error), n: named(current) }) : "";
  });
  const failed = computed(() => said(run.value.error?.code === "TESTS_FAILED" ? "testsFailed" : run.value.state === "timed-out" ? "timedOut" : failedStep.value?.kind === "start" ? "notStarted" : "failed"));
  /** Gone back: to which, where the page knows. */
  const restored = computed(() => {
    const { running } = of();
    return rollback.value?.state !== "restored" ? said("notStarted") : running ? said("rolledBack", { back: named(running) }) : say("build.rolledBack");
  });
  const fate = computed(() => {
    const back = rollback.value;
    if (!back) return "";
    const why = reason(back.reason), waited = seconds(back.waited_seconds), down = seconds(back.down_seconds);
    if (back.state !== "restored") return say("build.notRestoredBody", { reason: why });
    return waited && down ? say("build.rolledBackBody", { reason: why, waited, down }) : say("build.rolledBackPlain", { reason: why });
  });
  /** Where it stopped, of a step that builds or tests. */
  const stoppedAt = computed(() => failedStep.value && failedStep.value.kind !== "start" ? say("build.stoppedAt", { step: stepName(failedStep.value, run.value.steps) }) : "");
  return { ended, over, rollback, failedStep, said, named, elapsed, title, goesOn, reason, standsStill, failed, restored, fate, stoppedAt };
}
