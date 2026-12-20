import { readFileSync } from "node:fs";
import { createSSRApp, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it } from "vitest";
import LogLines from "./LogLines.vue";
import { createLog, findIn, highlightLines, nearestAnsi, plainLog, useLog, type LogLine } from "./logHighlight";

const E = "\u001b";
const spans = (text: string, at = 0) => highlightLines(text)[at].spans.map(span => [span.cls, span.text]);
/** The class names of the span that holds `word`, on the line `at`. */
function cls(text: string, word: string, at = 0): string | undefined {
  const line = highlightLines(text)[at];
  const span = line.spans.find(part => part.text.includes(word));
  if (!span) throw new Error(`no span holds ${JSON.stringify(word)} in ${JSON.stringify(line.spans)}`);
  return span.cls;
}
const placeOf = (text: string, word: string, at = 0) => highlightLines(text)[at].spans.find(part => part.text.includes(word))?.place;

describe("the colours a program asks for", () => {
  it("draws the sixteen, foreground and background, and takes the codes out", () => {
    expect(spans(`${E}[31mred${E}[0m plain`)).toEqual([["a-f1", "red"], ["", " plain"]]);
    expect(spans(`${E}[90mgrey ${E}[97mbright`)).toEqual([["a-f8", "grey "], ["a-f15", "bright"]]);
    expect(spans(`${E}[41;33mx${E}[49my`)).toEqual([["a-b1 a-f3", "x"], ["a-f3", "y"]]);
    // A badge, a black or white word on a colour, is the skin's strongest text there.
    expect(spans(`${E}[42;30m PASS ${E}[0m`)).toEqual([["a-b2 a-on", " PASS "]]);
    expect(spans(`${E}[103mnote`)).toEqual([["a-b11 a-on", "note"]]);
  });
  it("draws 256 colours and 24-bit ones as the nearest of the sixteen", () => {
    expect(cls(`${E}[38;5;2mx`, "x")).toBe("a-f2");
    expect(cls(`${E}[38;5;196mx`, "x")).toBe("a-f9");
    expect(cls(`${E}[38;5;208mx`, "x")).toBe("a-f11");
    expect(cls(`${E}[38;5;244mx`, "x")).toBe("a-f8");
    expect(cls(`${E}[38;5;231mx`, "x")).toBe("a-f15");
    expect(cls(`${E}[48;5;22mx`, "x")).toBe("a-b2 a-on");
    expect(cls(`${E}[38;2;0;128;0mx`, "x")).toBe("a-f2");
    expect(cls(`${E}[38;2;255;0;255mx`, "x")).toBe("a-f13");
    // The ITU forms, with and without the colour space.
    expect(cls(`${E}[38:2::0:0:255mx`, "x")).toBe("a-f12");
    expect(cls(`${E}[38:2:0:0:255mx`, "x")).toBe("a-f12");
    expect(cls(`${E}[38:5:1mx`, "x")).toBe("a-f1");
    // Out of range, or cut short: nothing set, and nothing shown of the code.
    expect(spans(`${E}[38;5;999mx${E}[38;2;300;0;0my`)).toEqual([["", "xy"]]);
    expect([nearestAnsi(205, 0, 0), nearestAnsi(255, 0, 0), nearestAnsi(0, 0, 238), nearestAnsi(128, 128, 128), nearestAnsi(240, 240, 240), nearestAnsi(0, 205, 205)]).toEqual([1, 9, 12, 8, 15, 6]);
  });
  it("draws bold, faint, italic, underlined, struck and reversed words, and resets each", () => {
    expect(cls(`${E}[1;3;4mx`, "x")).toBe("b a-i a-u");
    expect(cls(`${E}[4;9mx`, "x")).toBe("a-us");
    expect(cls(`${E}[9mx`, "x")).toBe("a-s");
    expect(cls(`${E}[7mx`, "x")).toBe("a-inv");
    expect(cls(`${E}[2mx`, "x")).toBe("a-dim");
    expect(cls(`${E}[2;31mx`, "x")).toBe("a-f1");
    expect(spans(`${E}[1;31ma${E}[22mb${E}[39mc`)).toEqual([["a-f1 b", "a"], ["a-f1", "b"], ["", "c"]]);
    expect(spans(`${E}[31ma${E}[mb`)).toEqual([["a-f1", "a"], ["", "b"]]);
    expect(spans(`${E}[4ma${E}[4:0mb${E}[3ma${E}[23mb`)).toEqual([["a-u", "a"], ["", "b"], ["a-i", "a"], ["", "b"]]);
  });
  it("carries a colour from line to line until it is reset", () => {
    const lines = highlightLines(`${E}[32mgreen\nstill${E}[0m back\nplain`);
    expect(lines.map(line => line.spans.map(span => [span.cls, span.text]))).toEqual([[["a-f2", "green"]], [["a-f2", "still"], ["", " back"]], [["", "plain"]]]);
  });
  it("takes out what is not a colour: cursor moves, titles, links, character sets, controls", () => {
    expect(highlightLines(`a${E}[2Kb${E}[1Gc${E}[?25ld${E}[>4;2me`)[0].text).toBe("abcde");
    expect(highlightLines(`${E}]0;my title\u0007after`)[0].text).toBe("after");
    expect(highlightLines(`${E}]8;;https://example.test/x${E}\\link${E}]8;;${E}\\ text`)[0].text).toBe("link text");
    expect(highlightLines(`${E}(Bx${E}=y${E}7z`)[0].text).toBe("xyz");
    expect(highlightLines("a\u0007b\u0000c\u007fd\u009b31me")[0].text).toBe("abcde");
    // Cut off at the end of the line.
    expect(highlightLines(`text${E}[`)[0].text).toBe("text");
    expect(highlightLines(`x${E}[31`)[0].text).toBe("x");
    expect(highlightLines(`y${E}`)[0].text).toBe("y");
    expect(highlightLines(`${E}]unterminated title`)[0].text).toBe("");
  });
  it("writes what follows a carriage return over the line, and keeps a CRLF's line", () => {
    expect(highlightLines("10%\r50%\r100%")[0].text).toBe("100%");
    expect(highlightLines("done\r\nnext\r")[0].text).toBe("done");
    expect(highlightLines("done\r\nnext\r")[1].text).toBe("next");
    expect(highlightLines(`old\r${E}[Knew`)[0].text).toBe("new");
    expect(highlightLines(`kept\r${E}[0m`)[0].text).toBe("kept");
    expect(highlightLines("ab\bc")[0].text).toBe("ac");
  });
  it("never shows an escape character, whatever comes", () => {
    let seed = 7;
    const random = () => (seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648;
    const pieces = [`${E}[`, `${E}]`, E, "\u009b", "31", ";", ":", "m", "K", "\u0007", `${E}\\`, "\r", "\b", "x", "ERROR ", "\tat a.B.c(B.java:1)", "\n", "•••••••", "38;5;", "2;"];
    const text = Array.from({ length: 20000 }, () => pieces[Math.floor(random() * pieces.length)]).join("");
    for (const line of highlightLines(text)) {
      expect(line.text).not.toMatch(/[\u001b\u009b\u0007]/);
      for (const span of line.spans) expect(span.cls).toMatch(/^(?:[a-z0-9-]+(?: [a-z0-9-]+)*)?$/);
    }
  });
});

describe("what a line says, where it asks for no colours", () => {
  it("leaves a plain line plain, and a word in a sentence a word", () => {
    expect(spans("Hello, world")).toEqual([["", "Hello, world"]]);
    expect(spans("no errors so far")).toEqual([["", "no errors so far"]]);
    expect(spans("connection error occurred")).toEqual([["", "connection error occurred"]]);
    expect(spans(`${"x".repeat(90)} ERROR`)).toEqual([["", `${"x".repeat(90)} ERROR`]]);
    expect(highlightLines("")).toEqual([]);
    expect(spans("a\n\nb", 1)).toEqual([]);
  });
  it("Spring Boot: the time, pid, threads and logger set back, the level in its colour and the message with it", () => {
    const error = "2026-12-04T10:21:39.500+08:00 ERROR 1 --- [demo] [nio-8080-exec-1] o.a.c.c.C.[.[.[/].[dispatcherServlet]    : Servlet.service() threw exception";
    expect(cls(error, "2026-12-04T10:21:39.500+08:00")).toBe("c-time");
    expect(cls(error, "ERROR")).toBe("c-err b");
    expect(cls(error, "[nio-8080-exec-1]")).toBe("c-meta");
    expect(cls(error, "[dispatcherServlet]    :")).toBe("c-meta");
    expect(cls(error, "Servlet.service()")).toBe("c-err");
    const warn = "2026-12-04T10:21:37.125+08:00  WARN 1 --- [demo] [           main] o.s.b.a.o.j.JpaBaseConfiguration         : spring.jpa.open-in-view is enabled";
    expect(cls(warn, "WARN")).toBe("c-warn b");
    expect(cls(warn, "spring.jpa.open-in-view")).toBe("c-warn");
    const info = "2026-12-04T10:21:37.120+08:00  INFO 1 --- [demo] [           main] com.example.DemoApplication              : Started DemoApplication in 3.1 seconds";
    expect(cls(info, "INFO")).toBe("");
    expect(cls(info, "Started DemoApplication")).toBe("");
    expect(cls(info, "com.example.DemoApplication")).toBe("c-meta");
    const debug = "2026-12-04 10:21:40.000 DEBUG 1 --- [           main] org.hibernate.SQL                        : select * from orders";
    expect(cls(debug, "DEBUG")).toBe("c-dim");
    expect(cls(debug, "select * from orders")).toBe("c-dim");
    expect(cls("2026-12-04 10:21:40.000 TRACE 1 --- [main] o.h.type : binding", "binding")).toBe("c-dim");
  });
  it("logback, log4j2 and java.util.logging", () => {
    const logback = "10:21:37.120 [main] ERROR com.example.App - Something failed";
    expect(cls(logback, "10:21:37.120")).toBe("c-time");
    expect(cls(logback, "[main]")).toBe("c-meta");
    expect(cls(logback, "ERROR")).toBe("c-err b");
    expect(cls(logback, "com.example.App -")).toBe("c-meta");
    expect(cls(logback, "Something failed")).toBe("c-err");
    expect(cls("[main] WARN  com.example.Cache - cache miss", "[main]")).toBe("c-meta");
    expect(cls("[main] WARN  com.example.Cache - cache miss", "cache miss")).toBe("c-warn");
    expect(cls("Dec 04, 2026 10:21:37 AM org.apache.catalina.core.StandardWrapperValve invoke", "Dec 04, 2026 10:21:37 AM")).toBe("c-time");
    expect(cls("SEVERE: Servlet.service() for servlet [jsp] threw exception", "SEVERE:")).toBe("c-err b");
  });
  it("Python's logging, uvicorn and gunicorn, and an access log's status", () => {
    const line = "2026-12-04 10:21:37,120 - app.db - WARNING - slow query";
    expect(cls(line, "2026-12-04 10:21:37,120")).toBe("c-time");
    expect(cls(line, "app.db")).toBe("c-meta");
    expect(cls(line, "WARNING")).toBe("c-warn b");
    expect(cls(line, "slow query")).toBe("c-warn");
    expect(spans("ERROR:root:boom")).toEqual([["c-err b", "ERROR:"], ["c-meta", "root:"], ["c-err", "boom"]]);
    expect(cls("INFO:     Uvicorn running on http://0.0.0.0:8000", "Uvicorn")).toBe("");
    expect(cls("ERROR:    Exception in ASGI application", "Exception in ASGI")).toBe("c-err");
    const gunicorn = "[2026-12-04 10:21:37 +0000] [1] [ERROR] Exception in worker process";
    expect(cls(gunicorn, "[2026-12-04 10:21:37 +0000]")).toBe("c-time");
    expect(cls(gunicorn, "[1]")).toBe("c-meta");
    expect(cls(gunicorn, "[ERROR]")).toBe("c-err b");
    expect(cls("127.0.0.1 - - [04/Dec/2026 10:21:37] \"GET /boom HTTP/1.1\" 500 -", "500")).toBe("c-err b");
    expect(cls("127.0.0.1 - - [04/Dec/2026 10:21:37] \"GET /none HTTP/1.1\" 404 -", "404")).toBe("c-warn b");
    expect(cls("127.0.0.1 - - [04/Dec/2026 10:21:37] \"GET / HTTP/1.1\" 200 -", "200")).toBe("");
  });
  it("Go's log, slog and the JSON loggers say their level as a field", () => {
    expect(cls("2026/12/04 10:21:37 listening on :8080", "2026/12/04 10:21:37")).toBe("c-time");
    const slog = "time=2026-12-04T10:21:37.120+08:00 level=ERROR msg=\"db down\" err=\"dial tcp: connection refused\"";
    expect(cls(slog, "time=")).toBe("c-time");
    expect(cls(slog, "level=ERROR")).toBe("c-err b");
    expect(cls(slog, "db down")).toBe("c-err");
    expect(cls("{\"level\":\"warn\",\"ts\":1733280097.1,\"msg\":\"retrying\"}", "\"level\":\"warn\"")).toBe("c-warn b");
    expect(cls("{\"level\":50,\"time\":1733280097120,\"msg\":\"boom\"}", "\"level\":50")).toBe("c-err b");
    expect(placeOf("{\"level\":\"error\",\"caller\":\"app/main.go:20\",\"msg\":\"failed\"}", "main.go")).toEqual({ file: "app/main.go", line: 20 });
  });
  it("Java: the exception's name stands out, the frames are set back, the program's own places stand out of them", () => {
    expect(spans("java.lang.IllegalStateException: Failed to execute CommandLineRunner")).toEqual([["c-err b", "java.lang.IllegalStateException"], ["c-err", ": Failed to execute CommandLineRunner"]]);
    expect(spans("Exception in thread \"main\" java.lang.NullPointerException")).toEqual([["c-err", "Exception in thread \"main\" "], ["c-err b", "java.lang.NullPointerException"]]);
    expect(spans("Caused by: java.net.ConnectException: Connection refused")).toEqual([["c-err", "Caused by: "], ["c-err b", "java.net.ConnectException"], ["c-err", ": Connection refused"]]);
    const own = "\tat com.example.Shop.pay(Shop.java:42) ~[classes/:na]";
    expect(spans(own)).toEqual([["c-dim", "\tat com.example.Shop.pay("], ["c-path", "Shop.java:42"], ["c-dim", ") ~[classes/:na]"]]);
    expect(placeOf(own, "Shop.java")).toEqual({ file: "com/example/Shop.java", line: 42 });
    expect(spans("\tat org.springframework.web.servlet.FrameworkServlet.service(FrameworkServlet.java:885) ~[spring-webmvc-6.1.1.jar:6.1.1]")).toEqual([["c-dim", "\tat org.springframework.web.servlet.FrameworkServlet.service(FrameworkServlet.java:885) ~[spring-webmvc-6.1.1.jar:6.1.1]"]]);
    expect(cls("\tat java.base/java.lang.Thread.run(Thread.java:1583) [na:na]", "Thread.java")).toBe("c-dim");
    expect(cls("\tat jdk.proxy2/jdk.proxy2.$Proxy56.findAll(Unknown Source)", "Unknown Source")).toBe("c-dim");
    expect(spans("\t... 48 common frames omitted")).toEqual([["c-dim", "\t... 48 common frames omitted"]]);
    expect(cls("\tSuppressed: java.io.IOException: closed", "java.io.IOException")).toBe("c-err b");
  });
  it("Python: the traceback, its frames, and the exception it ends with", () => {
    expect(spans("Traceback (most recent call last):")).toEqual([["c-err b", "Traceback (most recent call last):"]]);
    const own = "  File \"/app/main.py\", line 10, in <module>";
    expect(spans(own)).toEqual([["c-dim", "  File \""], ["c-path", "/app/main.py"], ["c-dim", "\", "], ["c-path", "line 10"], ["c-dim", ", in <module>"]]);
    expect(placeOf(own, "main.py")).toEqual({ file: "/app/main.py", line: 10 });
    expect(cls("  File \"/usr/local/lib/python3.11/site-packages/flask/app.py\", line 1498, in __call__", "flask")).toBe("c-dim");
    expect(spans("ModuleNotFoundError: No module named 'flask'")).toEqual([["c-err b", "ModuleNotFoundError"], ["c-err", ": No module named 'flask'"]]);
    expect(cls("requests.exceptions.ConnectionError: HTTPConnectionPool(host='db', port=5432)", "requests.exceptions.ConnectionError")).toBe("c-err b");
    expect(cls("During handling of the above exception, another exception occurred:", "During")).toBe("c-err");
    const warning = "/app/main.py:12: DeprecationWarning: datetime.datetime.utcnow() is deprecated";
    expect(cls(warning, "/app/main.py:12")).toBe("c-path");
    expect(cls(warning, "DeprecationWarning")).toBe("c-warn b");
    expect(cls("    ^^^^^^^^^^", "^")).toBe("c-err");
  });
  it("Node: the error, its stack, and Node's own frames set further back", () => {
    expect(spans("Error: boom")).toEqual([["c-err b", "Error"], ["c-err", ": boom"]]);
    expect(cls("TypeError: Cannot read properties of undefined (reading 'id')", "TypeError")).toBe("c-err b");
    expect(cls("Error [ERR_MODULE_NOT_FOUND]: Cannot find package 'express'", "Error [ERR_MODULE_NOT_FOUND]")).toBe("c-err b");
    const own = "    at Object.<anonymous> (/app/server.js:12:11)";
    expect(spans(own)).toEqual([["c-dim", "    at Object.<anonymous> ("], ["c-path", "/app/server.js:12:11"], ["c-dim", ")"]]);
    expect(placeOf(own, "server.js")).toEqual({ file: "/app/server.js", line: 12, column: 11 });
    expect(cls("    at /app/routes/orders.js:30:7", "orders.js")).toBe("c-path");
    expect(cls("    at Module._compile (node:internal/modules/cjs/loader:1256:14)", "loader")).toBe("c-dim");
    expect(cls("    at Layer.handle (/app/node_modules/express/lib/router/layer.js:95:5)", "layer.js")).toBe("c-dim");
    expect(cls("    at async Promise.all (index 0)", "index 0")).toBe("c-dim");
  });
  it("Go: a compile error, a panic and its goroutines, a test run", () => {
    expect(spans("./main.go:15:9: undefined: summ")).toEqual([["c-path", "./main.go:15:9"], ["c-err", ": undefined: summ"]]);
    expect(placeOf("./main.go:15:9: undefined: summ", "main.go")).toEqual({ file: "./main.go", line: 15, column: 9 });
    expect(spans("# example.com/orders")).toEqual([["b", "# example.com/orders"]]);
    expect(spans("panic: runtime error: index out of range [5] with length 3")).toEqual([["c-err b", "panic:"], ["c-err", " runtime error: index out of range [5] with length 3"]]);
    const stack = highlightLines("goroutine 1 [running]:\nmain.main()\n\t/app/main.go:12 +0x1d\nnet/http.(*conn).serve(0xc000146000)\n\t/usr/local/go/src/net/http/server.go:2009 +0x5f4\nexit status 2");
    expect(stack.map(line => line.spans.map(span => [span.cls, span.text]))).toEqual([
      [["c-dim", "goroutine 1 [running]:"]],
      [["c-dim", "main.main()"]],
      [["c-dim", "\t"], ["c-path", "/app/main.go:12"], ["c-dim", " +0x1d"]],
      [["c-dim", "net/http.(*conn).serve(0xc000146000)"]],
      [["c-dim", "\t/usr/local/go/src/net/http/server.go:2009 +0x5f4"]],
      [["c-err b", "exit status 2"]],
    ]);
    expect(cls("--- FAIL: TestSum (0.00s)", "--- FAIL:")).toBe("c-err b");
    expect(cls("--- PASS: TestSum (0.00s)", "--- PASS:")).toBe("c-ok b");
    expect(cls("=== RUN   TestSum", "RUN")).toBe("c-dim");
    expect(spans("FAIL")).toEqual([["c-err b", "FAIL"]]);
    expect(cls("ok  \texample.com/orders\t0.012s", "ok")).toBe("c-ok b");
    expect(cls("FAIL\texample.com/orders\t0.012s", "FAIL")).toBe("c-err b");
    // What a test logs is the test's, not an error of the compiler's.
    expect(spans("    sum_test.go:12: expected 3, got 2")).toEqual([["", "    "], ["c-path", "sum_test.go:12"], ["", ": expected 3, got 2"]]);
  });
  it("Maven: its levels, its headings, its result, a failing test and a file it could not compile", () => {
    expect(spans("[INFO] Scanning for projects...")).toEqual([["", "[INFO] Scanning for projects..."]]);
    expect(spans("[WARNING] Using platform encoding")).toEqual([["c-warn b", "[WARNING]"], ["c-warn", " Using platform encoding"]]);
    const compile = "[ERROR] /app/src/main/java/com/example/Foo.java:[15,9] cannot find symbol";
    expect(cls(compile, "[ERROR]")).toBe("c-err b");
    expect(cls(compile, "Foo.java")).toBe("c-path");
    expect(placeOf(compile, "Foo.java")).toEqual({ file: "/app/src/main/java/com/example/Foo.java", line: 15, column: 9 });
    expect(cls(compile, "cannot find symbol")).toBe("c-err");
    expect(cls("[INFO] BUILD SUCCESS", "BUILD SUCCESS")).toBe("c-ok b");
    expect(cls("[INFO] BUILD FAILURE", "BUILD FAILURE")).toBe("c-err b");
    expect(cls("[INFO] --- maven-compiler-plugin:3.11.0:compile (default-compile) @ demo ---", "maven-compiler-plugin")).toBe("b");
    expect(cls("[INFO] -----------------------< com.example:demo >------------------------", "com.example:demo")).toBe("b");
    expect(cls("[INFO] Downloading from central: https://repo.maven.apache.org/maven2/x.pom", "Downloading")).toBe("c-dim");
    const tests = "[ERROR] Tests run: 3, Failures: 1, Errors: 0, Skipped: 0, Time elapsed: 0.05 s <<< FAILURE! -- in com.example.FooTest";
    expect(cls(tests, "Failures: 1")).toBe("c-err b");
    expect(cls(tests, "<<< FAILURE!")).toBe("c-err b");
    expect(cls("[INFO] demo ......................................... SUCCESS [  2.345 s]", "SUCCESS")).toBe("c-ok b");
  });
  it("Gradle and javac, in English and in Chinese", () => {
    expect(spans("> Task :compileJava FAILED")).toEqual([["c-dim", "> Task"], ["", " "], ["b", ":compileJava"], ["", " "], ["c-err b", "FAILED"]]);
    expect(cls("> Task :test UP-TO-DATE", "UP-TO-DATE")).toBe("c-dim");
    expect(cls("BUILD SUCCESSFUL in 5s", "BUILD SUCCESSFUL")).toBe("c-ok b");
    expect(cls("BUILD FAILED in 2s", "BUILD FAILED")).toBe("c-err b");
    expect(cls("FAILURE: Build failed with an exception.", "FAILURE:")).toBe("c-err b");
    expect(cls("* What went wrong:", "What went wrong")).toBe("b");
    expect(cls("FooTest > sums() FAILED", "FAILED")).toBe("c-err b");
    const javac = "/app/src/main/java/com/example/Foo.java:15: error: cannot find symbol";
    expect(cls(javac, "Foo.java:15")).toBe("c-path");
    expect(cls(javac, "error")).toBe("c-err b");
    expect(cls(javac, "cannot find symbol")).toBe("c-err");
    expect(spans("A.java:42: 错误: 找不到符号")).toEqual([["c-path", "A.java:42"], ["c-err", ": "], ["c-err b", "错误"], ["c-err", ": 找不到符号"]]);
    expect(cls("Foo.java:12: 警告: [removal] Integer(int) 已过时", "警告")).toBe("c-warn b");
    expect(cls("e: file:///app/src/main/kotlin/App.kt:12:5 Unresolved reference: foo", "e:")).toBe("c-err b");
  });
  it("npm, pnpm, yarn, Vite, TypeScript, ESLint and Jest", () => {
    expect(spans("npm ERR! code ELIFECYCLE")).toEqual([["c-err b", "npm ERR!"], ["c-err", " code ELIFECYCLE"]]);
    expect(cls("npm error code 1", "npm error")).toBe("c-err b");
    expect(cls("npm WARN deprecated inflight@1.0.6: This module is not supported", "npm WARN")).toBe("c-warn b");
    expect(cls(" ERR_PNPM_FETCH_404  GET https://registry.npmjs.org/x: Not Found - 404", "ERR_PNPM_FETCH_404")).toBe("c-err b");
    expect(cls(" WARN  deprecated x@1.0.0", "WARN")).toBe("c-warn b");
    expect(cls("error during build:", "error")).toBe("c-err b");
    expect(cls("warning \" > react-dom@18.2.0\" has unmet peer dependency", "warning")).toBe("c-warn b");
    expect(cls("✓ built in 1.23s", "✓")).toBe("c-ok b");
    expect(cls("✗ Build failed in 210ms", "✗")).toBe("c-err b");
    const tsc = "src/index.ts(12,5): error TS2322: Type 'string' is not assignable to type 'number'.";
    expect(cls(tsc, "src/index.ts(12,5)")).toBe("c-path");
    expect(placeOf(tsc, "index.ts")).toEqual({ file: "src/index.ts", line: 12, column: 5 });
    expect(cls(tsc, "error TS2322")).toBe("c-err b");
    expect(cls("src/index.ts:12:5 - error TS2322: Type 'string'", "src/index.ts:12:5")).toBe("c-path");
    expect(cls("  12:5  error  'x' is not defined  no-undef", "error")).toBe("c-err b");
    expect(cls(" FAIL  src/sum.test.js", "FAIL")).toBe("c-err b");
    expect(cls(" PASS  src/sum.test.js", "PASS")).toBe("c-ok b");
    expect(cls("Tests:       1 failed, 2 passed, 3 total", "1 failed")).toBe("c-err b");
    expect(cls("Tests:       1 failed, 2 passed, 3 total", "2 passed")).toBe("c-ok b");
  });
  it("pytest and pip", () => {
    const summary = "=================== 1 failed, 2 passed in 0.12s ===================";
    expect(cls(summary, "1 failed")).toBe("c-err b");
    expect(cls(summary, "2 passed")).toBe("c-ok b");
    expect(cls("============================== 3 passed in 0.05s ===============================", "3 passed")).toBe("c-ok b");
    expect(cls("E       assert 1 == 2", "assert")).toBe("c-err");
    expect(cls("FAILED tests/test_a.py::test_x - AssertionError: assert 1 == 2", "FAILED")).toBe("c-err b");
    expect(cls("tests/test_a.py::test_y PASSED                                   [ 50%]", "PASSED")).toBe("c-ok b");
    expect(cls("tests/test_a.py:12: AssertionError", "AssertionError")).toBe("c-err b");
    expect(cls("ERROR: Could not find a version that satisfies the requirement flask==9", "ERROR:")).toBe("c-err b");
    expect(cls("Successfully installed flask-3.0.0", "Successfully installed")).toBe("c-ok b");
    expect(cls("Requirement already satisfied: click in /usr/lib/python3/dist-packages", "Requirement")).toBe("c-dim");
  });
  it("a platform's exit code that is not zero", () => {
    expect(cls("pogo: step 1 ended with exit code 1", "exit code 1")).toBe("c-err b");
    expect(cls("pogo: step 1 ended with exit code 0", "exit code 0")).toBe("");
  });
  it("says where a secret's value was hidden, and not that the dots are it", () => {
    const line = highlightLines("TOKEN=•••••••• ok")[0];
    expect(line.spans).toEqual([{ text: "TOKEN=", cls: "" }, { text: "••••••••", cls: "masked", masked: true }, { text: " ok", cls: "" }]);
    expect(spans("a •• b")).toEqual([["", "a •• b"]]);
    expect(highlightLines(`${E}[31mkey=••••••${E}[0m`)[0].spans).toEqual([{ text: "key=", cls: "a-f1" }, { text: "••••••", cls: "masked", masked: true }]);
  });
});

describe("what is printed stays text", () => {
  const evil = `<script>alert(1)</script> <img src=x onerror="alert(2)"> ${E}[31m<b>red</b> & 'q'${E}[0m`;
  it("keeps markup as the characters it is", () => {
    expect(highlightLines(evil)[0].text).toBe(`<script>alert(1)</script> <img src=x onerror="alert(2)"> <b>red</b> & 'q'`);
  });
  it("is drawn as text, never as markup", async () => {
    const lines = highlightLines(`${evil}\n  File "<script>.py", line 1\n\tat <img onerror=x>.y(<b>.java:1)`);
    const html = await renderToString(createSSRApp({ render: () => h(LogLines, { lines }) }));
    expect(html).not.toMatch(/<script|<img|<b>/);
    expect(html).toContain("&lt;script&gt;alert(1)&lt;/script&gt;");
    expect(html).toContain("&lt;img src=x onerror=&quot;alert(2)&quot;&gt;");
    expect(html).toContain("&lt;b&gt;red&lt;/b&gt; &amp; &#39;q&#39;");
  });
  it("is printed with {{ }} in every view of an output", () => {
    for (const file of ["LogLines.vue", "OutputView.vue", "OutputStep.vue", "BuildDetail.vue", "BuildBlock.vue", "BuildOutput.vue", "LogsTab.vue"]) {
      const source = readFileSync(new URL(`./${file}`, import.meta.url), "utf8");
      expect(source, file).not.toMatch(/v-html|innerHTML/);
    }
  });
});

describe("an output as it grows", () => {
  /** An output like a service's: a Spring Boot start, an error with its stack, a build, colours, JSON lines. */
  function sample(count: number, from = 0): string {
    const kinds = [
      (n: number) => `2026-12-04T10:21:${String(n % 60).padStart(2, "0")}.120+08:00  INFO 1 --- [demo] [           main] com.example.DemoApplication              : request ${n} served in ${n % 97} ms`,
      (n: number) => `2026-12-04T10:21:${String(n % 60).padStart(2, "0")}.500+08:00 ERROR 1 --- [demo] [nio-8080-exec-${n % 9}] o.a.c.c.C.[.[.[/].[dispatcherServlet]    : Servlet.service() threw exception`,
      () => "java.lang.NullPointerException: Cannot invoke \"String.length()\" because \"s\" is null",
      (n: number) => `\tat com.example.DemoController.hello(DemoController.java:${n % 300})`,
      () => "\tat org.springframework.web.servlet.FrameworkServlet.service(FrameworkServlet.java:885) ~[spring-webmvc-6.1.1.jar:6.1.1]",
      (n: number) => `[INFO] Downloading from central: https://repo.maven.apache.org/maven2/org/x/${n}/x-${n}.pom`,
      (n: number) => `${E}[1;34mINFO${E}[0m ${E}[38;5;208mpool${E}[0m worker ${n} ${E}[32mready${E}[0m`,
      (n: number) => `{"level":"${n % 2 ? "warn" : "info"}","ts":1733280097.${n},"caller":"app/main.go:${n % 80}","msg":"tick ${n}"}`,
      (n: number) => `  File "/app/main.py", line ${n % 400}, in handler`,
      (n: number) => `plain text line number ${n} with nothing in it at all`,
    ];
    const out: string[] = [];
    for (let n = from; n < from + count; n++) out.push(kinds[n % kinds.length](n));
    return `${out.join("\n")}\n`;
  }
  const best = (runs: number, work: () => void) => {
    let least = Infinity;
    for (let i = 0; i < runs; i++) { const start = performance.now(); work(); least = Math.min(least, performance.now() - start); }
    return least;
  };

  it("reads it as it would read it whole, however the pages fall", () => {
    const text = sample(3000) + `${E}[31mred\ncarried\r\nprogress 1%\rprogress 100%\n${E}[0mend`;
    const whole = highlightLines(text).map(line => [line.id, line.text, line.spans]);
    let seed = 11;
    const random = () => (seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648;
    const log = createLog();
    for (let at = 0; at < text.length;) {
      at = Math.min(text.length, at + 1 + Math.floor(random() * 4000));
      log.update(text.slice(0, at));
      const view = log.view();
      view.lines(view.count - 50);
    }
    expect(log.view().lines(0).map(line => [line.id, line.text, line.spans])).toEqual(whole);
  });
  it("keeps a line's id while the output grows, and while its head is let go", () => {
    const log = createLog();
    const head = sample(1000);
    log.update(head);
    const before = log.view();
    const id = before.line(500).id, text = before.line(500).text;
    const grown = head + sample(10, 1000);
    log.update(grown);
    expect(log.view().line(500).id).toBe(id);
    // The page keeps at most so much and lets the beginning go, a line at a time (useBuildOutput.ts).
    const cut = grown.split("\n").slice(300).join("\n") + sample(20, 1010);
    log.update(cut);
    const after = log.view();
    expect(after.count).toBe(730);
    expect(after.line(200).id).toBe(id);
    expect(after.line(200).text).toBe(text);
    // Read anew: new ids, none used before. (A view is of the output as it was when it was taken.)
    const last = after.line(729).id;
    log.update("fresh\n");
    expect(log.view().count).toBe(1);
    expect(log.view().line(0).id).toBeGreaterThan(last);
  });
  it("keeps the lines it read when earlier ones come above them, and reads only those (a log read from its end)", () => {
    // The first line read is a stack's frame: the line put above it says what it is a frame of.
    const above = sample(303), below = sample(200, 303);
    const log = createLog();
    log.update(below);
    const before = log.view();
    const first = before.line(0), last = before.line(199).id;
    log.update(above + below);
    const after = log.view();
    expect(after.count).toBe(503);
    expect([after.line(303).id, after.line(303).text, after.line(502).id, after.line(0).id]).toEqual([first.id, first.text, last, first.id - 303]);
    expect(new Set(after.lines(0).map(line => line.id)).size).toBe(503);
    expect(after.lines(0).map(line => [line.text, line.spans])).toEqual(highlightLines(above + below).map(line => [line.text, line.spans]));
    // And again, above those.
    log.update(sample(5, 1000) + above + below);
    expect([log.view().count, log.view().line(308).id]).toEqual([508, first.id]);
  });
  it("reads anew the lines a colour set above them would go on into", () => {
    const log = createLog();
    log.update("below\n");
    const id = log.view().line(0).id;
    const whole = `${E}[31mred begins\nbelow\n`;
    log.update(whole);
    const view = log.view();
    expect(view.lines(0).map(line => [line.text, line.spans])).toEqual(highlightLines(whole).map(line => [line.text, line.spans]));
    expect(view.line(1).id).toBeGreaterThan(id);
  });
  it("draws the line still being written, and the same line once it is whole", () => {
    const log = createLog();
    log.update("done\nhalf a li");
    expect(log.view().count).toBe(2);
    expect(log.view().line(1).text).toBe("half a li");
    log.update("done\nhalf a line\n");
    expect(log.view().count).toBe(2);
    expect(log.view().line(1).text).toBe("half a line");
    log.update("");
    expect(log.view().count).toBe(0);
  });
  it("colours twenty thousand lines in a quarter of a second", () => {
    const text = sample(20000);
    const time = best(3, () => {
      const log = createLog();
      log.update(text);
      const view = log.view();
      for (let i = 0; i < view.count; i++) view.line(i);
    });
    // 1.8 MB, measured at about 22 ms on an M-series Mac (12-04); the bound leaves room for a busy machine.
    expect(time).toBeLessThan(250);
  });
  it("reads only what a page adds to a long output, and what it lets go of", () => {
    const head = sample(20000), more = sample(200, 20000);
    const ready = () => { const log = createLog(); log.update(head); log.view().lines(18500); return log; };
    const logs = Array.from({ length: 5 }, ready);
    let k = 0;
    const append = best(5, () => { const log = logs[k++]; log.update(head + more); log.view().lines(20200 - 1500); });
    // Measured at about 1 ms each (12-04): only the page's lines are read, and only the lines drawn coloured.
    expect(append).toBeLessThan(25);
    const cutAt = head.indexOf("\n", 200_000) + 1;
    const cuts = Array.from({ length: 5 }, ready);
    k = 0;
    const cut = best(5, () => { const log = cuts[k++]; log.update(head.slice(cutAt) + more); log.view().lines(log.view().count - 1500); });
    expect(cut).toBeLessThan(25);
  });
  it("takes a line's length in time, not its square, whatever is in it", () => {
    const lines = [
      `${"-".repeat(60_000)}x`, `[INFO] ${"-".repeat(60_000)}x`, `${"=".repeat(60_000)} x`, `=== ${"= ".repeat(30_000)}`,
      `${"a.".repeat(30_000)}java:1`, `${".java:1".repeat(10_000)}`, "[".repeat(60_000), `${E}[`.repeat(30_000), `${E}]${"x".repeat(60_000)}`,
      `\tat ${"a.".repeat(30_000)}(`, `    at ${"(".repeat(30_000)}`, "ERROR ".repeat(10_000), `${" ".repeat(60_000)}at x`,
      `"GET ${"a".repeat(60_000)}" 500`, `Caused by: ${"a.".repeat(30_000)}Exception`, `${"A".repeat(60_000)}: x`, `${"1".repeat(60_000)}:`,
      `${"x\r".repeat(30_000)}`, `{"level":${"\"".repeat(60_000)}`, `time=${"9".repeat(60_000)}`, `${"[a] ".repeat(15_000)}ERROR x`,
      `${"a".repeat(500)}.py:${"1".repeat(60_000)}`, `  File "${"a".repeat(60_000)}`, `\t${"a".repeat(60_000)}.go:1`,
    ];
    for (const line of lines) {
      const time = best(1, () => highlightLines(line));
      expect(time, line.slice(0, 24)).toBeLessThan(60);
    }
  });
});

describe("what is copied and searched", () => {
  it("is the text as shown: no colour codes, carriage returns done", () => {
    expect(plainLog(`${E}[31mred${E}[0m\r\nprogress 1%\rprogress 100%\nok\n`)).toBe("red\nprogress 100%\nok\n");
    expect(plainLog("plain\ntext")).toBe("plain\ntext");
    const log = createLog();
    log.update(`${E}[31mred line${E}[0m\nother\n`);
    expect(log.view().text()).toBe("red line\nother");
    expect(findIn(log.view(), "RED")).toEqual([log.view().firstId]);
    expect(findIn(log.view(), "31m")).toEqual([]);
    expect(findIn(log.view(), "  ")).toEqual([]);
  });
  it("follows the text it is given, in a page", () => {
    const text = ref("a\n");
    const log = useLog(() => text.value);
    expect(log.value.count).toBe(1);
    text.value += `${E}[33mb${E}[0m\n`;
    expect(log.value.count).toBe(2);
    expect(log.value.line(1).spans).toEqual([{ text: "b", cls: "a-f3" }]);
  });
  it("marks the lines found, and the one gone to", async () => {
    const lines: LogLine[] = highlightLines("one\ntwo\nthree");
    const html = await renderToString(createSSRApp({ render: () => h(LogLines, { lines, found: new Set([lines[0].id, lines[2].id]), at: lines[2].id }) }));
    expect(html.match(/class="found line"/g)).toHaveLength(1);
    expect(html.match(/class="found at line"/g)).toHaveLength(1);
    expect(html).toContain(`data-line="${lines[1].id}"`);
  });
});
