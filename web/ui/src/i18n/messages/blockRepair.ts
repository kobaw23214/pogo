// A chart, diagram, formula or data table of an answer that did not draw as
// written (components/blocks/blockRepair.ts): the hint while it waits for the
// answer to be complete and while a model writes it again, the note on one
// drawn from a corrected source, the toggle for what was written, and the
// lines under a block that could not be mended, that could not be asked about
// just then, or that has no closing fence — the answer stopped inside it, or
// the model left it open.
export default {
  namespace: "blockRepair",
  messages: {
    "zh-CN": {
      hint: {
        echarts: "本次 ECharts 图表内容格式有误，正在重新绘制…",
        mermaid: "本次 Mermaid 图内容格式有误，正在重新绘制…",
        math: "本次公式格式有误，正在重新生成…",
        table: "本次数据表格式有误，正在重新生成…",
      },
      afterAnswer: {
        echarts: "本次 ECharts 图表内容格式有误，回答完成后将重新绘制",
        mermaid: "本次 Mermaid 图内容格式有误，回答完成后将重新绘制",
        math: "本次公式格式有误，回答完成后将重新生成",
        table: "本次数据表格式有误，回答完成后将重新生成",
      },
      fixed: "已自动修正格式",
      redrawn: "原内容格式有误，已重新绘制",
      showSource: "查看源码",
      hideSource: "收起源码",
      failed: "自动修正没有成功。",
      unavailable: "暂时没能请求重新绘制，可以重试。",
      cut: "这一块缺少结束标记，内容可能不完整。",
      retry: "重试",
    },
    en: {
      hint: {
        echarts: "This ECharts chart has format errors. Redrawing…",
        mermaid: "This Mermaid diagram has format errors. Redrawing…",
        math: "This formula has format errors. Rewriting…",
        table: "This data table has format errors. Rewriting…",
      },
      afterAnswer: {
        echarts: "This ECharts chart has format errors. It will be redrawn when the answer is complete.",
        mermaid: "This Mermaid diagram has format errors. It will be redrawn when the answer is complete.",
        math: "This formula has format errors. It will be rewritten when the answer is complete.",
        table: "This data table has format errors. It will be rewritten when the answer is complete.",
      },
      fixed: "Format corrected automatically",
      redrawn: "Redrawn from a source with format errors",
      showSource: "View source",
      hideSource: "Hide source",
      failed: "The automatic fix did not work.",
      unavailable: "Could not ask for a redraw just now. You can retry.",
      cut: "This block has no closing fence, so it may be incomplete.",
      retry: "Retry",
    },
  },
};
