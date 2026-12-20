// The first-run checklist on "My Agents" (ui-details 43): which steps there
// are, which are done, and whether the card is shown at all.
//
// No tour. The card points at the one thing to do next — connect a model,
// create an Agent, say something to it — ticks each as it is done, and is gone
// once all are, or once it is dismissed. Nothing can run without a model, so
// that step is first; only an administrator can do it, so only an
// administrator sees it. Anyone else who meets a workspace with no model is
// told whom to ask instead of being shown steps that cannot work.

export type FirstStepId = "model" | "agent" | "message";

export interface FirstStepsInput {
  /** Holds the operator grant: may connect models. */
  isAdmin: boolean;
  /** May create Agents of its own. */
  canManage: boolean;
  /** The catalog. `placeholder` marks the stand-in an installation without
   *  keys ships; `isDefault` the workspace's default model. */
  models: readonly { id: string; available: boolean; provider?: string; placeholder?: boolean; isDefault?: boolean }[];
  agents: readonly { id: string; name: string; status: string; conversation_count?: number; user_message_count?: number }[];
  /** The viewer chose "don't show again". */
  dismissed: boolean;
}

export interface FirstStep {
  id: FirstStepId;
  done: boolean;
  /** The first step not done yet: the one the card offers a button for. */
  current: boolean;
  /** What a done step names: the model that is connected, the Agent that exists. */
  subject: string;
  /** The model step: the provider of the model connected. */
  provider?: string;
  /** The model step, not done: the default is the installation's placeholder,
   *  which is why nothing can be sent yet. */
  placeholder?: boolean;
}

export type FirstStepsView =
  | { kind: "hidden" }
  /** No model, and the viewer cannot connect one. */
  | { kind: "blocked" }
  | { kind: "steps"; steps: FirstStep[]; done: number; total: number };

/** An Agent somebody has already said something to. */
function spokenTo(agent: FirstStepsInput["agents"][number]): boolean {
  // Older servers send only the session count; a session is not yet a message,
  // but it is the nearest thing they report.
  if (agent.user_message_count === undefined) return (agent.conversation_count ?? 0) > 0;
  return agent.user_message_count > 0;
}

export function firstSteps(input: FirstStepsInput): FirstStepsView {
  // The default when it works, else any model that does. A placeholder is
  // never available: it is what "not connected yet" looks like after an
  // installation without keys (docs/design/offline-readiness.md, 4.5).
  const connected = input.models.find((model) => model.available && model.isDefault) ?? input.models.find((model) => model.available);
  if (!connected && !input.isAdmin) return { kind: "blocked" };
  if (input.dismissed || !input.canManage) return { kind: "hidden" };

  const firstAgent = input.agents[0];
  const placeholder = !connected && input.models.some((model) => model.placeholder && model.isDefault);
  const raw: Omit<FirstStep, "current">[] = [
    ...(input.isAdmin ? [{
      id: "model" as const, done: !!connected, subject: connected?.id ?? "",
      ...(connected?.provider ? { provider: connected.provider } : {}),
      ...(placeholder ? { placeholder } : {}),
    }] : []),
    { id: "agent", done: !!firstAgent, subject: firstAgent?.name ?? "" },
    { id: "message", done: input.agents.some(spokenTo), subject: "" },
  ];
  const done = raw.filter((step) => step.done).length;
  if (done === raw.length) return { kind: "hidden" };
  const next = raw.findIndex((step) => !step.done);
  return { kind: "steps", steps: raw.map((step, index) => ({ ...step, current: index === next })), done, total: raw.length };
}

/** The Agent "start a conversation" opens: one that is published, else the first. */
export function firstConversationAgent<A extends { status: string }>(agents: readonly A[]): A | undefined {
  return agents.find((agent) => agent.status === "ready") ?? agents[0];
}

const DISMISSED_PREFIX = "pogo:first-steps:dismissed:";

/** Where "don't show again" is kept: per account, in this browser. */
export function firstStepsDismissedKey(account: string): string {
  return DISMISSED_PREFIX + (account.trim() || "-");
}

export function readFirstStepsDismissed(account: string, storage: Pick<Storage, "getItem"> | undefined = globalThis.localStorage): boolean {
  try {
    return storage?.getItem(firstStepsDismissedKey(account)) === "1";
  } catch {
    return false; // Private mode: the card comes back next time, which is harmless.
  }
}

export function writeFirstStepsDismissed(account: string, storage: Pick<Storage, "setItem"> | undefined = globalThis.localStorage): void {
  try {
    storage?.setItem(firstStepsDismissedKey(account), "1");
  } catch {
    // Dismissed for this visit only.
  }
}
