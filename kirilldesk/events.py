"""Потокобезопасная шина событий (SSE) с учётом уникальных подключённых устройств."""

from __future__ import annotations

import json
import queue
import threading
import time
from dataclasses import dataclass, field
from typing import Any


@dataclass
class ClientConnection:
    client_id: str
    ip: str
    device: str
    browser: str
    is_localhost: bool
    connected_at: float = field(default_factory=time.time)
    queue: queue.Queue[str | None] = field(default_factory=lambda: queue.Queue(maxsize=64))

    def to_public_dict(self) -> dict[str, Any]:
        return {
            "id": self.client_id,
            "ip": self.ip,
            "device": self.device,
            "browser": self.browser,
            "is_localhost": self.is_localhost,
            "connected_at": self.connected_at,
        }


class EventBus:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._clients: dict[str, ClientConnection] = {}

    def subscribe(
        self,
        client_id: str,
        ip: str,
        device: str,
        browser: str,
        is_localhost: bool,
    ) -> ClientConnection:
        conn = ClientConnection(
            client_id=client_id,
            ip=ip,
            device=device,
            browser=browser,
            is_localhost=is_localhost,
        )
        old: ClientConnection | None = None
        with self._lock:
            old = self._clients.get(client_id)
            self._clients[client_id] = conn

        # Если тот же клиент обновил страницу (F5), сразу закрываем его старый SSE-поток
        # без ложного скачка «1 онлайн -> 2 онлайн -> 1 онлайн».
        if old is not None:
            try:
                old.queue.put_nowait(None)
            except queue.Full:
                pass
        return conn

    def unsubscribe(self, conn: ClientConnection) -> bool:
        """Удаляет соединение, только если оно всё ещё актуально для этого client_id."""
        with self._lock:
            if self._clients.get(conn.client_id) is conn:
                del self._clients[conn.client_id]
                return True
        return False

    def client_count(self) -> int:
        with self._lock:
            return len(self._clients)

    def list_clients(self) -> list[dict[str, Any]]:
        with self._lock:
            items = [c.to_public_dict() for c in self._clients.values()]
        items.sort(key=lambda x: (not x["is_localhost"], x["connected_at"]))
        return items

    def publish(self, event_type: str, payload: dict[str, Any] | None = None) -> None:
        message = f"event: {event_type}\ndata: {json.dumps(payload or {}, ensure_ascii=False)}\n\n"
        with self._lock:
            dead_ids: list[str] = []
            for cid, conn in self._clients.items():
                try:
                    conn.queue.put_nowait(message)
                except queue.Full:
                    dead_ids.append(cid)
            for cid in dead_ids:
                del self._clients[cid]

    def broadcast_clients(self) -> None:
        clients = self.list_clients()
        self.publish("clients", {"count": len(clients), "clients": clients})

    def kick_remote_clients(self) -> int:
        """Отключает все не-локальные устройства (телефоны/другие ПК в сети)."""
        kicked_msg = 'event: kicked\ndata: {"reason":"Доступ сброшен с ПК"}\n\n'
        kicked: list[ClientConnection] = []
        with self._lock:
            for cid in list(self._clients.keys()):
                conn = self._clients[cid]
                if not conn.is_localhost:
                    kicked.append(self._clients.pop(cid))

        for conn in kicked:
            try:
                conn.queue.put_nowait(kicked_msg)
            except queue.Full:
                pass
            try:
                conn.queue.put_nowait(None)
            except queue.Full:
                pass

        self.broadcast_clients()
        return len(kicked)
