"""Автотесты для KirillDesk: QR-код, хранилище, потоковая загрузка, Range-запросы, заметки и модули."""

from __future__ import annotations

import json
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from pathlib import Path
from urllib.parse import quote

from kirilldesk.config import Config
from kirilldesk.events import EventBus
from kirilldesk.qr import _format_bits, make_qr_matrix, render_ascii, render_svg
from kirilldesk.server import KirillDeskServer, _parse_user_agent
from kirilldesk.storage import sanitize_filename


class TestQR(unittest.TestCase):
    def test_format_bits_matches_iso18004(self) -> None:
        # Стандарт ISO/IEC 18004 для Level L (01):
        # mask 0 -> 0x77C4 (111011111000100), mask 1 -> 0x72F3 (111001011110011)
        self.assertEqual(_format_bits(0), 0x77C4)
        self.assertEqual(_format_bits(1), 0x72F3)

    def test_qr_versions_and_svg(self) -> None:
        url = "http://192.168.3.13:8787/?t=K7P9M2"
        m = make_qr_matrix(url)
        self.assertEqual(len(m), 29)  # Version 3 (34 bytes fits V3-L up to 53 bytes)
        self.assertEqual(len(m[0]), 29)
        # Проверка верхнего левого поискового узора 7x7
        self.assertEqual(m[0][:7], [1, 1, 1, 1, 1, 1, 1])
        self.assertEqual(m[1][:7], [1, 0, 0, 0, 0, 0, 1])
        self.assertEqual(m[2][:7], [1, 0, 1, 1, 1, 0, 1])

        svg = render_svg(url)
        self.assertIn("<svg", svg)
        self.assertIn("</svg>", svg)

        ascii_qr = render_ascii(url)
        self.assertTrue(len(ascii_qr.splitlines()) >= 15)


class TestSanitize(unittest.TestCase):
    def test_sanitize_filename(self) -> None:
        self.assertEqual(sanitize_filename("../../evil:name?.jpg"), "evil_name_.jpg")
        self.assertEqual(sanitize_filename("Фото с отпуска.jpg"), "Фото с отпуска.jpg")
        self.assertEqual(sanitize_filename("CON.txt"), "_CON.txt")


class TestClientsAndDevices(unittest.TestCase):
    def test_refresh_same_client_id_does_not_flicker_count(self) -> None:
        bus = EventBus()
        c1 = bus.subscribe("cid_pc", "127.0.0.1", "Этот ПК", "Chrome", True)
        self.assertEqual(bus.client_count(), 1)
        # Имитация F5: тот же cid переподключается до закрытия старого сокета
        c2 = bus.subscribe("cid_pc", "127.0.0.1", "Этот ПК", "Chrome", True)
        self.assertEqual(bus.client_count(), 1)
        # Старый поток получает сигнал закрытия (None) и при unsubscribe не удаляет нового клиента
        self.assertIsNone(c1.queue.get_nowait())
        self.assertFalse(bus.unsubscribe(c1))
        self.assertEqual(bus.client_count(), 1)
        self.assertTrue(bus.unsubscribe(c2))
        self.assertEqual(bus.client_count(), 0)

    def test_kick_remote_keeps_localhost(self) -> None:
        bus = EventBus()
        bus.subscribe("pc1", "127.0.0.1", "Этот ПК", "Edge", True)
        phone = bus.subscribe("ph1", "192.168.3.42", "iPhone", "Safari", False)
        self.assertEqual(bus.client_count(), 2)
        kicked = bus.kick_remote_clients()
        self.assertEqual(kicked, 1)
        self.assertEqual(bus.client_count(), 1)
        self.assertIn("kicked", phone.queue.get_nowait() or "")

    def test_parse_user_agent(self) -> None:
        dev, br = _parse_user_agent(
            "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile Safari/604.1",
            False,
        )
        self.assertEqual((dev, br), ("iPhone", "Safari"))
        dev2, br2 = _parse_user_agent(
            "Mozilla/5.0 (Linux; Android 14; Pixel 8 Build/AP1A) AppleWebKit/537.36 Chrome/128.0.0.0 Mobile Safari/537.36",
            False,
        )
        self.assertEqual(dev2, "Android (Pixel 8)")
        self.assertEqual(br2, "Chrome")


