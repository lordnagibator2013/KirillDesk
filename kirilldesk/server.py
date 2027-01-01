"""HTTP-сервер KirillDesk: потоковая загрузка файлов, Range-стриминг, SSE-синхронизация, спящий режим ОЗУ и REST API."""

from __future__ import annotations

import json
import os
import queue
import re
import secrets
import subprocess
import sys
import threading
import time
from http import HTTPStatus
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, quote, unquote, urlparse

from . import __version__
from .autostart import get_working_set_mb, is_autostart_enabled, trim_process_memory
from .config import Config, DEFAULT_CONFIG_PATH, generate_token, get_lan_ips, save_config
from .events import EventBus
from .modules import ModuleRegistry, register_builtin_modules
from .qr import render_svg
from .storage import Storage

WEB_DIR = Path(__file__).resolve().parent / "web"
CHUNK_SIZE = 256 * 1024  # 256 КБ — быстро и экономично по памяти даже для видео на гигабайты
_RANGE_RE = re.compile(r"bytes=(\d*)-(\d*)")
_ANDROID_MODEL_RE = re.compile(r"Android\s+[\d.]+;\s*([^;)]+?)(?:\s+Build/|\))", re.IGNORECASE)


def _parse_user_agent(ua: str, is_localhost: bool) -> tuple[str, str]:
    """Извлекает понятное имя устройства и браузера из User-Agent."""
    ua = ua or ""
    # Браузер
    if "YaBrowser" in ua:
        browser = "Яндекс.Браузер"
    elif "Edg/" in ua or "EdgA/" in ua or "EdgiOS/" in ua:
        browser = "Edge"
    elif "OPR/" in ua or "Opera" in ua:
        browser = "Opera"
    elif "Firefox/" in ua or "FxiOS/" in ua:
        browser = "Firefox"
    elif "Chrome/" in ua or "CriOS/" in ua:
        browser = "Chrome"
    elif "Safari/" in ua:
        browser = "Safari"
    else:
        browser = "Браузер"

    # Устройство
    if is_localhost:
        return "Этот ПК", browser
    if "iPhone" in ua:
        return "iPhone", browser
    if "iPad" in ua:
        return "iPad", browser
    m = _ANDROID_MODEL_RE.search(ua)
    if m:
        model = m.group(1).strip()
        if model and model.upper() != "K":
            return f"Android ({model[:28]})", browser
        return "Android", browser
    if "Android" in ua:
        return "Android", browser
    if "Windows" in ua:
        return "ПК (Windows)", browser
    if "Macintosh" in ua:
        return "Mac", browser
    if "Linux" in ua:
        return "Linux", browser
    return "Устройство", browser

_ICON_SVG = (
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">'
    '<rect width="64" height="64" rx="16" fill="#4f46e5"/>'
    '<path d="M22 36l10-12 10 12M32 24v22" stroke="#fff" stroke-width="4.5" stroke-linecap="round" stroke-linejoin="round" fill="none"/>'
    '<path d="M18 48h28" stroke="#a5b4fc" stroke-width="4" stroke-linecap="round"/>'
    '</svg>'
)


class KirillDeskServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(
        self,
        server_address: tuple[str, int],
        config: Config,
        config_path: Path = DEFAULT_CONFIG_PATH,
        quiet: bool = False,
        idle_trim_seconds: float = 30.0,
        enable_idle_trim: bool = True,
    ) -> None:
        self.config = config
        self.config_path = config_path
        self.quiet = quiet
        self.idle_trim_seconds = idle_trim_seconds
        self.storage = Storage(config.resolved_inbox(), config.resolved_data(), max_notes=config.max_notes)
        self.events = EventBus()
        self.modules = ModuleRegistry()
        self.shutdown_event = threading.Event()
        self._activity_lock = threading.Lock()
        self._active_requests = 0
        self._last_activity = time.monotonic()
        self._trimmed = False

        register_builtin_modules(self.modules, config.resolved_inbox(), on_shutdown=self.request_shutdown)
        super().__init__(server_address, KirillDeskHandler)

        if enable_idle_trim:
            self._trim_thread = threading.Thread(target=self._idle_trim_loop, daemon=True)
            self._trim_thread.start()

    def request_shutdown(self) -> None:
        self.events.publish("host_stopped", {"reason": "Хост остановлен с ПК"})
        self.shutdown_event.set()
        threading.Thread(target=self.shutdown, daemon=True).start()

    def mark_request_start(self) -> None:
        with self._activity_lock:
            self._active_requests += 1
            self._last_activity = time.monotonic()
            self._trimmed = False

    def mark_request_end(self) -> None:
        with self._activity_lock:
            self._active_requests = max(0, self._active_requests - 1)
            self._last_activity = time.monotonic()
            self._trimmed = False

    def _idle_trim_loop(self) -> None:
        # Первое усыпление памяти через ~5 секунд после тихого старта
        if self.shutdown_event.wait(5.0):
            return
        with self._activity_lock:
            if self._active_requests == 0 and (time.monotonic() - self._last_activity) >= 4.0:
                trim_process_memory()
                self._trimmed = True

        while not self.shutdown_event.wait(15.0):
            should_trim = False
            with self._activity_lock:
                idle_for = time.monotonic() - self._last_activity
                if self._active_requests == 0 and not self._trimmed and idle_for >= self.idle_trim_seconds:
                    should_trim = True
                    self._trimmed = True
            if should_trim:
                trim_process_memory()

    def build_pair_url(self, ip: str | None = None) -> str:
        host_ip = ip or get_lan_ips()[0]
        base = f"http://{host_ip}:{self.server_port}/"
        if self.config.auth_enabled and self.config.token:
            return f"{base}?t={quote(self.config.token)}"
        return base


class KirillDeskHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server: KirillDeskServer

    def log_message(self, format: str, *args: Any) -> None:
        if self.server.quiet or sys.stderr is None:
            return
        if args and isinstance(args[0], str):
            req = args[0]
            if any(req.startswith(p) for p in ("GET /api/events", "GET /styles.css", "GET /app.js", "GET /icon.svg")):
                return
        try:
            sys.stderr.write(f"[{self.client_address[0]}] {format % args}\n")
        except Exception:
            pass

    # --- Helpers ---
    def _is_localhost(self) -> bool:
        ip = self.client_address[0]
        return ip in ("127.0.0.1", "::1", "::ffff:127.0.0.1")

    def _get_cookie_token(self) -> str:
        raw = self.headers.get("Cookie", "")
        if not raw:
            return ""
        c = SimpleCookie()
        try:
            c.load(raw)
        except Exception:
            return ""
        m = c.get("kd_token")
        return m.value if m else ""

    def _token_matches(self, candidate: str) -> bool:
        expected = self.server.config.token
        if not expected or not candidate:
            return False
        return secrets.compare_digest(candidate.strip().upper(), expected.strip().upper())

    def _is_authorized(self, query: dict[str, list[str]]) -> bool:
        if self._is_localhost() or not self.server.config.auth_enabled:
            return True
        for candidate in (
            self._get_cookie_token(),
            self.headers.get("X-Token", ""),
            (query.get("t") or [""])[0],
        ):
            if self._token_matches(candidate):
                return True
        return False

    def _send_json(self, status: int, data: Any, extra_headers: dict[str, str] | None = None) -> None:
        body = json.dumps(data, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        if extra_headers:
            for k, v in extra_headers.items():
                self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)

    def _send_bytes(self, status: int, body: bytes, content_type: str, cache: str = "no-cache") -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", cache)
        self.end_headers()
        self.wfile.write(body)

    def _read_json_body(self, max_bytes: int = 1024 * 1024) -> dict[str, Any]:
        length = int(self.headers.get("Content-Length", "0") or "0")
        if length <= 0 or length > max_bytes:
            return {}
        raw = self.rfile.read(length)
        try:
            obj = json.loads(raw.decode("utf-8"))
            return obj if isinstance(obj, dict) else {}
        except Exception:
            return {}

    def _cookie_header(self, token: str) -> str:
        return f"kd_token={token}; Path=/; HttpOnly; SameSite=Lax; Max-Age=2592000"

    # --- Routing ---
    def do_GET(self) -> None:
        is_sse = urlparse(self.path).path == "/api/events"
        if not is_sse:
            self.server.mark_request_start()
        try:
            self._handle_get()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            pass
        finally:
            if not is_sse:
                self.server.mark_request_end()

    def do_POST(self) -> None:
        self.server.mark_request_start()
        try:
            self._handle_post()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            pass
        finally:
            self.server.mark_request_end()

    def do_DELETE(self) -> None:
        self.server.mark_request_start()
        try:
            self._handle_delete()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            pass
        finally:
            self.server.mark_request_end()

    def _handle_get(self) -> None:
        parsed = urlparse(self.path)
        path = parsed.path
        query = parse_qs(parsed.query)

        # Быстрая привязка по QR-коду: /?t=TOKEN -> сохраняем cookie и редиректим на чистый /
        if path == "/" and "t" in query and query["t"]:
            token = query["t"][0]
            if self._token_matches(token):
                self.send_response(HTTPStatus.FOUND)
                self.send_header("Set-Cookie", self._cookie_header(self.server.config.token))
                self.send_header("Location", "/")
                self.send_header("Content-Length", "0")
                self.end_headers()
                return

        if path == "/":
            self._serve_static("index.html", "text/html; charset=utf-8")
            return
        if path == "/styles.css":
            self._serve_static("styles.css", "text/css; charset=utf-8")
            return
        if path == "/app.js":
            self._serve_static("app.js", "application/javascript; charset=utf-8")
            return
        if path == "/icon.svg":
            self._send_bytes(200, _ICON_SVG.encode("utf-8"), "image/svg+xml", cache="public, max-age=86400")
            return
        if path == "/manifest.json":
            manifest = {
                "name": "KirillDesk",
                "short_name": "KirillDesk",
                "start_url": "/",
                "display": "standalone",
                "background_color": "#0b1020",
                "theme_color": "#4f46e5",
                "icons": [{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}],
            }
            self._send_json(200, manifest)
            return

        if path == "/api/status":
            authed = self._is_authorized(query)
            is_local = self._is_localhost()
            payload: dict[str, Any] = {
                "authenticated": authed,
                "auth_enabled": self.server.config.auth_enabled,
                "is_localhost": is_local,
                "device_name": self.server.config.device_name,
                "version": __version__,
            }
            if authed:
                ips = get_lan_ips()
                clients = self.server.events.list_clients()
                payload.update({
                    "port": self.server.server_port,
                    "ips": ips,
                    "clients": len(clients),
                    "connected_devices": clients,
                    "modules": self.server.modules.describe(is_local),
                })
            if is_local:
                payload["token"] = self.server.config.token
                payload["inbox_dir"] = str(self.server.config.resolved_inbox())
                payload["autostart"] = is_autostart_enabled()
                payload["ram_mb"] = get_working_set_mb()
            self._send_json(200, payload)
            return

        if not self._is_authorized(query):
            self._send_json(401, {"error": "Требуется код доступа"})
            return

        if path == "/api/qr.svg":
            if not self._is_localhost():
                self._send_json(403, {"error": "QR-код доступен только на ПК"})
                return
            ip = (query.get("ip") or [get_lan_ips()[0]])[0]
            svg = render_svg(self.server.build_pair_url(ip))
            self._send_bytes(200, svg.encode("utf-8"), "image/svg+xml; charset=utf-8", cache="no-store")
            return

        if path == "/api/files":
            self._send_json(200, {"files": self.server.storage.list_files()})
            return

        if path.startswith("/api/files/"):
            filename = unquote(path[len("/api/files/"):])
            force_download = (query.get("download") or ["0"])[0] == "1"
            self._serve_inbox_file(filename, force_download)
            return

        if path == "/api/notes":
            self._send_json(200, {"notes": self.server.storage.list_notes()})
            return

        if path == "/api/events":
            self._handle_sse(query)
            return

        self._send_json(404, {"error": "Маршрут не найден"})

    def _handle_post(self) -> None:
        parsed = urlparse(self.path)
        path = parsed.path
        query = parse_qs(parsed.query)

        if path == "/api/auth":
            body = self._read_json_body()
            token = str(body.get("token", ""))
            if not self.server.config.auth_enabled or self._token_matches(token):
                self._send_json(
                    200,
                    {"ok": True},
                    extra_headers={"Set-Cookie": self._cookie_header(self.server.config.token)},
                )
            else:
                self._send_json(401, {"error": "Неверный код доступа"})
            return

        if not self._is_authorized(query):
            self._send_json(401, {"error": "Требуется код доступа"})
            return

        if path == "/api/files/upload":
            self._handle_upload()
            return

        if path.startswith("/api/files/") and path.endswith("/open"):
            if not self._is_localhost():
                self._send_json(403, {"error": "Открытие файлов доступно только на ПК"})
                return
            filename = unquote(path[len("/api/files/") : -len("/open")])
            target = self.server.storage.resolve_existing_file(filename)
            if not target:
                self._send_json(404, {"error": "Файл не найден"})
                return
            if sys.platform == "win32":
                os.startfile(str(target))  # type: ignore[attr-defined]
            elif sys.platform == "darwin":
                subprocess.Popen(["open", str(target)])
            else:
                subprocess.Popen(["xdg-open", str(target)])
            self._send_json(200, {"ok": True})
            return

        if path == "/api/notes":
            body = self._read_json_body()
            text = str(body.get("text", "")).strip()
            if not text:
                self._send_json(400, {"error": "Пустая заметка"})
                return
            sender = str(body.get("sender", "")).strip() or ("ПК" if self._is_localhost() else "Телефон")
            note = self.server.storage.add_note(text, sender=sender)
            self.server.events.publish("note_added", {"note": note})
            self._send_json(201, {"note": note})
            return

        if path.startswith("/api/notes/") and path.endswith("/pin"):
            note_id = path[len("/api/notes/") : -len("/pin")]
            note = self.server.storage.toggle_pin_note(note_id)
            if not note:
                self._send_json(404, {"error": "Заметка не найдена"})
                return
            self.server.events.publish("notes_changed", {})
            self._send_json(200, {"note": note})
            return

        if path == "/api/clients/kick":
            if not self._is_localhost():
                self._send_json(403, {"error": "Сброс подключений доступен только на ПК"})
                return
            cfg = self.server.config
            cfg.auth_enabled = True
            cfg.token = generate_token()
            save_config(cfg, self.server.config_path)
            kicked = self.server.events.kick_remote_clients()
            self._send_json(200, {
                "ok": True,
                "kicked": kicked,
                "token": cfg.token,
                "auth_enabled": cfg.auth_enabled,
                "connected_devices": self.server.events.list_clients(),
            })
            return

        if path == "/api/settings":
            if not self._is_localhost():
                self._send_json(403, {"error": "Настройки доступны только на ПК"})
                return
            body = self._read_json_body()
            cfg = self.server.config
            if "auth_enabled" in body:
                cfg.auth_enabled = bool(body["auth_enabled"])
            if body.get("regenerate_token"):
                cfg.token = generate_token()
            save_config(cfg, self.server.config_path)
            self._send_json(200, {"auth_enabled": cfg.auth_enabled, "token": cfg.token})
            return

        if path.startswith("/api/modules/"):
            parts = path[len("/api/modules/"):].strip("/").split("/")
            if len(parts) == 2:
                body = self._read_json_body()
                code, res = self.server.modules.run_action(parts[0], parts[1], body, self._is_localhost())
                self._send_json(code, res)
                return

        self._send_json(404, {"error": "Маршрут не найден"})

    def _handle_delete(self) -> None:
        parsed = urlparse(self.path)
        path = parsed.path
        query = parse_qs(parsed.query)

        if not self._is_authorized(query):
            self._send_json(401, {"error": "Требуется код доступа"})
            return

        if path.startswith("/api/files/"):
            filename = unquote(path[len("/api/files/"):])
            if self.server.storage.delete_file(filename):
                self.server.events.publish("file_deleted", {"name": filename})
                self._send_json(200, {"ok": True})
            else:
                self._send_json(404, {"error": "Файл не найден"})
            return

        if path.startswith("/api/notes/"):
            note_id = path[len("/api/notes/"):]
            if self.server.storage.delete_note(note_id):
                self.server.events.publish("notes_changed", {})
                self._send_json(200, {"ok": True})
            else:
                self._send_json(404, {"error": "Заметка не найдена"})
            return

        self._send_json(404, {"error": "Маршрут не найден"})

    # --- File streaming & SSE ---
    def _serve_static(self, filename: str, content_type: str) -> None:
        file_path = WEB_DIR / filename
        if not file_path.is_file():
            self._send_json(404, {"error": f"Файл {filename} не найден"})
            return
        self._send_bytes(200, file_path.read_bytes(), content_type, cache="no-cache")

    def _handle_upload(self) -> None:
        raw_name = unquote(self.headers.get("X-Filename", "file.bin"))
        sender = unquote(self.headers.get("X-Device", "ПК" if self._is_localhost() else "Телефон"))
        content_len_str = self.headers.get("Content-Length")
        if content_len_str is None:
            self._send_json(411, {"error": "Отсутствует заголовок Content-Length"})
            return
        total = int(content_len_str)
        if total < 0:
            self._send_json(400, {"error": "Некорректный размер файла"})
            return

        filename, part_path, final_path = self.server.storage.reserve_upload_path(raw_name)
        remaining = total
        try:
            with part_path.open("wb") as out:
                while remaining > 0:
                    chunk = self.rfile.read(min(CHUNK_SIZE, remaining))
                    if not chunk:
                        raise ConnectionResetError("Передача прервана клиентом")
                    out.write(chunk)
                    remaining -= len(chunk)
            entry = self.server.storage.finalize_upload(filename, part_path, final_path, sender)
        except Exception as exc:
            part_path.unlink(missing_ok=True)
            if not isinstance(exc, (BrokenPipeError, ConnectionResetError, ConnectionAbortedError)):
                self._send_json(500, {"error": f"Ошибка сохранения: {exc}"})
            return

        self.server.events.publish("file_added", {"file": entry})
        self._send_json(201, {"file": entry})

    def _serve_inbox_file(self, filename: str, force_download: bool) -> None:
        target = self.server.storage.resolve_existing_file(filename)
        if not target:
            self._send_json(404, {"error": "Файл не найден"})
            return

        st = target.stat()
        file_size = st.st_size
        from .storage import guess_kind
        _, mime = guess_kind(target.name)

        start = 0
        end = file_size - 1
        status = 200
        range_header = self.headers.get("Range")
        if range_header and file_size > 0:
            m = _RANGE_RE.match(range_header.strip())
            if m:
                s_str, e_str = m.groups()
                if s_str:
                    start = int(s_str)
                    end = int(e_str) if e_str else file_size - 1
                elif e_str:
                    suffix_len = int(e_str)
                    start = max(0, file_size - suffix_len)
                    end = file_size - 1
                if start >= file_size or end < start:
                    self.send_response(416)
                    self.send_header("Content-Range", f"bytes */{file_size}")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                end = min(end, file_size - 1)
                status = 206

        length = (end - start + 1) if file_size > 0 else 0
        self.send_response(status)
        self.send_header("Content-Type", mime)
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Content-Length", str(length))
        self.send_header("Cache-Control", "no-cache")
        if status == 206:
            self.send_header("Content-Range", f"bytes {start}-{end}/{file_size}")
        if force_download:
            encoded = quote(target.name)
            self.send_header("Content-Disposition", f"attachment; filename*=UTF-8''{encoded}")
        self.end_headers()

        if length == 0:
            return
        with target.open("rb") as f:
            f.seek(start)
            left = length
            while left > 0:
                buf = f.read(min(CHUNK_SIZE, left))
                if not buf:
                    break
                self.wfile.write(buf)
                left -= len(buf)

    def _handle_sse(self, query: dict[str, list[str]]) -> None:
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream; charset=utf-8")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "keep-alive")
        self.send_header("X-Accel-Buffering", "no")
        self.end_headers()

        is_local = self._is_localhost()
        ua_device, browser = _parse_user_agent(self.headers.get("User-Agent", ""), is_local)
        raw_device = ((query.get("device") or [""])[0]).strip()[:40]
        device_name = raw_device if raw_device else ua_device
        raw_cid = ((query.get("cid") or [""])[0]).strip()[:48]
        client_id = raw_cid if raw_cid else f"{self.client_address[0]}:{secrets.token_hex(4)}"

        conn = self.server.events.subscribe(
            client_id=client_id,
            ip=self.client_address[0],
            device=device_name,
            browser=browser,
            is_localhost=is_local,
        )
        self.server.events.broadcast_clients()
        try:
            init_payload = json.dumps(
                {"count": self.server.events.client_count(), "clients": self.server.events.list_clients()},
                ensure_ascii=False,
            )
            self.wfile.write(f"event: connected\ndata: {init_payload}\n\n".encode("utf-8"))
            self.wfile.flush()
            while not self.server.shutdown_event.is_set():
                try:
                    msg = conn.queue.get(timeout=25.0)
                    if msg is None:
                        break
                    self.wfile.write(msg.encode("utf-8"))
                    self.wfile.flush()
                except queue.Empty:
                    self.wfile.write(b": ping\n\n")
                    self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError, OSError):
            pass
        finally:
            if self.server.events.unsubscribe(conn):
                self.server.events.broadcast_clients()
