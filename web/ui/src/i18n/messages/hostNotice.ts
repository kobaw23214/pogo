// The one line a person reads where the host wrote a note for the model into
// the conversation: a background command reaching its end, a late answer to an
// optional question (agent/hostNotices.ts). All eight languages live here; no
// language pack carries this namespace.
export default {
  namespace: "hostNotice",
  messages: {
    "zh-CN": {
      shellDone: "后台命令跑完了", shellFailed: "后台命令失败了", shellStopped: "后台命令已停止", shellTimedOut: "后台命令超时了", shellInterrupted: "后台命令被中断了",
      answered: "你回答了之前的问题", other: "内部通知", view: "查看", viewLabel: "在任务面板里查看这条命令",
    },
    en: {
      shellDone: "Background command finished", shellFailed: "Background command failed", shellStopped: "Background command stopped", shellTimedOut: "Background command timed out", shellInterrupted: "Background command interrupted",
      answered: "You answered an earlier question", other: "Internal notice", view: "View", viewLabel: "View this command in the task panel",
    },
    "zh-TW": {
      shellDone: "背景命令跑完了", shellFailed: "背景命令失敗了", shellStopped: "背景命令已停止", shellTimedOut: "背景命令逾時了", shellInterrupted: "背景命令被中斷了",
      answered: "你回答了先前的問題", other: "內部通知", view: "查看", viewLabel: "在任務面板裡查看這條命令",
    },
    ja: {
      shellDone: "バックグラウンドコマンドが終了しました", shellFailed: "バックグラウンドコマンドが失敗しました", shellStopped: "バックグラウンドコマンドを停止しました", shellTimedOut: "バックグラウンドコマンドがタイムアウトしました", shellInterrupted: "バックグラウンドコマンドが中断されました",
      answered: "以前の質問に回答しました", other: "内部通知", view: "表示", viewLabel: "このコマンドをタスクパネルで表示",
    },
    ko: {
      shellDone: "백그라운드 명령이 끝났습니다", shellFailed: "백그라운드 명령이 실패했습니다", shellStopped: "백그라운드 명령을 중지했습니다", shellTimedOut: "백그라운드 명령 시간이 초과되었습니다", shellInterrupted: "백그라운드 명령이 중단되었습니다",
      answered: "이전 질문에 답했습니다", other: "내부 알림", view: "보기", viewLabel: "작업 패널에서 이 명령 보기",
    },
    de: {
      shellDone: "Hintergrundbefehl beendet", shellFailed: "Hintergrundbefehl fehlgeschlagen", shellStopped: "Hintergrundbefehl gestoppt", shellTimedOut: "Zeitüberschreitung beim Hintergrundbefehl", shellInterrupted: "Hintergrundbefehl unterbrochen",
      answered: "Du hast eine frühere Frage beantwortet", other: "Interner Hinweis", view: "Anzeigen", viewLabel: "Diesen Befehl im Aufgabenbereich anzeigen",
    },
    fr: {
      shellDone: "Commande en arrière-plan terminée", shellFailed: "Échec de la commande en arrière-plan", shellStopped: "Commande en arrière-plan arrêtée", shellTimedOut: "Délai dépassé pour la commande en arrière-plan", shellInterrupted: "Commande en arrière-plan interrompue",
      answered: "Vous avez répondu à une question précédente", other: "Note interne", view: "Voir", viewLabel: "Voir cette commande dans le panneau des tâches",
    },
    es: {
      shellDone: "Comando en segundo plano terminado", shellFailed: "El comando en segundo plano falló", shellStopped: "Comando en segundo plano detenido", shellTimedOut: "Tiempo agotado del comando en segundo plano", shellInterrupted: "Comando en segundo plano interrumpido",
      answered: "Respondiste a una pregunta anterior", other: "Aviso interno", view: "Ver", viewLabel: "Ver este comando en el panel de tareas",
    },
  },
};