class TestServerIntegration(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        root = Path(self.tmp.name)
        cfg = Config(
            host="127.0.0.1",
            port=0,
            inbox_dir=str(root / "inbox"),
            data_dir=str(root / "data"),
            auth_enabled=True,
            token="TEST42",
            device_name="TestPC",
        )
        self.server = KirillDeskServer(
            ("127.0.0.1", 0),
            cfg,
            root / "config.json",
            quiet=True,
            enable_idle_trim=False,
        )
        self.port = self.server.server_port
        self.base = f"http://127.0.0.1:{self.port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self) -> None:
        self.server.shutdown_event.set()
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=3)
        self.tmp.cleanup()

    def _req(self, path: str, method: str = "GET", data: bytes | None = None, headers: dict[str, str] | None = None):
        req = urllib.request.Request(self.base + path, data=data, method=method, headers=headers or {})
        return urllib.request.urlopen(req, timeout=5)

    def test_status_and_qr(self) -> None:
        with self._req("/api/status") as r:
            self.assertEqual(r.status, 200)
            info = json.loads(r.read().decode("utf-8"))
            self.assertTrue(info["authenticated"])
            self.assertTrue(info["is_localhost"])
            self.assertEqual(info["token"], "TEST42")
            self.assertTrue(len(info["modules"]) >= 1)

        with self._req("/api/qr.svg?ip=192.168.1.50") as r:
            self.assertEqual(r.status, 200)
            self.assertIn(b"<svg", r.read())

    def test_streaming_upload_range_download_and_delete(self) -> None:
        payload = b"0123456789ABCDEF" * 4096  # 64 KB
        fname = "Тестовый файл.bin"
        with self._req(
            "/api/files/upload",
            method="POST",
            data=payload,
            headers={
                "X-Filename": quote(fname),
                "X-Device": quote("iPhone"),
                "Content-Type": "application/octet-stream",
            },
        ) as r:
            self.assertEqual(r.status, 201)
            meta = json.loads(r.read().decode("utf-8"))["file"]
            self.assertEqual(meta["name"], fname)
            self.assertEqual(meta["size"], len(payload))
            self.assertEqual(meta["sender"], "iPhone")

        # Список файлов
        with self._req("/api/files") as r:
            files = json.loads(r.read().decode("utf-8"))["files"]
            self.assertEqual(len(files), 1)
            self.assertEqual(files[0]["name"], fname)

        # Полное скачивание
        with self._req(f"/api/files/{quote(fname)}?download=1") as r:
            self.assertEqual(r.status, 200)
            self.assertIn("attachment;", r.headers.get("Content-Disposition", ""))
            self.assertEqual(r.read(), payload)

        # Range-запрос (206 Partial Content для видео/аудио на телефоне)
        with self._req(f"/api/files/{quote(fname)}", headers={"Range": "bytes=10-19"}) as r:
            self.assertEqual(r.status, 206)
            self.assertEqual(r.headers.get("Content-Range"), f"bytes 10-19/{len(payload)}")
            self.assertEqual(r.read(), payload[10:20])

        # Удаление
        with self._req(f"/api/files/{quote(fname)}", method="DELETE") as r:
            self.assertEqual(r.status, 200)

        with self._req("/api/files") as r:
            self.assertEqual(json.loads(r.read().decode("utf-8"))["files"], [])

    def test_notes_and_modules(self) -> None:
        body = json.dumps({"text": "https://example.com привет", "sender": "Android"}).encode("utf-8")
        with self._req("/api/notes", method="POST", data=body, headers={"Content-Type": "application/json"}) as r:
            self.assertEqual(r.status, 201)
            note = json.loads(r.read().decode("utf-8"))["note"]
            note_id = note["id"]

        with self._req(f"/api/notes/{note_id}/pin", method="POST", data=b"{}") as r:
            self.assertEqual(r.status, 200)
            self.assertTrue(json.loads(r.read().decode("utf-8"))["note"]["pinned"])

        with self._req(f"/api/notes/{note_id}", method="DELETE") as r:
            self.assertEqual(r.status, 200)

        # Проверка встроенных модулей (диск + спящий режим памяти)
        with self._req("/api/modules/pc_tools/disk_info", method="POST", data=b"{}") as r:
            self.assertEqual(r.status, 200)
            res = json.loads(r.read().decode("utf-8"))
            self.assertIn("Свободно", res["message"])

        with self._req("/api/modules/pc_tools/memory_sleep", method="POST", data=b"{}") as r:
            self.assertEqual(r.status, 200)
            res = json.loads(r.read().decode("utf-8"))
            self.assertIn("ОЗУ", res["message"])


if __name__ == "__main__":
    unittest.main()
