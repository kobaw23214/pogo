import { api } from "@/api/client";

export interface QuestionAnswer {
  requestId: string;
  revision: number;
  answers?: Record<string, string[]>;
  decline?: boolean;
}

/** Every view submits the same versioned decision to the session that asked. */
export function submitQuestionAnswer(sessionId: string, event: QuestionAnswer) {
  if (event.answers) return api.answerUserInput(sessionId, event.requestId, event.revision, event.answers);
  if (event.decline) return api.declineUserInput(sessionId, event.requestId, event.revision);
  return api.skipUserInput(sessionId, event.requestId, event.revision);
}
