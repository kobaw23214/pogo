import threading
import time
import urllib.request

import pytest
import uvicorn
from fastapi.testclient import TestClient

from service.api import create_app
from service.store import NoteStore


@pytest.fixture
def client(tmp_path):
    return TestClient(create_app(str(tmp_path)))


def test_health(client):
    assert client.get("/health").status_code == 200


def test_notes_are_kept(client):
    created = client.post("/api/notes", json={"text": " 买牛奶 "})
    assert created.status_code == 201
    assert [note["text"] for note in client.get("/api/notes").json()["notes"]] == ["买牛奶"]


def test_an_empty_note_is_refused(client):
    assert client.post("/api/notes", json={"text": "  "}).status_code == 400


def test_notes_survive_a_reopen(tmp_path):
    NoteStore(tmp_path).add("买牛奶")
    assert [note["text"] for note in NoteStore(tmp_path).list()] == ["买牛奶"]


def test_reaches_itself_over_loopback(tmp_path):
    server = uvicorn.Server(uvicorn.Config(create_app(str(tmp_path)), host="127.0.0.1", port=0, log_level="warning"))
    thread = threading.Thread(target=server.run, daemon=True)
    thread.start()
    try:
        deadline = time.time() + 10
        while not server.started and time.time() < deadline:
            time.sleep(0.05)
        port = server.servers[0].sockets[0].getsockname()[1]
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/api/self", timeout=5) as response:
            assert response.status == 200
    finally:
        server.should_exit = True
        thread.join(timeout=10)
