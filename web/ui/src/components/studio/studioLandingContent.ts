import { gt as tr } from "@/i18n";

export type LandingScenarioKey = "assistant" | "workflow" | "web";

// Read the current language on access. These examples use no workspace data.
function scenario(key: LandingScenarioKey, agent: string) {
  const text = (field: string) => tr(`landingTour.${key}.${field}`);
  return {
    agent,
    tab: text("tab"),
    cardTitle: text("cardTitle"),
    cardBody: text("cardBody"),
    role: text("role"),
    skill: text("skill"),
    tools: text("tools"),
    question: text("question"),
    answer: text("answer"),
    steps: text("steps").split("\n"),
    file: text("file"),
    title: text("title").split("\n"),
    summary: text("summary").split("\n"),
    outline: text("outline").split("\n"),
  };
}

export const landingScenarios = {
  get assistant() { return scenario("assistant", "briefing-agent"); },
  get workflow() { return scenario("workflow", "data-agent"); },
  get web() { return scenario("web", "web-agent"); },
} as const;

export type CapabilityKey = "agent" | "model" | "skill" | "mcp" | "dsh";

function focus(key: CapabilityKey) {
  const prefix = key === "dsh" ? "landingTour.dsh" : `studioLandingLabels.${key}`;
  const [first = "", ...rest] = tr(`${prefix}Lines`).split("\n");
  const lines: [string, string] = [first, rest.join(" ")];
  return { caption: tr(`${prefix}Caption`), lines, tag: tr(`${prefix}Tag`) };
}

export const anatomyFocusContent = {
  get agent() { return focus("agent"); },
  get model() { return focus("model"); },
  get skill() { return focus("skill"); },
  get mcp() { return focus("mcp"); },
  get dsh() { return focus("dsh"); },
} satisfies Record<CapabilityKey, ReturnType<typeof focus>>;
