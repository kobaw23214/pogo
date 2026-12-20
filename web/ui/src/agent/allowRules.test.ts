import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { allowRulesOpen, allowRulesTarget, defaultGroupName, deniedByRule, deniedByRuleGroup, groupName, openAllowRules, problemOf, problemText, ruleEffect, ruleLabelFor, ruleRefusal, ruleWhat } from "./allowRules";

setLocale("zh-CN");
afterEach(() => setLocale("zh-CN"));

// What the model is told when a saved "always deny" rule refuses a call (web/policy.go denyRefusal).
const told = (quoted: string) => `Not run: the user has a saved rule to always refuse ${quoted}. Do not try to get the same done another way; if it is needed, say so and leave the decision to the user.`;

describe("saved rules in the reader's words", () => {
  it("reads which rule refused a step out of what the model was told", () => {
    expect(deniedByRule(told('"git push"'))).toBe("git push");
    expect(deniedByRule(told('"echo \\"hi\\" > out.txt"'))).toBe('echo "hi" > out.txt');
    // Go quotes a control character in a way JSON does not read: the text is kept.
    expect(deniedByRule(told('"a\\x01b"'))).toBe("a\\x01b");
    expect(deniedByRule("The user rejected this call")).toBeUndefined();
    expect(deniedByRule("Plan mode is on: nothing may be changed yet, so this call was not run.")).toBeUndefined();
    // Only the host's own sentence, from its start.
    expect(deniedByRule(`output: ${told('"git push"')}`)).toBeUndefined();
  });

  it("names a rule as the command itself, or every command that starts so", () => {
    expect(ruleLabelFor("git push", "git push origin main")).toBe("所有 git push … 命令");
    expect(ruleLabelFor("git push origin main", "git push origin main ")).toBe("git push origin main");
    expect(ruleWhat({ kind: "prefix", prefix: ["curl"] })).toBe("所有 curl … 命令");
    expect(ruleWhat({ kind: "exact", command: "make dist" })).toBe("make dist");
    setLocale("en");
    expect(ruleLabelFor("git push", "git push origin main")).toBe("Every git push … command");
  });

  it("reads an allow rule from a rule stored without an effect", () => {
    expect(ruleEffect({})).toBe("allow");
    expect(ruleEffect({ effect: "" })).toBe("allow");
    expect(ruleEffect({ effect: "ask" })).toBe("ask");
    expect(ruleEffect({ effect: "deny" })).toBe("deny");
  });

  it("says why a rule was not saved in the reader's words, by the server's code or its sentence", () => {
    // The rules endpoint's code.
    expect(ruleRefusal("anything", "rule_secret")).toMatch(/凭据/);
    // A card's answer reports the server's sentence (web/policy_rules.go).
    expect(ruleRefusal("the command looks like it carries a credential (a token, a password, a key); rules are kept on disk, so it is not saved")).toMatch(/凭据.*磁盘/);
    expect(ruleRefusal("this prefix would allow running anything and cannot be saved")).toMatch(/能运行任何东西/);
    expect(ruleRefusal("a command flagged as risky cannot be saved as a rule")).toMatch(/有风险/);
    expect(ruleRefusal("at most 200 rules per Agent")).toMatch(/200/);
    // Anything else as the server said it.
    expect(ruleRefusal("the rule does not cover the call it was saved from")).toBe("the rule does not cover the call it was saved from");
    setLocale("ja");
    expect(ruleRefusal("", "rule_secret")).toMatch(/認証情報/);
  });

  it("reads the rule group a refusal names, and reads one that names none as before", () => {
    const grouped = `Not run: the user has a saved rule to always refuse "^kubectl( .*)? delete( |$)" (rule group "生产环境"). Do not try to get the same done another way; if it is needed, say so and leave the decision to the user.`;
    expect(deniedByRule(grouped)).toBe("^kubectl( .*)? delete( |$)");
    expect(deniedByRuleGroup(grouped)).toBe("生产环境");
    expect(deniedByRuleGroup(told('"git push"'))).toBeUndefined();
    expect(deniedByRule(told('"git push"'))).toBe("git push");
  });

  it("shows a pattern as it is written, not as every command that starts so", () => {
    expect(ruleLabelFor("^terraform apply( |$)", "terraform apply -auto-approve")).toBe("^terraform apply( |$)");
    expect(ruleLabelFor("--force", "git push --force")).toBe("--force");
    expect(ruleLabelFor("git push", "git push origin")).toBe("所有 git push … 命令");
    expect(ruleWhat({ kind: "regex", pattern: "^go test( |$)" })).toBe("^go test( |$)");
  });

  it("names a group by what a person named it, else in the page's own words", () => {
    expect(groupName({ id: "g1", kind: "custom", name: "生产环境" })).toBe("生产环境");
    expect(groupName({ id: "saved-allow", kind: "saved" })).toBe("以后都允许");
    expect(groupName({ id: "saved-deny", kind: "saved", name: "不许做的" })).toBe("不许做的");
    expect(groupName({ id: "outbound", kind: "preset" })).toBe("其他对外发送");
    expect(defaultGroupName("saved-ask")).toBe("总是先问");
    expect(defaultGroupName("g1")).toBeUndefined();
    setLocale("en");
    expect(groupName({ id: "saved-allow", kind: "saved" })).toBe("Always allow");
  });

  it("says why a pattern or a group was not saved in the reader's words", () => {
    expect(problemText({ code: "rule_anchor", message: "x" })).toMatch(/\^ 开头/);
    expect(problemText({ code: "rule_regex", detail: "missing_paren", expr: "(abc", message: "x" })).toBe("这不是 RE2 能读的正则：少了右括号 )（在 (abc 这里）。");
    expect(problemText({ code: "rule_regex", detail: "perl_op", message: "x" })).toMatch(/向前看/);
    expect(problemText({ code: "rule_regex", detail: "a new kind", message: "x" })).toMatch(/写法不对/);
    expect(problemText({ code: "group_name", message: "x" })).toMatch(/40/);
    // One the page does not know: as the server said it.
    expect(problemText({ code: "", message: "the server said this" })).toBe("the server said this");
    const thrown = Object.assign(new Error("the pattern is not a regular expression"), { code: "rule_regex", details: { detail: "backreference", expr: "\\1" } });
    expect(problemOf(thrown)).toEqual({ code: "rule_regex", detail: "backreference", expr: "\\1", message: "the pattern is not a regular expression" });
  });

  it("opens the list at a group, or at the top when handed a click", () => {
    openAllowRules({ group: "saved-allow", rule: "r1" });
    expect(allowRulesOpen.value).toBe(true);
    expect(allowRulesTarget.value).toEqual({ group: "saved-allow", rule: "r1" });
    openAllowRules(new Event("click"));
    expect(allowRulesTarget.value).toBeNull();
    allowRulesOpen.value = false;
  });
});

