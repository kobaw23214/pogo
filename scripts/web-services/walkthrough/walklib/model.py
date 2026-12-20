"""The walkthrough's model: OpenAI-compatible on port 8000, in a container next to the product.

    model.py PORT fake     does what the walkthrough registered for the person's message
                           (/walk/script): one tool call per turn, then the answer.
                           Nothing leaves the container.
    model.py PORT relay    hands every call to an upstream model and back: WALK_UPSTREAM_URL (…/v1)
                           and WALK_UPSTREAM_MODEL; the key comes through /walk/key, from inside the
                           container, and stays in this process's memory: not in its environment,
                           its arguments, a file or the log.

Both count calls, per scenario and in all. Past a limit a call is answered with one line and
no tool call, and the upstream is not asked: a scenario ends there instead of running on.

Control, only from inside the container (docker exec):
    POST /walk/begin   {"scenario", "max_calls", "max_total"}   from now on calls count for it
    POST /walk/script  {"match", "steps", "answers", "answer"}  fake: what to do for a message
    POST /walk/key     {"key"}                                  relay: the upstream's key
    GET  /walk/stats                                            calls and tokens per scenario

A script step is {"tool", "args", "as", "while", "max", "delay"}: "${label.path}" in args is taken from
the result of the step labelled so (its JSON; "${label}" alone is the whole text), and a step
with "while" (a condition, below) is called again while the condition holds, at most "max"
times; "delay" is seconds to wait before each of its calls (a person would not ask again at once).
The answer is the first of "answers" ([condition, text] pairs) whose condition holds,
else "answer". A condition is {"at": "label.path", one of: "equals", "in", "not_in",
"contains" (on the text), "missing": true}, or {"all": [...]} / {"any": [...]} of conditions.

The first call of each scenario writes what the model was given to the log, once: the tools'
names, the web_service tool's description and actions, and the system prompt's paragraph on
standing services; the walkthrough keeps it with the records.
"""
import hashlib
import http.client
import json
import os
import re
import ssl
import sys
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOCK = threading.Lock()
STATE = {"scenario": "", "max_calls": 0, "max_total": 0, "total": 0, "scripts": [], "stats": {}}
LIMIT_TEXT = "WALK-LIMIT：这一条的模型调用到了走查给的上限，停在这里。"


def text_of(message):
    content = message.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(part.get("text", "") for part in content if isinstance(part, dict))
    return ""


def as_json(text):
    """The JSON object in a tool result, whatever notes are around it; {} when there is none."""
    start = text.find("{")
    while start >= 0:
        try:
            value = json.JSONDecoder().raw_decode(text[start:])[0]
            if isinstance(value, dict):
                return value
        except ValueError:
            pass
        start = text.find("{", start + 1)
    return {}


def lookup(path, labels):
    label, _, rest = path.partition(".")
    if label not in labels:
        return None
    if not rest:
        return labels[label]["text"]
    found = labels[label]["json"]
    for key in rest.split("."):
        if isinstance(found, list) and key.isdigit() and int(key) < len(found):
            found = found[int(key)]
        elif isinstance(found, dict):
            found = found.get(key)
        else:
            return None
    return found


PLACE = re.compile(r"\$\{([^}]+)\}")


def filled(value, labels):
    if isinstance(value, str):
        whole = PLACE.fullmatch(value)
        if whole:
            found = lookup(whole.group(1), labels)
            return value if found is None else found
        return PLACE.sub(lambda m: str(lookup(m.group(1), labels)) if lookup(m.group(1), labels) is not None else m.group(0), value)
    if isinstance(value, dict):
        return {key: filled(inner, labels) for key, inner in value.items()}
    if isinstance(value, list):
        return [filled(inner, labels) for inner in value]
    return value


