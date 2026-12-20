// Copy for the line above the message box when no model is connected yet
// (board 65): an installation that shipped without keys has a placeholder
// model as its default, and nothing can be sent until an administrator
// connects the company's own. components/ModelMissingBar.vue.
//
// An administrator is told what it is and given the way there; anyone else is
// told whom to ask. sendOff is the send button's name while it is off for
// this reason.
//
// All eight languages live here rather than in the packs under locales/.
export default {
  namespace: "modelMissing",
  messages: {
    "zh-CN": {
      adminBody: "还没连接模型：现在默认的是安装包里的占位模型，发不出消息。",
      memberBody: "这个工作空间还没连接模型，发不出消息。请管理员先在“模型”里连一个。",
      connect: "去连接模型",
      sendOff: "发送（还没连接模型）",
    },
    en: {
      adminBody: "No model connected yet: the default is the installation's placeholder model, which sends nothing.",
      memberBody: "This workspace has no model connected yet, so messages cannot be sent. Ask an administrator to connect one under Models.",
      connect: "Connect a model",
      sendOff: "Send (no model connected yet)",
    },
    "zh-TW": {
      adminBody: "還沒連接模型：現在預設的是安裝包裡的佔位模型，發不出訊息。",
      memberBody: "這個工作區還沒連接模型，發不出訊息。請管理員先在「模型」裡連接一個。",
      connect: "前往連接模型",
      sendOff: "傳送（還沒連接模型）",
    },
    ja: {
      adminBody: "まだモデルが接続されていません。いまの既定はインストールパッケージの仮置きモデルで、メッセージを送れません。",
      memberBody: "このワークスペースにはまだモデルが接続されていないため、メッセージを送れません。管理者に「モデル」で接続するよう依頼してください。",
      connect: "モデルを接続する",
      sendOff: "送信（モデル未接続）",
    },
    ko: {
      adminBody: "아직 모델이 연결되지 않았습니다. 지금 기본값은 설치 패키지의 임시 모델이라 메시지를 보낼 수 없습니다.",
      memberBody: "이 작업 공간에는 아직 연결된 모델이 없어 메시지를 보낼 수 없습니다. 관리자에게 ‘모델’에서 연결해 달라고 요청하세요.",
      connect: "모델 연결하기",
      sendOff: "보내기(모델 미연결)",
    },
    de: {
      adminBody: "Noch kein Modell verbunden: Voreingestellt ist das Platzhaltermodell aus dem Installationspaket, damit lässt sich nichts senden.",
      memberBody: "In diesem Workspace ist noch kein Modell verbunden, daher lassen sich keine Nachrichten senden. Bitte die Administration, unter „Modelle“ eines zu verbinden.",
      connect: "Modell verbinden",
      sendOff: "Senden (noch kein Modell verbunden)",
    },
    fr: {
      adminBody: "Aucun modèle connecté pour l'instant : le modèle par défaut est l'espace réservé du paquet d'installation, qui n'envoie rien.",
      memberBody: "Aucun modèle n'est encore connecté à cet espace de travail : impossible d'envoyer des messages. Demandez à un administrateur d'en connecter un dans « Modèles ».",
      connect: "Connecter un modèle",
      sendOff: "Envoyer (aucun modèle connecté)",
    },
    es: {
      adminBody: "Aún no hay ningún modelo conectado: el predeterminado es el marcador del paquete de instalación, que no envía nada.",
      memberBody: "Este espacio de trabajo aún no tiene ningún modelo conectado, así que no se pueden enviar mensajes. Pide a un administrador que conecte uno en «Modelos».",
      connect: "Conectar un modelo",
      sendOff: "Enviar (ningún modelo conectado)",
    },
  },
};
