// Switching the interface language. A language's strings are fetched when it
// is chosen (see ../runtime.ts), so the switch can fail; this is what the app
// says then — in the language still on screen. All eight languages live here,
// which keeps the namespace out of the per-language JSON packs.
export default {
  namespace: "language",
  messages: {
    "zh-CN": {
      loadFailed: "{language} 的语言包没有下载成功，界面保持原来的语言。请重试。",
    },
    "zh-TW": {
      loadFailed: "{language} 的語言包沒有下載成功，介面維持原本的語言。請重試。",
    },
    en: {
      loadFailed: "The {language} language pack could not be downloaded. The interface stays as it is. Try again.",
    },
    ja: {
      loadFailed: "{language} の言語パックをダウンロードできませんでした。表示言語はそのままです。もう一度お試しください。",
    },
    ko: {
      loadFailed: "{language} 언어 팩을 내려받지 못했습니다. 화면 언어는 그대로 유지됩니다. 다시 시도해 주세요.",
    },
    de: {
      loadFailed: "Das Sprachpaket für {language} konnte nicht geladen werden. Die Oberfläche bleibt in der bisherigen Sprache. Bitte erneut versuchen.",
    },
    fr: {
      loadFailed: "Le pack de langue {language} n’a pas pu être téléchargé. L’interface reste dans la langue actuelle. Réessayez.",
    },
    es: {
      loadFailed: "No se pudo descargar el paquete de idioma de {language}. La interfaz se queda en el idioma actual. Inténtalo de nuevo.",
    },
  },
};
