import { useAssistantStatus } from "@/agent/assistantStatus";
import { useDive } from "@/agent/dive/useDive";
import { usePageState } from "./usePageState";
import { useShare } from "./useShare";
import { useRoom } from "./useRoom";
import { useAttachments } from "./useAttachments";
import { useStudioEntry } from "./useStudioEntry";
import { useModelConnection } from "./useModelConnection";
import { useDock } from "./useDock";
import { useRail } from "./useRail";
import { useSessionList } from "./useSessionList";
import { useCatalogs } from "./useCatalogs";
import { useComposerTokens } from "./useComposerTokens";
import { useComposerReferences } from "./useComposerReferences";
import { useFilePreview } from "./useFilePreview";
import { useTasks } from "./useTasks";
import { useHub } from "./useHub";
import { useWebPanel } from "./useWebPanel";
import { useSessions } from "./useSessions";
import { useRoomChat } from "./useRoomChat";
import { useEntryNavigation } from "./useEntryNavigation";
import { useAssistantMode } from "./useAssistantMode";
import { useComposerKeys } from "./useComposerKeys";
import { useCommands } from "./useCommands";
import { useComputer } from "./useComputer";
import { useSend } from "./useSend";
import { useStarters } from "./useStarters";
import { useBoot } from "./useBoot";
import { useReferenceInsertion } from "./useReferenceInsertion";
import { useAskActions } from "./useAskActions";
import { useScrollFollow } from "./useScrollFollow";
import { useComposerKeydown } from "./useComposerKeydown";
import { useRunRecovery } from "./useRunRecovery";
import { useSideQuestion } from "./useSideQuestion";
import { useCodeReview } from "./useCodeReview";
import { useNotices } from "./useNotices";
import { useReview } from "./useReview";
import { useGoal } from "./useGoal";

/** AgentView's props, as the page declares them. */
export interface AgentViewProps {
  studioAgentId?: string;
  managedChat?: boolean;
  embedded?: boolean;
}

// AgentView's script, area by area. Each composable takes what the ones before it gave back
// and adds its own; the page and its parts read the result. The order matters: a composable
// only uses names from those called before it, and watchers register in this order.
export function useAgentPage(props: AgentViewProps) {
  const page0 = { props };
  const page1 = { ...page0, ...usePageState(page0) };
  const page2 = { ...page1, ...useShare(page1) };
  const page3 = { ...page2, ...useRoom(page2) };
  const page4 = { ...page3, ...useAttachments(page3) };
  // Which model a message here goes to, and whether it is the installation's placeholder.
  const page5 = { ...page4, ...useStudioEntry(page4), ...useModelConnection(page4) };
  const page6 = { ...page5, ...useDock(page5) };
  const assistantStatus = useAssistantStatus(() => ({
    agentId: page6.studioAgentId, enabled: page6.managedChat && !page6.superAgent.value && !page6.studioEntryLoading.value,
  }));
  // The rail asks the status which conversation is the assistant's (useRail).
  const page7 = { ...page6, ...useRail({ ...page6, assistantStatus }), assistantStatus };
  const page8 = { ...page7, ...useSessionList(page7) };
  const page9 = { ...page8, ...useCatalogs(page8) };
  const page10 = { ...page9, ...useComposerTokens(page9) };
  const page11 = { ...page10, ...useComposerReferences(page10) };
  const page12 = { ...page11, ...useFilePreview(page11) };
  const page13 = { ...page12, ...useTasks(page12) };
  const page14 = { ...page13, ...useHub(page13) };
  // The panel provides itself to the dock and the cards; what a link names, it shows.
  const pageWeb = { ...page14, ...useWebPanel(page14) };
  const page15 = { ...pageWeb, ...useSessions(pageWeb) };
  const page16 = { ...page15, ...useRoomChat(page15) };
  const page17 = { ...page16, ...useEntryNavigation(page16) };
  const page18 = { ...page17, ...useAssistantMode(page17) };
  const page19 = { ...page18, ...useComposerKeys(page18) };
  // Before the commands: /btw asks a side question.
  const page20 = { ...page19, ...useSideQuestion(page19) };
  const page21 = { ...page20, ...useCommands(page20) };
  const computer = useComputer(page21);
  const compose = { ...page21, computer, stop() {
    if (computer.state.value) void computer.stop();
    return page21.stop();
  } };
  const page22 = { ...compose, ...useSend(compose) };
  const page23 = { ...page22, dive: useDive(page22), ...useStarters(page22) };
  const page24 = { ...page23, ...useBoot(page23) };
  const page25 = { ...page24, ...useReferenceInsertion(page24) };
  const page26 = { ...page25, ...useAskActions(page25) };
  const page27 = { ...page26, ...useScrollFollow(page26) };
  const page28 = { ...page27, ...useComposerKeydown(page27) };
  const page29 = { ...page28, ...useRunRecovery(page28) };
  const page30 = { ...page29, ...useGoal(page29) };
  // A review of the changes asked for by hand: provides to the changes panel, and the palette starts one.
  const page31 = { ...page30, ...useCodeReview(page30) };
  // Comments on the changes only provide; nothing after them reads what they keep.
  useReview(page31);
  // Notifications only watch; nothing after them reads what they keep.
  useNotices(page31);
  return page31;
}

export type AgentPage = ReturnType<typeof useAgentPage>;
