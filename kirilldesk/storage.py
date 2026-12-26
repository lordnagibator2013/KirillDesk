"""Хранилище файлов (папка inbox) и заметок/буфера обмена."""

from __future__ import annotations

import json
import mimetypes
import re
import secrets
import threading
import time
from pathlib import Path
from typing import Any

_ILLEGAL_CHARS = re.compile(r'[<>:"/\\|?*\x00-\x1f]+')
_RESERVED_WIN = {
    "CON", "PRN", "AUX", "NUL",
    *(f"COM{i}" for i in range(1, 10)),
    *(f"LPT{i}" for i in range(1, 10)),
}

# Дополнительные MIME-типы для популярных мобильных форматов
mimetypes.add_type("image/webp", ".webp")
mimetypes.add_type("image/heic", ".heic")
mimetypes.add_type("video/mp4", ".mp4")
mimetypes.add_type("video/quicktime", ".mov")
mimetypes.add_type("video/webm", ".webm")
mimetypes.add_type("audio/mp4", ".m4a")


def sanitize_filename(name: str) -> str:
    """Очищает имя файла от опасных путей и запрещённых символов Windows."""
    clean = Path(name.replace("\\", "/")).name.strip()
    clean = _ILLEGAL_CHARS.sub("_", clean).strip(" .")
    if not clean:
        clean = f"file_{int(time.time())}"
    stem = Path(clean).stem
    suffix = Path(clean).suffix
    if stem.upper() in _RESERVED_WIN:
        stem = f"_{stem}"
    if len(stem) > 140:
        stem = stem[:140]
    return f"{stem}{suffix}"


def guess_kind(filename: str) -> tuple[str, str]:
    mime, _ = mimetypes.guess_type(filename)
    mime = mime or "application/octet-stream"
    if mime.startswith("image/"):
        return "image", mime
    if mime.startswith("video/"):
        return "video", mime
    if mime.startswith("audio/"):
        return "audio", mime
    if mime.startswith("text/") or Path(filename).suffix.lower() in {".json", ".md", ".py", ".js", ".ts", ".log", ".csv"}:
        return "text", mime
    if Path(filename).suffix.lower() in {".zip", ".rar", ".7z", ".tar", ".gz"}:
        return "archive", mime
    if mime == "application/pdf":
        return "pdf", mime
    return "file", mime


class Storage:
    def __init__(self, inbox_dir: Path, data_dir: Path, max_notes: int = 200) -> None:
        self.inbox_dir = inbox_dir
        self.data_dir = data_dir
        self.max_notes = max_notes
        self.inbox_dir.mkdir(parents=True, exist_ok=True)
        self.data_dir.mkdir(parents=True, exist_ok=True)

        self._lock = threading.Lock()
        self._meta_path = self.data_dir / "files_meta.json"
        self._notes_path = self.data_dir / "notes.json"
        self._meta: dict[str, dict[str, Any]] = self._load_json(self._meta_path, {})
        self._notes: list[dict[str, Any]] = self._load_json(self._notes_path, [])

    @staticmethod
    def _load_json(path: Path, default: Any) -> Any:
        if path.exists():
            try:
                return json.loads(path.read_text(encoding="utf-8"))
            except Exception:
                return default
        return default

    def _save_meta(self) -> None:
        self._meta_path.write_text(
            json.dumps(self._meta, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )

    def _save_notes(self) -> None:
        self._notes_path.write_text(
            json.dumps(self._notes, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )

    def reserve_upload_path(self, raw_filename: str) -> tuple[str, Path, Path]:
        """Подбирает уникальное безопасное имя и путь для временного .part-файла."""
        safe = sanitize_filename(raw_filename)
        stem = Path(safe).stem
        suffix = Path(safe).suffix

        with self._lock:
            candidate = safe
            counter = 2
            while (self.inbox_dir / candidate).exists() or (self.inbox_dir / f".{candidate}.part").exists():
                candidate = f"{stem} ({counter}){suffix}"
                counter += 1
            final_path = self.inbox_dir / candidate
            part_path = self.inbox_dir / f".{candidate}.part"
            part_path.touch()
            return candidate, part_path, final_path

    def finalize_upload(self, filename: str, part_path: Path, final_path: Path, sender: str) -> dict[str, Any]:
        part_path.replace(final_path)
        st = final_path.stat()
        kind, mime = guess_kind(filename)
        entry = {
            "name": filename,
            "size": st.st_size,
            "mtime": st.st_mtime,
            "kind": kind,
            "mime": mime,
            "sender": sender or "Устройство",
        }
        with self._lock:
            self._meta[filename] = {"sender": entry["sender"], "uploaded_at": time.time()}
            self._save_meta()
        return entry

    def resolve_existing_file(self, filename: str) -> Path | None:
        """Безопасно проверяет, что запрошенный файл лежит строго внутри inbox_dir."""
        if not filename or "/" in filename or "\\" in filename or filename.startswith("."):
            return None
        target = (self.inbox_dir / filename).resolve()
        try:
            target.relative_to(self.inbox_dir.resolve())
        except ValueError:
            return None
        if not target.is_file():
            return None
        return target

    def list_files(self) -> list[dict[str, Any]]:
        items: list[dict[str, Any]] = []
        with self._lock:
            meta_copy = dict(self._meta)

        for p in self.inbox_dir.iterdir():
            if not p.is_file() or p.name.startswith("."):
                continue
            try:
                st = p.stat()
            except OSError:
                continue
            kind, mime = guess_kind(p.name)
            info = meta_copy.get(p.name, {})
            items.append({
                "name": p.name,
                "size": st.st_size,
                "mtime": st.st_mtime,
                "kind": kind,
                "mime": mime,
                "sender": info.get("sender", "Папка ПК"),
            })
        items.sort(key=lambda x: x["mtime"], reverse=True)
        return items

    def delete_file(self, filename: str) -> bool:
        target = self.resolve_existing_file(filename)
        if not target:
            return False
        target.unlink(missing_ok=True)
        with self._lock:
            if filename in self._meta:
                del self._meta[filename]
                self._save_meta()
        return True

    # --- Notes / Shared Clipboard ---
    def list_notes(self) -> list[dict[str, Any]]:
        with self._lock:
            return list(self._notes)

    def add_note(self, text: str, sender: str = "Устройство") -> dict[str, Any]:
        clean = text.strip()
        note = {
            "id": secrets.token_hex(6),
            "text": clean,
            "sender": sender or "Устройство",
            "created_at": time.time(),
            "pinned": False,
        }
        with self._lock:
            self._notes.insert(0, note)
            if len(self._notes) > self.max_notes:
                pinned = [n for n in self._notes if n.get("pinned")]
                regular = [n for n in self._notes if not n.get("pinned")]
                self._notes = (pinned + regular)[: self.max_notes]
            self._save_notes()
        return note

    def toggle_pin_note(self, note_id: str) -> dict[str, Any] | None:
        with self._lock:
            for n in self._notes:
                if n["id"] == note_id:
                    n["pinned"] = not n.get("pinned", False)
                    self._notes.sort(key=lambda x: (not x.get("pinned", False), -x["created_at"]))
                    self._save_notes()
                    return dict(n)
        return None

    def delete_note(self, note_id: str) -> bool:
        with self._lock:
            before = len(self._notes)
            self._notes = [n for n in self._notes if n["id"] != note_id]
            if len(self._notes) != before:
                self._save_notes()
                return True
        return False
