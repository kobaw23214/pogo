// The words for a moment and for a length of time (agent/timeText.ts). Dates,
// weekdays and the clock itself come from Intl; only what Intl has no phrase
// for lives here. Abbreviated units on purpose where a language inflects them:
// "5 min ago" needs no plural rule.
export default {
  namespace: "timeText",
  messages: {
    "zh-CN": {
      justNow: "刚刚",
      minutesAgo: "{n} 分钟前",
      hoursAgo: "{n} 小时前",
      todayAt: "今天 {time}",
      yesterdayAt: "昨天 {time}",
      yesterday: "昨天",
      seconds: "{n} 秒",
      minutes: "{n} 分",
      minutesSeconds: "{m} 分 {s} 秒",
      hours: "{n} 小时",
      hoursMinutes: "{h} 小时 {m} 分",
    },
    en: {
      justNow: "Just now",
      minutesAgo: "{n} min ago",
      hoursAgo: "{n} hr ago",
      todayAt: "Today {time}",
      yesterdayAt: "Yesterday {time}",
      yesterday: "Yesterday",
      seconds: "{n}s",
      minutes: "{n}m",
      minutesSeconds: "{m}m {s}s",
      hours: "{n}h",
      hoursMinutes: "{h}h {m}m",
    },
  },
};
