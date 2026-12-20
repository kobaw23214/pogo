export default {
  namespace: "incomingArgs",
  messages: {
    "zh-CN": {
      toolFallback: "tool",
      received: "已接收 {kb} KB",
      generating: "生成中 {kb} KB · {lines} 行",
      notWritten: "尚未写入",
      earlierLines: "前面还有 {n} 行",
      rewriting: "改写中：写到第 {reached} 行，原文件共 {base} 行",
      rewriteSame: "到这里都和原文件一样",
      rewriteOver: "和原文件差别很大，写完后列出全部改动",
    },
    en: {
      toolFallback: "tool",
      received: "Received {kb} KB",
      generating: "Generating {kb} KB · {lines} lines",
      notWritten: "Not written yet",
      earlierLines: "{n} earlier line not shown | {n} earlier lines not shown",
      rewriting: "Rewriting: at line {reached} of a file that had {base}",
      rewriteSame: "Same as the file so far",
      rewriteOver: "Very different from the file; the whole change shows once it is written",
    },
  },
};
