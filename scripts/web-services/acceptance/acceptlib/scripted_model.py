"""A scripted OpenAI-compatible model for the product stack. Runs inside a container.

It does exactly what the person's message tells it to. A message that contains

    ACCEPT-ID name ACCEPT-SCRIPT [{"tool": "web_service", "args": {…}}, …]

makes it call those tools one after another, one per turn, and then finish with
"ACCEPT-DONE". An argument written "$2.service_id" is taken from the JSON result
of the second call. Anything else is answered with one short line. Every tool
result it is shown is written to its log as one JSON line, under the name.
"""
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MARK, NAME = "ACCEPT-SCRIPT ", "ACCEPT-ID "


def text_of(message):
    content = message.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(part.get("text", "") for part in content if isinstance(part, dict))
    return ""


def script_in(messages):
    """The last message that carries a script: its steps, and what followed it."""
    for index in range(len(messages) - 1, -1, -1):
        if messages[index].get("role") == "user" and MARK in text_of(messages[index]):
            text = text_of(messages[index])
            steps, _ = json.JSONDecoder().raw_decode(text[text.index(MARK) + len(MARK):])
            name = text[text.index(NAME) + len(NAME):].split()[0] if NAME in text else ""
            return name, steps, messages[index + 1:]
    return "", None, []


def filled(value, results):
    if isinstance(value, str) and value.startswith("$") and "." in value:
        number, _, path = value[1:].partition(".")
        if number.isdigit() and 0 < int(number) <= len(results):
            found = results[int(number) - 1]
            for key in path.split("."):
                found = found.get(key) if isinstance(found, dict) else None
            return found if found is not None else value
    if isinstance(value, dict):
        return {key: filled(inner, results) for key, inner in value.items()}
    if isinstance(value, list):
        return [filled(inner, results) for inner in value]
    return value


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_GET(self):
        data = b'{"status":"ok","object":"list","data":[{"id":"accept-model","object":"model"}]}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        messages = request.get("messages") or []
        name, steps, after = script_in(messages)
        results = []
        for message in after:
            if message.get("role") == "tool":
                text = text_of(message)
                try:
                    results.append(json.loads(text))
                except ValueError:
                    start = text.find("{")
                    try:
                        results.append(json.JSONDecoder().raw_decode(text[start:])[0] if start >= 0 else {"text": text})
                    except ValueError:
                        results.append({"text": text})
                print(json.dumps({"script": name, "number": len(results), "text": text[:60000]}, ensure_ascii=False), flush=True)
        offered = {tool.get("function", {}).get("name") for tool in request.get("tools") or []}
        call = None
        if steps is not None and len(results) < len(steps):
            step = steps[len(results)]
            if step["tool"] in offered:
                call = (step["tool"], filled(step.get("args", {}), results))
            elif offered:  # a title or a suggestion is asked for without tools
                print(json.dumps({"script": name, "missing_tool": step["tool"], "offered": sorted(filter(None, offered))}), flush=True)
        answer = "ACCEPT-DONE" if steps is not None else "好的。"
        self.reply(request, call, answer, len(messages))

    def reply(self, request, call, answer, number):
        def frame(delta, finish=None):
            return ("data: " + json.dumps({"id": "accept", "object": "chat.completion.chunk", "created": int(time.time()), "model": request.get("model", ""),
                                           "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}, ensure_ascii=False) + "\n\n").encode()

        usage = {"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110}
        if not request.get("stream"):
            message = {"role": "assistant", "content": None if call else answer}
            if call:
                message["tool_calls"] = [{"id": f"call_{number}", "type": "function", "function": {"name": call[0], "arguments": json.dumps(call[1], ensure_ascii=False)}}]
            data = json.dumps({"id": "accept", "object": "chat.completion", "model": request.get("model", ""), "usage": usage,
                               "choices": [{"index": 0, "message": message, "finish_reason": "tool_calls" if call else "stop"}]}, ensure_ascii=False).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        self.close_connection = True
        self.wfile.write(frame({"role": "assistant"}))
        if call:
            self.wfile.write(frame({"tool_calls": [{"index": 0, "id": f"call_{number}", "type": "function", "function": {"name": call[0], "arguments": json.dumps(call[1], ensure_ascii=False)}}]}))
            self.wfile.write(frame({}, "tool_calls"))
        else:
            self.wfile.write(frame({"content": answer}))
            self.wfile.write(frame({}, "stop"))
        self.wfile.write(("data: " + json.dumps({"id": "accept", "object": "chat.completion.chunk", "model": request.get("model", ""), "choices": [], "usage": usage}) + "\n\ndata: [DONE]\n\n").encode())
        self.wfile.flush()


ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1])), Handler).serve_forever()
