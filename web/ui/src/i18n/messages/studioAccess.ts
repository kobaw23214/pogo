// What a page says to an account by what that account may do there: an
// address it may not open, and the skills page's first sentence, which for an
// account that cannot upload skills says what it can do with them (walk of
// 2026-11-15, item 38).
export default {
  namespace: "studioAccess",
  messages: {
    "zh-CN": {
      adminOnly: "“{page}”只有管理员能看，已回到“{home}”。",
      skillsReader: "这里是可以用的技能。要给 Agent 加技能，在编辑 Agent 时勾选。",
    },
    "zh-TW": {
      adminOnly: "「{page}」只有管理員能看，已回到「{home}」。",
      skillsReader: "這裡是可以用的技能。要給 Agent 加技能，在編輯 Agent 時勾選。",
    },
    en: {
      adminOnly: "Only an administrator can open “{page}”. You are back on {home}.",
      skillsReader: "The Skills you can use. To give an Agent one, tick it when you edit the Agent.",
    },
    ja: {
      adminOnly: "「{page}」は管理者だけが開けます。「{home}」に戻りました。",
      skillsReader: "使えるスキルの一覧です。Agent にスキルを加えるには、Agent の編集でチェックを入れます。",
    },
    ko: {
      adminOnly: "‘{page}’은(는) 관리자만 볼 수 있어 ‘{home}’로 돌아왔습니다.",
      skillsReader: "사용할 수 있는 스킬입니다. Agent에 스킬을 넣으려면 Agent를 편집할 때 선택하세요.",
    },
    de: {
      adminOnly: "„{page}“ können nur Administratoren öffnen. Sie sind wieder bei „{home}“.",
      skillsReader: "Die Skills, die Sie verwenden können. Um einem Agent einen zu geben, haken Sie ihn beim Bearbeiten des Agents an.",
    },
    fr: {
      adminOnly: "Seul un administrateur peut ouvrir « {page} ». Vous êtes revenu à « {home} ».",
      skillsReader: "Les Skills que vous pouvez utiliser. Pour en donner un à un Agent, cochez-le en modifiant l'Agent.",
    },
    es: {
      adminOnly: "Solo un administrador puede abrir «{page}». Has vuelto a «{home}».",
      skillsReader: "Los Skills que puedes usar. Para darle uno a un Agent, márcalo al editar el Agent.",
    },
  },
};
