export default {
  namespace: "policyPicker",
  messages: {
    "zh-CN": {
      tip: "什么时候问我：{mode}",
      menuTitle: "什么时候问我",
      modes: {
        plan: { label: "计划", desc: "先出计划，你同意后再动手" },
        strict: { label: "每步都问", desc: "改文件和运行命令前都先问你" },
        standard: { label: "只问命令", desc: "默认。只在运行命令前问你，改文件不问" },
        auto: { label: "不用问", desc: "默认遵循命令规则。开启「允许全部命令」后直接执行命令。可以读写这个账号下所有 Agent 和会话的项目文件" },
      },
    },
    en: {
      tip: "When to ask me: {mode}",
      menuTitle: "When to ask me",
      modes: {
        plan: { label: "Plan", desc: "Plans first, changes things only after you approve" },
        strict: { label: "Every step", desc: "Asks before every file change and every command" },
        standard: { label: "Commands only", desc: "Default. Asks before running a command; file changes go ahead" },
        auto: { label: "Never ask", desc: "Follows command rules unless “Allow all commands” is on. Reads and writes project files across all Agents and conversations in your account" },
      },
    },
  },
};