def holds(condition, labels):
    if not condition:
        return False
    if "all" in condition:
        return all(holds(part, labels) for part in condition["all"])
    if "any" in condition:
        return any(holds(part, labels) for part in condition["any"])
    found = lookup(condition["at"], labels)
    if "equals" in condition:
        return found == condition["equals"]
    if "in" in condition:
        return found in condition["in"]
    if "not_in" in condition:
        return found not in condition["not_in"]
    if "contains" in condition:
        label = condition["at"].partition(".")[0]
        return label in labels and condition["contains"] in labels[label]["text"]
    if condition.get("missing"):
        return found is None
    return found is not None


def script_for(messages):
    """The newest registered script whose words are in a person's message, and what followed that message."""
    with LOCK:
        scripts = list(STATE["scripts"])
    for index in range(len(messages) - 1, -1, -1):
        if messages[index].get("role") != "user":
            continue
        text = text_of(messages[index])
        for script in reversed(scripts):
            if script["match"] and script["match"] in text:
                return script, messages[index + 1:]
    return None, []


def next_move(script, after):
    """Replay what was called after the message; the next call, or None and the answer."""
    calls, results = [], {}
    for message in after:
        if message.get("role") == "assistant":
            for call in message.get("tool_calls") or []:
                calls.append(call.get("id", ""))
        elif message.get("role") == "tool":
            results[message.get("tool_call_id", "")] = text_of(message)
    steps, labels, position, again = script["steps"], {}, 0, 0
    for call in calls:
        if position >= len(steps):
            break
        step, text = steps[position], results.get(call, "")
        label = step.get("as") or str(position + 1)
        labels[label] = {"text": text, "json": as_json(text)}
        if step.get("while") and holds(step["while"], labels) and again + 1 < step.get("max", 5):
            again += 1
            continue
        position, again = position + 1, 0
    if position < len(steps):
        step = steps[position]
        if step.get("delay"):
            time.sleep(float(step["delay"]))
        return (step["tool"], filled(step.get("args", {}), labels)), ""
    for condition, text in script.get("answers") or []:
        if holds(condition, labels):
            return None, filled(text, labels)
    return None, filled(script.get("answer", "好的。"), labels)


def seen(request, scenario):
    """What the model is given, once per scenario: the tools and the system prompt's part on web services."""
    if not request.get("tools"):  # auxiliary requests (titles, suggested replies) have no tool table
        return
    with LOCK:
        first = scenario not in STATE.setdefault("seen", set())
        STATE["seen"].add(scenario)
    if not first and not scenario.startswith("C1#"):
        return
    tools, web, declaration = [], {}, None
    for tool in request.get("tools") or []:
        function = tool.get("function") or {}
        tools.append(function.get("name", ""))
        if function.get("name") == "web_service":
            declaration = function
            properties = (function.get("parameters") or {}).get("properties") or {}
            web = {"description": function.get("description", ""), "actions": (properties.get("action") or {}).get("enum"),
                   "parameters": {name: (value or {}).get("description", "") for name, value in properties.items()}}
    system = "\n".join(text_of(m) for m in request.get("messages") or [] if m.get("role") == "system")
    part = [p for p in system.split("\n") if "web_service" in p or "Standing services" in p or "standing service" in p]
    if scenario.startswith("C1#"):
        declaration_bytes = json.dumps(declaration, separators=(",", ":"), ensure_ascii=False).encode()
        print(json.dumps({"scenario": scenario, "web_service_sha256": hashlib.sha256(declaration_bytes).hexdigest()}), flush=True)
    if first:
        print(json.dumps({"scenario": scenario, "seen": {"tools": tools, "web_service": web, "system_chars": len(system), "system_web": part}}, ensure_ascii=False), flush=True)


def reserve():
    """Charge once before forwarding, including requests interrupted mid-response."""
    with LOCK:
        scenario = STATE["scenario"]
        row = STATE["stats"].setdefault(scenario or "-", {"calls": 0, "prompt_tokens": 0, "completion_tokens": 0, "limit_hits": 0, "errors": 0})
        if ((MODE == "relay" and not scenario)
                or (STATE["max_calls"] and row["calls"] >= STATE["max_calls"])
                or (STATE["max_total"] and STATE["total"] >= STATE["max_total"])):
            row["limit_hits"] += 1
            return scenario, None
        row["calls"] += 1
        STATE["total"] += 1
        return scenario, row


