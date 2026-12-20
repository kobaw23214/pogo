// The turn rail of a conversation (ui-details 31): a stack of ticks at the
// right edge that opens into the list of questions. All eight languages live
// in this file, which keeps the namespace out of the per-language JSON packs.
export default {
  namespace: "conversationRail",
  messages: {
    "zh-CN": { title: "这段对话里的 {n} 个问题" },
    "zh-TW": { title: "這段對話裡的 {n} 個問題" },
    en: { title: "{n} question in this conversation | {n} questions in this conversation" },
    ja: { title: "この会話の質問 {n} 件" },
    ko: { title: "이 대화의 질문 {n}개" },
    de: { title: "{n} Frage in dieser Unterhaltung | {n} Fragen in dieser Unterhaltung" },
    fr: { title: "{n} question dans cette conversation | {n} questions dans cette conversation" },
    es: { title: "{n} pregunta en esta conversación | {n} preguntas en esta conversación" },
  },
};
