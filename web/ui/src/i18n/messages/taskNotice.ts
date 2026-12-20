// TaskNotice.vue: the background-subagent completion card — one status line,
// the outcome folded behind it, and a link to the run's own tab.
export default {
  namespace: "taskNotice",
  messages: {
    "zh-CN": {
      completed: "后台任务完成",
      failed: "后台任务失败",
      turns: "{n} 轮",
      viewProcess: "查看过程",
      workDone: "会话完成",
      workBlocked: "会话没有完成",
      workNeedsUser: "会话需要你决定",
    },
    en: {
      completed: "Background task finished",
      failed: "Background task failed",
      turns: "{n} turns",
      viewProcess: "View process",
      workDone: "Conversation finished",
      workBlocked: "Conversation did not finish",
      workNeedsUser: "Conversation needs your decision",
    },
  },
};
