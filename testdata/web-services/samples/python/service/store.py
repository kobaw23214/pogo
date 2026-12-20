import json
import os
import threading
import uuid
from datetime import datetime, timezone
from pathlib import Path


class NoteStore:
    """Keeps the notes in one JSON file, so data survives a restart and a change of version."""

    def __init__(self, directory: Path) -> None:
        directory.mkdir(parents=True, exist_ok=True)
        self._file = directory / "notes.json"
        self._lock = threading.Lock()

    def _load(self) -> list[dict]:
        if not self._file.exists():
            return []
        return json.loads(self._file.read_text("utf-8"))

    def list(self) -> list[dict]:
        with self._lock:
            return self._load()

    def add(self, text: str) -> dict:
        with self._lock:
            note = {"id": str(uuid.uuid4()), "text": text, "at": datetime.now(timezone.utc).isoformat()}
            following = self._file.with_suffix(".next")
            following.write_text(json.dumps([*self._load(), note], ensure_ascii=False), "utf-8")
            os.replace(following, self._file)
            return note
