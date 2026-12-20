// Coming back to a conversation that went on without you: the one line above
// the composer (components/ReturnRecap.vue; the line itself is written by the
// server). All eight languages live here; no language pack carries this
// namespace.
export default {
  namespace: "returnRecap",
  messages: {
    "zh-CN": { label: "你不在时", close: "关闭这行回顾" },
    en: { label: "While you were away", close: "Dismiss this recap" },
    "zh-TW": { label: "你不在時", close: "關閉這行回顧" },
    ja: { label: "離れている間に", close: "この振り返りを閉じる" },
    ko: { label: "자리를 비운 동안", close: "이 요약 닫기" },
    de: { label: "Während du weg warst", close: "Rückblick schließen" },
    fr: { label: "Pendant votre absence", close: "Fermer ce récapitulatif" },
    es: { label: "Mientras no estabas", close: "Cerrar este resumen" },
  },
};
