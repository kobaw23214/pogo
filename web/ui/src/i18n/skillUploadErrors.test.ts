import { afterEach, describe, expect, it } from "vitest";
import { gt, messageCatalogs, setLocale, SUPPORTED_LOCALES, type MessageTree } from ".";
import { localizeHostError } from "@/api/hostErrorCopy";
import hostErrors from "./messages/hostErrors";
import skillLibrary from "./messages/skillLibrary";

afterEach(() => { setLocale("zh-CN"); });
const reasons = [
  "技能包需要一个包含 description 的 SKILL.md，且每个压缩包只能包含一个技能",
  "服务器已通过 -no-skills 关闭技能，无法添加技能",
  "服务器未配置浏览器，无法使用需要浏览器的技能",
  '技能名称 "demo" 已被其他技能占用，上传的技能无法加载',
  "Demo：技能需要 linux/amd64，当前执行平台为 linux/arm64；请安装 linux/arm64 版本的技能包，或在匹配的部署中运行",
  "服务器的技能执行环境不可用：本地技能沙箱缺少 bubblewrap，请使用包含运行器的 Pogo 镜像",
  "服务器的技能执行环境不可用：技能声明需要 2048 MiB 内存，当前容器为分析预留的预算为 1536 MiB；请提高 POGO_MEMORY_LIMIT 后重启",
  '无法解压技能文件：技能压缩包中的路径 "../escape" 不安全',
  "技能包没有通过校验：technical diagnostic",
  "无法读取技能上传：技能压缩包超过 1 MB",
  "技能包没有通过校验：技能的 description 必须包含 1–1024 个字符",
  '技能包没有通过校验：技能目录 "folder" 必须与 SKILL.md 中的名称 "demo" 一致',
];

describe("skill upload rejection copy", () => {
  it.each(SUPPORTED_LOCALES)("provides the sentence and all new host templates directly in %s", locale => {
    setLocale(locale);
    expect(gt("skillLibrary.upload.rejected")).toBe(skillLibrary.messages[locale].upload.rejected);
    for (const key of Object.keys(hostErrors.messages["zh-TW"])) {
      const table = hostErrors.messages[locale] as Record<string, string>;
      expect(table[key]?.trim(), `${locale}:${key}`).toBeTruthy();
      expect((messageCatalogs[locale].hostErrors as MessageTree)[key]).toBe(table[key]);
    }
    for (const reason of reasons) {
      const result = localizeHostError(reason);
      expect(result).not.toMatch(/hostErrors\.|\{p\d+\}/);
      if (locale === "zh-CN") expect(result).toBe(reason);
      else { expect(result).not.toBe(reason); if (locale !== "zh-TW" && locale !== "ja") expect(result).not.toMatch(/\p{Script=Han}/u); }
    }
  });
  it.each(SUPPORTED_LOCALES)("removes unused filters and disable copy in %s", locale => {
    const messages = messageCatalogs[locale];
    const library = messages.skillLibrary as MessageTree;
    expect((library.filters as MessageTree).unavailable).toBeUndefined();
    expect((library.detail as MessageTree).disable).toBeUndefined();
    expect((messages.studioSentences as MessageTree).disableSkill).toBeUndefined();
    for (const key of ["text203", "text245", "text248", "text253"]) expect((messages.studioManagement as MessageTree)[key]).toBeUndefined();
  });
});
