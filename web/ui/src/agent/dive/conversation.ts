import { ref } from "vue";
import { askSideQuestion, SIDE_EARLIER_MAX, type AskSideOptions, type SideExchange, SideQuestionError } from "../sideQuestion";
import type { useDiveDialogue } from "./dialogue";
import type { useDiveOutput } from "./output";
import type { DiveContext } from "./context";
import type { ComputerChoice } from "../page/useComputer";

// Life of a conversation request is independent of the desktop lease. Only
// the current Dive instance retains the thread; it is never a control input.
export function useDiveConversation(
  dialogue: ReturnType<typeof useDiveDialogue>,
  output: ReturnType<typeof useDiveOutput>,
  getSession: () => Promise<string | null>,
  t: (key: string) => string,
  shared?: DiveContext,
) {
  const answering = ref(false);
  let earlier: SideExchange[] = [];
  let cancel: (() => void) | undefined;

  function interrupt() {
    cancel?.();
    cancel = undefined;
    answering.value = false;
  }
  function clear() {
    interrupt();
    earlier = [];
  }

  async function ask(prompt: number, question: string, desktopView?: AskSideOptions["desktopView"], device?: ComputerChoice) {
    interrupt();
    const controller = new AbortController();
    const { signal } = controller;
    const update = dialogue.discussion();
    let text = "";
    answering.value = true;
    output.expect(prompt, true);
    cancel = () => {
      controller.abort();
      update(text || t("dive.interrupted"), false);
      output.settled(prompt, "", false);
    };
    try {
      const sid = await getSession();
      if (signal.aborted) return;
      if (!sid) throw new Error("missing-session");
      const diveContext = device && shared?.snapshot(device, !!desktopView, prompt);
      const response = await askSideQuestion(sid, question, desktopView || diveContext ? [] : earlier, {
        dive: true, signal, desktopView,
        ...(diveContext ? { diveContext } : {}),
        onText(delta) {
          if (signal.aborted || desktopView) return;
          text += delta;
          update(text);
          output.draft(prompt, text);
        },
      });
      if (signal.aborted) return;
      if (desktopView && !desktopView(sid)) throw new SideQuestionError("Desktop view unavailable", 409, "desktop_view_unavailable");
      const answer = response.answer?.trim();
      if (!answer) throw new Error("empty-response");
      // Only completed turns join the thread. Its recipient filter keeps
      // answers on the model which received the corresponding input.
      if (shared) shared.record(prompt, desktopView ? "view" : "chat", question, answer);
      else if (!desktopView) earlier = [...earlier, { question, answer }].slice(-SIDE_EARLIER_MAX);
      update(answer, false);
      output.settled(prompt, answer, true);
    } catch (err) {
      if (signal.aborted) return;
      const code = err instanceof SideQuestionError ? err.code : "";
      const error = t(code === "desktop_view_unavailable" ? "dive.viewUnavailable" :
        code === "busy" ? "dive.chatBusy" : "dive.chatFailed");
      update(text ? text + "\n\n" + error : error, false, true);
      output.settled(prompt, "", false);
    } finally {
      if (!signal.aborted) {
        cancel = undefined;
        answering.value = false;
      }
    }
  }

  return { answering, interrupt, clear, ask, hasContext: () => earlier.length > 0 };
}
