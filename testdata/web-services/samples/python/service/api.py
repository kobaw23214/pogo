import hashlib
import json
import os
import urllib.error
import urllib.request
from pathlib import Path

from fastapi import FastAPI, Request
from fastapi.responses import HTMLResponse, JSONResponse
from pydantic import BaseModel

from . import VERSION
from .store import NoteStore

PAGE = (Path(__file__).resolve().parent / "index.html").read_text("utf-8")


class NewNote(BaseModel):
    text: str


def secret_digest(value: str) -> dict:
    """Reports whether the secret arrived without revealing it."""
    if not value:
        return {"set": False}
    return {"set": True, "sha256": hashlib.sha256(value.encode()).hexdigest()}


def create_app(directory: str | None = None) -> FastAPI:
    app = FastAPI(title="sample-python", version=VERSION)
    store = NoteStore(Path(directory or os.environ.get("POGO_DATA_DIR", "data")))

    @app.get("/health")
    def health() -> dict:
        return {"status": "ok"}

    @app.get("/api/info")
    def info() -> dict:
        return {
            "app": "sample-python", "language": "python", "version": VERSION,
            "mode": os.environ.get("APP_MODE", ""), "secret": secret_digest(os.environ.get("API_TOKEN", "")),
        }

    @app.get("/api/self")
    def reach_itself(request: Request):
        """Calls another endpoint of this same service over 127.0.0.1."""
        port = request.scope["server"][1]
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}/api/info", timeout=3) as response:
                return {"ok": True, "version": json.load(response)["version"]}
        except (OSError, urllib.error.URLError) as error:
            return JSONResponse({"ok": False, "error": str(error)}, status_code=502)

    @app.get("/api/notes")
    def notes() -> dict:
        return {"notes": store.list()}

    @app.post("/api/notes", status_code=201)
    def add(note: NewNote):
        if not note.text.strip():
            return JSONResponse({"error": "text is required"}, status_code=400)
        return store.add(note.text.strip())

    @app.get("/", response_class=HTMLResponse)
    def index() -> str:
        return PAGE

    return app
