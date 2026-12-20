"""One HTTP request, without redirects, proxies or exceptions."""
from __future__ import annotations

import http.client
import json
import urllib.parse
from typing import Any, Optional, Union


def call(method: str, url: str, body: Union[bytes, str, dict, list, None] = None, headers: Optional[dict[str, str]] = None, timeout: float = 30) -> tuple[int, bytes, dict[str, str]]:
    """(status, body, headers); status 0 when there was no answer, the reason in body."""
    parts = urllib.parse.urlsplit(url)
    send = dict(headers or {})
    if isinstance(body, (dict, list)):
        body = json.dumps(body, ensure_ascii=False).encode()
        send.setdefault("Content-Type", "application/json")
    elif isinstance(body, str):
        body = body.encode()
    maker = http.client.HTTPSConnection if parts.scheme == "https" else http.client.HTTPConnection
    connection = maker(parts.hostname, parts.port, timeout=timeout)
    try:
        connection.request(method, parts.path + ("?" + parts.query if parts.query else "") or "/", body=body, headers=send)
        response = connection.getresponse()
        return response.status, response.read(), {k.lower(): v for k, v in response.getheaders()}
    except (OSError, http.client.HTTPException) as error:
        return 0, f"{type(error).__name__}: {error}".encode(), {}
    finally:
        connection.close()


def decode(body: bytes) -> Any:
    try:
        return json.loads(body)
    except ValueError:
        return body.decode("utf-8", "replace")
