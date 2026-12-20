import { describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { failureCode, failureDetails, failureText, limitSize, memorySize, problemText, reasonOf, serviceReason, warningText } from "./webServiceErrors";

await setLocale("zh-CN");
const refused = (code: string, details?: Record<string, unknown>) => Object.assign(new Error(`${code}: in English`), { status: 409, code, details: { error: "x", code, ...(details ? { details } : {}) } });

describe("what went wrong with a service, in the reader's language", () => {
  it("goes by the code, never the server's English", () => {
    expect(failureText(refused("PROFILE_UNAVAILABLE"))).toBe("这台 Pogo 没有装这种语言的环境");
    expect(serviceReason({ code: "SERVICE_OUT_OF_MEMORY", message: "the service ran out of memory" })).toBe("内存不够，被停掉了");
    expect(serviceReason(undefined)).toBe("");
    expect(serviceReason({ code: "PROFILE_UNAVAILABLE", message: "step 1: the go toolchain runs one of: go, gofmt" })).toBe("构建命令只能用 go, gofmt");
    expect(serviceReason({ code: "PROFILE_UNAVAILABLE", message: "this runner cannot build: no image" })).toBe("这台 Pogo 没有装这种语言的环境");
  });
  it("shows a code it does not know as it came, without the code", () => {
    expect(serviceReason({ code: "SOMETHING_NEW", message: "SOMETHING_NEW: it is raining" })).toBe("it is raining");
    expect(failureText(Object.assign(new Error("boom"), { status: 500 }))).toBe("boom");
  });
  it("knows a lost connection by there being no answer", () => {
    expect(failureText(new TypeError("Failed to fetch"))).toBe("没连上，检查网络后重试");
    expect(failureText(Object.assign(new Error("network"), { code: "NETWORK" }))).toBe("没连上，检查网络后重试");
  });
  it("puts the numbers in", () => {
    expect(reasonOf("QUOTA_EXCEEDED", { scope: "session", current: 2, limit: 2 })).toBe("这个会话里的服务到上限了（2 / 2）");
    expect(reasonOf("QUOTA_EXCEEDED", { scope: "builds", current: 3, limit: 3 })).toBe("同时在构建的到上限了（3 / 3）");
    expect(reasonOf("BUILD_LIMIT_EXCEEDED", { limit: "memory" })).toBe("构建用的内存超过了上限");
    expect(reasonOf("INVALID_SETTINGS", { field: "memory_mib", limit: 2048 })).toBe("内存最多 2 GB");
    expect(failureText(refused("VERSION_STALE", { base: 7, latest: 9, changed: [] }))).toBe("已经有 v9.0.0 了");
    // What is kept of a version (pogo/webunit/records.go): by what it is called, or its number from before labels.
    expect(failureText(refused("VERSION_RECORD_ONLY", { version: 5, version_label: "v26.12.4-rc.2", kept: "record", versions: ["v26.12.5-rc.3"] }))).toBe("v26.12.4-rc.2 只留了记录，文件已经删了");
    expect(failureText(refused("VERSION_RECORD_ONLY", { version: 2, kept: "name", versions: [] }))).toBe("v2.0.0 在开始记录之前就删了，只记得版本号");
    expect(failureText(refused("SECRET_IN_SOURCE", { secrets: ["TOKEN"], files: ["a.yml", "b.yml"] }))).toBe("源码里有密钥的值（TOKEN，在 a.yml, b.yml），去掉以后重新存");
  });
  it("reads the code and the details of what was thrown", () => {
    expect(failureCode(refused("UNIT_BUSY"))).toBe("UNIT_BUSY");
    expect(failureCode(new Error("x"))).toBe("");
    expect(failureDetails(refused("X", { limit: 3 }))).toEqual({ limit: 3 });
    expect(failureDetails(undefined)).toEqual({});
  });
  it("writes sizes the way limits are counted", () => {
    expect([limitSize(200 * 2 ** 20), limitSize(2 ** 30), limitSize(1536)]).toEqual(["200 MB", "1 GB", "1.5 KB"]);
    expect([memorySize(512), memorySize(1024), memorySize(1536), memorySize(700)]).toEqual(["512 MB", "1 GB", "1.5 GB", "700 MB"]);
  });
  it("gives one line a reason a package cannot be taken, with what it is about", () => {
    expect(problemText({ code: "PATH_OUTSIDE", file: "../../etc/passwd", message: "x" })).toEqual({ text: "路径跑到包外面去了", about: "../../etc/passwd" });
    expect(problemText({ code: "TOO_MANY_FILES", message: "x", limit: 20000 })).toEqual({ text: "文件太多，最多 20000 个", about: "" });
    expect(problemText({ code: "UNPACKED_TOO_LARGE", message: "x", limit: 2 ** 30 }).text).toBe("解开以后太大，最多 1 GB");
    expect(problemText({ code: "MANIFEST_INVALID", file: "pogo-web.json", message: "start is missing" })).toEqual({ text: "清单写得不对", about: "start is missing" });
    expect(problemText({ code: "NEW_ONE", file: "a", message: "NEW_ONE: odd" })).toEqual({ text: "有一处不能导入", about: "a · odd" });
  });
  it("gives a warning its words", () => {
    expect(warningText({ code: "DEPENDENCIES_NOT_INSTALLED", file: "requirements.txt", message: "x" })).toEqual({ text: "依赖没有装进来", about: "requirements.txt" });
    expect(warningText({ code: "NEW_ONE", message: "NEW_ONE: odd" })).toEqual({ text: "odd", about: "" });
  });
  it("has words for every code in every language the app has", () => {
    // coverage.test.ts holds the keys to all languages; this holds the codes to keys.
    expect(i18n.global.t("webServicePanel.reason.unknown")).toBe("原因不明，稍后重试");
  });
});