def finish(row, usage=None, error=False):
    with LOCK:
        if error:
            row["errors"] += 1
        if usage:
            row["prompt_tokens"] += int(usage.get("prompt_tokens") or 0)
            row["completion_tokens"] += int(usage.get("completion_tokens") or 0)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def local(self):
        return self.client_address[0] in ("127.0.0.1", "::1")

    def send_json(self, status, value):
        data = json.dumps(value, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/walk/stats" and self.local():
            with LOCK:
                self.send_json(200, {"total": STATE["total"], "scenario": STATE["scenario"], "stats": STATE["stats"]})
            return
        self.send_json(200, {"object": "list", "data": [{"id": "accept-model", "object": "model"}]})

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}"
        if self.path.startswith("/walk/"):
            if not self.local():
                self.send_json(403, {"error": "control is only for the walkthrough"})
                return
            self.control(json.loads(body))
            return
        request = json.loads(body)
        scenario, row = reserve()
        seen(request, scenario)
        if row is None:
            print(json.dumps({"scenario": scenario, "limit": True}), flush=True)
            self.answer(request, None, LIMIT_TEXT)
            return
        if MODE == "relay":
            if not UPSTREAM["key"]:
                finish(row, error=True)
                self.send_json(503, {"error": {"message": "walkthrough relay: no key was given (/walk/key)"}})
                return
            self.relay(request, scenario, row)
            return
        offered = {tool.get("function", {}).get("name") for tool in request.get("tools") or []}
        call, answer = None, "好的。"
        if offered:  # a title or a suggestion is asked for without tools
            script, after = script_for(request.get("messages") or [])
            if script is not None:
                call, answer = next_move(script, after)
                if call and call[0] not in offered:
                    print(json.dumps({"scenario": STATE["scenario"], "missing_tool": call[0], "offered": sorted(filter(None, offered))}, ensure_ascii=False), flush=True)
                    call, answer = None, f"WALK-MISSING：这个 Agent 没有 {call[0]} 这个工具。"
        finish(row, {"prompt_tokens": 100, "completion_tokens": 10})
        self.answer(request, call, answer)

    def control(self, value):
        with LOCK:
            if self.path == "/walk/begin":
                STATE["scenario"] = value.get("scenario", "")
                STATE["max_calls"] = int(value.get("max_calls") or 0)
                STATE["max_total"] = int(value.get("max_total") or 0)
                STATE["scripts"] = []
            elif self.path == "/walk/pause":
                # Freeze forwarding before a dependency-mode change replaces this relay.
                STATE["scenario"] = ""
                self.send_json(200, {"total": STATE["total"]})
                return
            elif self.path == "/walk/script":
                STATE["scripts"].append(value)
            elif self.path == "/walk/key":
                UPSTREAM["key"] = str(value.get("key") or "")
            else:
                self.send_json(404, {"error": "unknown"})
                return
        self.send_json(200, {"ok": True})

    def answer(self, request, call, answer):
        """A reply in the shape asked for: streamed or whole."""
        number = len(request.get("messages") or [])
        usage = {"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110}
        tool_calls = [{"index": 0, "id": f"call_{number}_{int(time.time() * 1000) % 100000}", "type": "function",
                       "function": {"name": call[0], "arguments": json.dumps(call[1], ensure_ascii=False)}}] if call else None
        if not request.get("stream"):
            message = {"role": "assistant", "content": None if call else answer}
            if call:
                message["tool_calls"] = [{key: value for key, value in tool_calls[0].items() if key != "index"}]
            self.send_json(200, {"id": "walk", "object": "chat.completion", "model": request.get("model", ""), "usage": usage,
                                 "choices": [{"index": 0, "message": message, "finish_reason": "tool_calls" if call else "stop"}]})
            return

        def frame(delta, finish=None):
            return ("data: " + json.dumps({"id": "walk", "object": "chat.completion.chunk", "created": int(time.time()), "model": request.get("model", ""),
                                           "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}, ensure_ascii=False) + "\n\n").encode()

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        self.close_connection = True
        self.wfile.write(frame({"role": "assistant"}))
        if call:
            self.wfile.write(frame({"tool_calls": tool_calls}))
            self.wfile.write(frame({}, "tool_calls"))
        else:
            self.wfile.write(frame({"content": answer}))
            self.wfile.write(frame({}, "stop"))
        self.wfile.write(("data: " + json.dumps({"id": "walk", "object": "chat.completion.chunk", "model": request.get("model", ""), "choices": [], "usage": usage}) + "\n\ndata: [DONE]\n\n").encode())
        self.wfile.flush()

    def relay(self, request, scenario, row):
        """One call to the upstream, passed back as it comes; its usage counted."""
        upstream = urllib.parse.urlsplit(UPSTREAM["url"])
        body = dict(request)
        body["model"] = UPSTREAM["model"]
        stream = bool(body.get("stream"))
        if stream:
            options = dict(body.get("stream_options") or {})
            options["include_usage"] = True
            body["stream_options"] = options
        if upstream.scheme == "https":
            connection = http.client.HTTPSConnection(upstream.hostname, upstream.port or 443, timeout=600, context=ssl.create_default_context())
        else:
            connection = http.client.HTTPConnection(upstream.hostname, upstream.port or 80, timeout=600)
        headers = {"Content-Type": "application/json", "Accept": "text/event-stream" if stream else "application/json"}
        if UPSTREAM["key"]:
            headers["Authorization"] = "Bearer " + UPSTREAM["key"]
        started = time.monotonic()
        try:
            connection.request("POST", upstream.path.rstrip("/") + "/chat/completions", json.dumps(body).encode(), headers)
            response = connection.getresponse()
        except (OSError, http.client.HTTPException) as error:
            finish(row, error=True)
            connection.close()
            print(json.dumps({"scenario": scenario, "upstream_error": type(error).__name__}), flush=True)
            self.send_json(502, {"error": {"message": f"walkthrough relay: upstream unreachable ({type(error).__name__})"}})
            return
        try:
            if not 200 <= response.status < 300:
                finish(row, error=True)
                self.send_json(response.status, {"error": {"message": f"upstream returned HTTP {response.status}"}})
                return
            usage = self.forward_response(response, stream)
        except (OSError, http.client.HTTPException):
            finish(row, error=True)
            self.close_connection = True
            return
        finally:
            connection.close()
        finish(row, usage, error=response.status != 200)
        print(json.dumps({"scenario": scenario, "status": response.status, "seconds": round(time.monotonic() - started, 1)}), flush=True)

    def forward_response(self, response, stream):
        usage = None
        self.send_response(response.status)
        self.send_header("Content-Type", response.getheader("Content-Type") or "application/json")
        if not stream or response.status != 200:
            data = response.read()
            try:
                usage = json.loads(data).get("usage")
            except (ValueError, AttributeError):
                usage = None
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        else:
            self.send_header("Connection", "close")
            self.end_headers()
            self.close_connection = True
            while True:
                line = response.readline()
                if not line:
                    break
                if line.startswith(b"data:") and b'"usage"' in line:
                    try:
                        usage = json.loads(line[5:]).get("usage") or usage
                    except ValueError:
                        pass
                self.wfile.write(line)
                if line == b"\n":
                    self.wfile.flush()
            self.wfile.flush()
        return usage


if __name__ == "__main__":
    MODE = sys.argv[2] if len(sys.argv) > 2 else "fake"
    UPSTREAM = {"url": os.environ.get("WALK_UPSTREAM_URL", ""), "model": os.environ.get("WALK_UPSTREAM_MODEL", ""), "key": ""}
    if MODE == "relay" and not (UPSTREAM["url"] and UPSTREAM["model"]):
        sys.exit("relay needs WALK_UPSTREAM_URL and WALK_UPSTREAM_MODEL")
    ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1])), Handler).serve_forever()
