import { describe, expect, it } from "vitest";
import { failureExcerpt, inFolder, withoutCommandStatus, withoutStorageNote } from "./resultText";

const NOTE = "[Stored result: R823675c5d96e399f; kind=log; original_status=error; text_complete=true. Use tool_result with result_id to search text, inspect fields or read byte ranges without repeating the action.]";

describe("what a tool's result says to the reader", () => {
  it("leaves out the host's note to the model at the end of a stored result", () => {
    expect(withoutStorageNote(`make: *** No rule to make target 'test'.  Stop.\n\nCommand exited with code 2\n\n${NOTE}`)).toBe("make: *** No rule to make target 'test'.  Stop.\n\nCommand exited with code 2");
    expect(withoutStorageNote(`Successfully wrote 150 bytes to report.md\n\n${NOTE}`)).toBe("Successfully wrote 150 bytes to report.md");
  });

  it("leaves out the shorter note a delivered result carries", () => {
    expect(withoutStorageNote("3 passed\n[Stored result: Rabc; use tool_result for the saved observation without repeating the action.]")).toBe("3 passed");
  });

  it("keeps what the tool itself said, including lines that say the observation is incomplete", () => {
    const text = `{"ok":true}\n[This observation is incomplete; missing or unserializable source content was not recovered.]\n\n${NOTE}`;
    expect(withoutStorageNote(text)).toBe('{"ok":true}\n[This observation is incomplete; missing or unserializable source content was not recovered.]');
  });

  it("does not touch a result with no note, or the words when they are the output itself", () => {
    expect(withoutStorageNote("plain output\n")).toBe("plain output\n");
    expect(withoutStorageNote("echoed: [Stored result: x] and more text after it")).toBe("echoed: [Stored result: x] and more text after it");
    expect(withoutStorageNote(NOTE)).toBe("");
  });
});

describe("the status a failed command ends with", () => {
  const OUT = "make: *** No rule to make target `test'.  Stop.\n";

  it("is left out where the record says the same thing", () => {
    expect(withoutCommandStatus(`${OUT}\n\nCommand exited with code 2`, { exit_code: 2 })).toBe(OUT.trimEnd());
    expect(withoutCommandStatus("partial output\n\n\nCommand timed out after 120 seconds", { timed_out: true })).toBe("partial output");
  });

  it("leaves a command that printed nothing with nothing", () => {
    expect(withoutCommandStatus("Command exited with code 1", { exit_code: 1 })).toBe("");
  });

  it("stays when the record does not say it, or says something else", () => {
    const text = `${OUT}\n\nCommand exited with code 2`;
    expect(withoutCommandStatus(text, {})).toBe(text);
    expect(withoutCommandStatus(text, { exit_code: 1 })).toBe(text);
    expect(withoutCommandStatus("out\n\nCommand timed out after 5 seconds", { exit_code: 124 })).toBe("out\n\nCommand timed out after 5 seconds");
    // Another ending the tool gives: nothing on the page says it, so it stays.
    expect(withoutCommandStatus("out\n\nCommand aborted", { exit_code: -1 })).toBe("out\n\nCommand aborted");
    // The same words inside the output are output.
    expect(withoutCommandStatus("Command exited with code 2 was printed\nand more", { exit_code: 2 })).toBe("Command exited with code 2 was printed\nand more");
  });
});

describe("what a failed step said, under its row", () => {
  it("is the whole text when it is short", () => {
    expect(failureExcerpt("make: *** No rule to make target `test'.  Stop.\n")).toBe("make: *** No rule to make target `test'.  Stop.");
  });

  it("is the last lines of a long output, where the error is", () => {
    const text = ["collecting ...", "", "test_a PASSED", "test_b FAILED", "", "E   assert 1 == 2", "1 failed, 1 passed in 0.12s", ""].join("\n");
    expect(failureExcerpt(text)).toBe("test_b FAILED\nE   assert 1 == 2\n1 failed, 1 passed in 0.12s");
  });

  it("keeps both ends of one long line: the reason is at the end", () => {
    const path = "/private/var/folders/workspace/agents/ag_faf118bed22ce5e5e2b068f7018cb429/" + "deep/".repeat(60) + "src";
    const text = `stat ${path}: no such file or directory`;
    const short = failureExcerpt(text);
    expect(short.length).toBeLessThanOrEqual(160);
    expect(short.startsWith("stat /private/var/folders/workspace/agents/")).toBe(true);
    expect(short.endsWith("src: no such file or directory")).toBe(true);
    expect(short).toContain(" … ");
  });

  it("names a path inside the conversation's folder by its place in it", () => {
    const dir = "/srv/pogo/workspace/agents/ag_faf118bed22ce5e5e2b068f7018cb429";
    expect(failureExcerpt(`open ${dir}/src/app.py: no such file or directory`, { workDir: dir })).toBe("open src/app.py: no such file or directory");
    expect(failureExcerpt(`stat ${dir}: permission denied`, { workDir: `${dir}/` })).toBe("stat .: permission denied");
    // A path somewhere else is left as it is, and so is everything when the folder is not known.
    expect(failureExcerpt("open /etc/hosts: permission denied", { workDir: dir })).toBe("open /etc/hosts: permission denied");
    expect(failureExcerpt(`open ${dir}/a.txt: no such file or directory`)).toBe(`open ${dir}/a.txt: no such file or directory`);
    expect(failureExcerpt("open /a.txt: no such file or directory", { workDir: "/" })).toBe("open /a.txt: no such file or directory");
  });

  it("shortens only where the folder begins a path, and only the whole folder", () => {
    // A short folder name that also sits inside another path.
    expect(failureExcerpt("open /srv/w/x.txt: permission denied", { workDir: "/w" })).toBe("open /srv/w/x.txt: permission denied");
    // A sibling whose name starts the same way.
    expect(failureExcerpt("stat /w/app-old/x: no such file or directory", { workDir: "/w/app" })).toBe("stat /w/app-old/x: no such file or directory");
    // Quoted, after a colon, at the start of a line, and with characters a pattern would trip on.
    expect(failureExcerpt("cp: cannot stat '/w/app (1)/a.txt': No such file or directory", { workDir: "/w/app (1)" })).toBe("cp: cannot stat 'a.txt': No such file or directory");
    expect(failureExcerpt("/w/app/run.sh: line 3: nope: command not found\nexit: /w/app", { workDir: "/w/app" })).toBe("run.sh: line 3: nope: command not found\nexit: .");
  });

  it("has nothing to say for an empty text", () => {
    expect(failureExcerpt("")).toBe("");
    expect(failureExcerpt("\n  \n")).toBe("");
  });
});

describe("a tool's message with the conversation's folder left out of its paths", () => {
  it("keeps every line and every word, and only shortens the paths", () => {
    const dir = "/srv/pogo/workspace/agents/ag_faf118bed22ce5e5e2b068f7018cb429";
    const text = `edit ${dir}/src/app.py failed:\n  old_string was not found in ${dir}/src/app.py\n  (searched 120 lines)`;
    expect(inFolder(text, dir)).toBe("edit src/app.py failed:\n  old_string was not found in src/app.py\n  (searched 120 lines)");
    expect(inFolder(text, undefined)).toBe(text);
    expect(inFolder("nothing to do with it", dir)).toBe("nothing to do with it");
  });
});
