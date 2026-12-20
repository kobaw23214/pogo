// Copy for keyboard and screen reader (ui-details 45, 46): the skip links, the
// names of the page's areas and of its rows of controls, and what the page
// says to a screen reader.
//
// The voice* lines are the announcements of board 46's table: a run starting,
// a question waiting, and how a run ended (agent/runVoice.ts). What to confirm
// is said by the confirm card in its own words (gateCard.announce).
//
// All eight languages live here rather than in the packs under locales/.
export default {
  namespace: "a11y",
  messages: {
    "zh-CN": {
      skipToContent: "跳到正文", skipToComposer: "跳到输入框", regionComposer: "输入框", regionSessions: "会话", regionPanel: "面板",
      composerTools: "输入框工具", topBar: "顶栏", panelRail: "面板切换", sessionActions: "会话操作", sidebarFooter: "外观和语言",
      voiceRunning: "正在运行", voiceDone: "已完成", voiceDoneIn: "已完成，用了 {d}", voiceDoneWith: "{done}，{files}",
      voiceStopped: "已停止", voiceError: "出错停下了：{reason}。可以重试", voiceLimit: "停下了：{reason}",
      voiceQuestion: "等你回答：{question} 在输入框里按 Shift+Tab 到问题上。",
      voiceQuestionChoices: "等你回答：{question} 有 {n} 个选项。在输入框里按 Shift+Tab 到问题上，再按数字键选。",
    },
    en: {
      skipToContent: "Skip to content", skipToComposer: "Skip to the message box", regionComposer: "Message box", regionSessions: "Conversations", regionPanel: "Side panel",
      composerTools: "Message box tools", topBar: "Top bar", panelRail: "Panels", sessionActions: "Conversation actions", sidebarFooter: "Appearance and language",
      voiceRunning: "Running", voiceDone: "Done", voiceDoneIn: "Done in {d}", voiceDoneWith: "{done}, {files}",
      voiceStopped: "Stopped", voiceError: "Stopped on an error: {reason}. You can retry", voiceLimit: "Stopped: {reason}",
      voiceQuestion: "Waiting for your answer: {question} Press Shift+Tab in the message box to go to it.",
      voiceQuestionChoices:
        "Waiting for your answer: {question} {n} option. Press Shift+Tab in the message box to go to it, then a number key to choose. | " +
        "Waiting for your answer: {question} {n} options. Press Shift+Tab in the message box to go to it, then a number key to choose.",
    },
    "zh-TW": {
      skipToContent: "跳到正文", skipToComposer: "跳到輸入框", regionComposer: "輸入框", regionSessions: "對話", regionPanel: "面板",
      composerTools: "輸入框工具", topBar: "頂欄", panelRail: "面板切換", sessionActions: "對話操作", sidebarFooter: "外觀和語言",
      voiceRunning: "正在執行", voiceDone: "已完成", voiceDoneIn: "已完成，用了 {d}", voiceDoneWith: "{done}，{files}",
      voiceStopped: "已停止", voiceError: "出錯停下了：{reason}。可以重試", voiceLimit: "停下了：{reason}",
      voiceQuestion: "等你回答：{question} 在輸入框裡按 Shift+Tab 到問題上。",
      voiceQuestionChoices: "等你回答：{question} 有 {n} 個選項。在輸入框裡按 Shift+Tab 到問題上，再按數字鍵選。",
    },
    ja: {
      skipToContent: "本文へスキップ", skipToComposer: "入力欄へスキップ", regionComposer: "入力欄", regionSessions: "会話", regionPanel: "パネル",
      composerTools: "入力欄のツール", topBar: "トップバー", panelRail: "パネルの切り替え", sessionActions: "会話の操作", sidebarFooter: "外観と言語",
      voiceRunning: "実行中", voiceDone: "完了しました", voiceDoneIn: "完了しました（{d}）", voiceDoneWith: "{done}、{files}",
      voiceStopped: "停止しました", voiceError: "エラーで停止しました：{reason}。再試行できます", voiceLimit: "停止しました：{reason}",
      voiceQuestion: "回答を待っています：{question} 入力欄で Shift+Tab を押すと質問に移動します。",
      voiceQuestionChoices: "回答を待っています：{question} 選択肢は {n} 個です。入力欄で Shift+Tab を押して質問に移動し、数字キーで選びます。",
    },
    ko: {
      skipToContent: "본문으로 건너뛰기", skipToComposer: "입력란으로 건너뛰기", regionComposer: "입력란", regionSessions: "대화", regionPanel: "패널",
      composerTools: "입력란 도구", topBar: "상단 막대", panelRail: "패널 전환", sessionActions: "대화 작업", sidebarFooter: "모양과 언어",
      voiceRunning: "실행 중", voiceDone: "완료됨", voiceDoneIn: "완료됨, {d} 걸림", voiceDoneWith: "{done}, {files}",
      voiceStopped: "중지됨", voiceError: "오류로 중지됨: {reason}. 다시 시도할 수 있습니다", voiceLimit: "중지됨: {reason}",
      voiceQuestion: "답변을 기다리는 중: {question} 입력란에서 Shift+Tab을 누르면 질문으로 이동합니다.",
      voiceQuestionChoices: "답변을 기다리는 중: {question} 선택지 {n}개. 입력란에서 Shift+Tab으로 질문으로 이동한 뒤 숫자 키로 고르세요.",
    },
    de: {
      skipToContent: "Zum Inhalt springen", skipToComposer: "Zum Eingabefeld springen", regionComposer: "Eingabefeld", regionSessions: "Unterhaltungen", regionPanel: "Seitenleiste",
      composerTools: "Werkzeuge des Eingabefelds", topBar: "Obere Leiste", panelRail: "Bereiche", sessionActions: "Aktionen für Unterhaltungen", sidebarFooter: "Darstellung und Sprache",
      voiceRunning: "Läuft", voiceDone: "Fertig", voiceDoneIn: "Fertig nach {d}", voiceDoneWith: "{done}, {files}",
      voiceStopped: "Angehalten", voiceError: "Wegen eines Fehlers angehalten: {reason}. Erneut versuchen ist möglich", voiceLimit: "Angehalten: {reason}",
      voiceQuestion: "Eine Frage wartet: {question} Shift+Tab im Eingabefeld führt dorthin.",
      voiceQuestionChoices:
        "Eine Frage wartet: {question} {n} Option. Shift+Tab im Eingabefeld führt dorthin, eine Zifferntaste wählt. | " +
        "Eine Frage wartet: {question} {n} Optionen. Shift+Tab im Eingabefeld führt dorthin, eine Zifferntaste wählt.",
    },
    fr: {
      skipToContent: "Aller au contenu", skipToComposer: "Aller à la zone de saisie", regionComposer: "Zone de saisie", regionSessions: "Conversations", regionPanel: "Panneau latéral",
      composerTools: "Outils de la zone de saisie", topBar: "Barre du haut", panelRail: "Panneaux", sessionActions: "Actions des conversations", sidebarFooter: "Apparence et langue",
      voiceRunning: "En cours", voiceDone: "Terminé", voiceDoneIn: "Terminé en {d}", voiceDoneWith: "{done}, {files}",
      voiceStopped: "Arrêté", voiceError: "Arrêté sur une erreur : {reason}. Vous pouvez réessayer", voiceLimit: "Arrêté : {reason}",
      voiceQuestion: "Une question attend : {question} Maj+Tab dans la zone de saisie y mène.",
      voiceQuestionChoices:
        "Une question attend : {question} {n} option. Maj+Tab dans la zone de saisie y mène, puis une touche numérique choisit. | " +
        "Une question attend : {question} {n} options. Maj+Tab dans la zone de saisie y mène, puis une touche numérique choisit.",
    },
    es: {
      skipToContent: "Saltar al contenido", skipToComposer: "Saltar al cuadro de mensaje", regionComposer: "Cuadro de mensaje", regionSessions: "Conversaciones", regionPanel: "Panel lateral",
      composerTools: "Herramientas del cuadro de mensaje", topBar: "Barra superior", panelRail: "Paneles", sessionActions: "Acciones de conversación", sidebarFooter: "Apariencia e idioma",
      voiceRunning: "En curso", voiceDone: "Listo", voiceDoneIn: "Listo en {d}", voiceDoneWith: "{done}, {files}",
      voiceStopped: "Detenido", voiceError: "Detenido por un error: {reason}. Puedes reintentar", voiceLimit: "Detenido: {reason}",
      voiceQuestion: "Hay una pregunta pendiente: {question} Pulsa Shift+Tab en el cuadro de mensaje para ir a ella.",
      voiceQuestionChoices:
        "Hay una pregunta pendiente: {question} {n} opción. Pulsa Shift+Tab en el cuadro de mensaje para ir a ella y una tecla numérica para elegir. | " +
        "Hay una pregunta pendiente: {question} {n} opciones. Pulsa Shift+Tab en el cuadro de mensaje para ir a ella y una tecla numérica para elegir.",
    },
  },
};
