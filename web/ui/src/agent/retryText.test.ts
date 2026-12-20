import { describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { isReask, retrySentence, retryText } from "./retryText";

// The asserted copy is Chinese: pin the locale.
setLocale("zh-CN");

describe("what a retry is called", () => {
  it("says a request that got no answer is being retried, in plain words for each cause", () => {
    expect(retryText({ attempt: 2, delayMs: 4000, kind: "stalled" })).toBe("模型暂时没有响应，正在重试（第 2 次，4 秒后）");
    expect(retryText({ attempt: 1, delayMs: 2000, kind: "connect" })).toBe("连不上模型服务，正在重试（第 1 次，2 秒后）");
    expect(retryText({ attempt: 1, delayMs: 2000, kind: "stream" })).toBe("和模型服务的连接断了，正在重试（第 1 次，2 秒后）");
    expect(retryText({ attempt: 3, delayMs: 8000, kind: "status", status: 429 })).toBe("模型服务太忙，正在重试（第 3 次，8 秒后）");
    expect(retryText({ attempt: 1, delayMs: 1000, kind: "status", status: 529 })).toBe("模型服务过载，正在重试（第 1 次，1 秒后）");
    expect(retryText({ attempt: 1, delayMs: 1000, kind: "status", status: 503 })).toBe("模型服务过载，正在重试（第 1 次，1 秒后）");
    expect(retryText({ attempt: 1, delayMs: 1000, kind: "status", status: 500 })).toBe("模型服务出错（500），正在重试（第 1 次，1 秒后）");
  });

  it("says a reply that was cut off is being asked for again", () => {
    expect(retryText({ attempt: 1, delayMs: 500, kind: "interrupted" })).toBe("回复中断，正在重问（第 1 次）");
    expect(retryText({ attempt: 2, delayMs: 1000, kind: "provider_error" })).toBe("模型服务中途出错，回复中断，正在重问（第 2 次，1 秒后）");
    expect(retryText({ attempt: 1, delayMs: 0, kind: "repetition" })).toBe("模型开始重复同样的内容，已停下，正在重问（第 1 次）");
    expect(["interrupted", "provider_error", "repetition"].every(isReask)).toBe(true);
    expect(["connect", "status", "stream", "stalled", "", "something-new"].some(isReask)).toBe(false);
  });

  it("writes the wait the way the rest of the page writes time", () => {
    // Under a second there is no length worth saying.
    expect(retryText({ attempt: 1, delayMs: 400, kind: "connect" })).toBe("连不上模型服务，正在重试（第 1 次）");
    // Whole seconds, never "0.5s" or "30000ms".
    expect(retryText({ attempt: 4, delayMs: 30000, kind: "connect" })).toBe("连不上模型服务，正在重试（第 4 次，30 秒后）");
    expect(retryText({ attempt: 5, delayMs: 61500, kind: "connect" })).toBe("连不上模型服务，正在重试（第 5 次，1 分 1 秒后）");
    // A wait the provider asked for says so.
    expect(retryText({ attempt: 1, delayMs: 20000, kind: "status", status: 429, serverDelay: true })).toBe("模型服务太忙，正在重试（第 1 次，对方要求等 20 秒）");
  });

  it("still says something sensible to an older server or a kind it does not know", () => {
    expect(retryText({ attempt: 2, delayMs: 3000 })).toBe("这次请求没有成功，正在重试（第 2 次，3 秒后）");
    expect(retryText({ attempt: 2, delayMs: 3000, kind: "something-new" })).toBe("这次请求没有成功，正在重试（第 2 次，3 秒后）");
    expect(retryText({ attempt: 0, delayMs: 3000, kind: "connect" })).toBe("连不上模型服务，正在重试");
    // A status retry without a status is not printed as "(0)".
    expect(retrySentence("status", 0)).toBe("failed");
    expect(retryText({ attempt: 1, delayMs: 0, kind: "status" })).toBe("这次请求没有成功，正在重试（第 1 次）");
  });

  it("is said in the page's language", () => {
    setLocale("en");
    try {
      expect(retryText({ attempt: 2, delayMs: 4000, kind: "stalled" })).toBe("The model has gone quiet — retrying (attempt 2, in 4s)");
      expect(retryText({ attempt: 1, delayMs: 0, kind: "interrupted" })).toBe("The reply was interrupted — asking again (attempt 1)");
    } finally { setLocale("zh-CN"); }
  });
});
