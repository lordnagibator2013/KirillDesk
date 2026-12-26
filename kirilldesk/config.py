"""Конфигурация KirillDesk и определение локальных сетевых адресов."""

from __future__ import annotations

import json
import secrets
import socket
from dataclasses import dataclass, asdict
from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent.parent
DEFAULT_CONFIG_PATH = BASE_DIR / "config.json"


@dataclass
class Config:
    host: str = "0.0.0.0"
    port: int = 8787
    inbox_dir: str = "inbox"
    data_dir: str = "data"
    auth_enabled: bool = True
    token: str = ""
    device_name: str = ""
    max_notes: int = 200

    def resolved_inbox(self) -> Path:
        p = Path(self.inbox_dir)
        return p if p.is_absolute() else (BASE_DIR / p)

    def resolved_data(self) -> Path:
        p = Path(self.data_dir)
        return p if p.is_absolute() else (BASE_DIR / p)


def generate_token(length: int = 6) -> str:
    """Короткий удобный код доступа (без похожих символов вроде 0/O и 1/I)."""
    alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
    return "".join(secrets.choice(alphabet) for _ in range(length))


def load_config(path: Path = DEFAULT_CONFIG_PATH) -> Config:
    cfg = Config()
    if path.exists():
        try:
            raw = json.loads(path.read_text(encoding="utf-8"))
            for key in asdict(cfg).keys():
                if key in raw:
                    setattr(cfg, key, raw[key])
        except Exception:
            pass

    changed = False
    if not cfg.token:
        cfg.token = generate_token()
        changed = True
    if not cfg.device_name:
        try:
            cfg.device_name = socket.gethostname() or "ПК"
        except Exception:
            cfg.device_name = "ПК"
        changed = True

    cfg.resolved_inbox().mkdir(parents=True, exist_ok=True)
    cfg.resolved_data().mkdir(parents=True, exist_ok=True)

    if changed or not path.exists():
        save_config(cfg, path)
    return cfg


def save_config(cfg: Config, path: Path = DEFAULT_CONFIG_PATH) -> None:
    path.write_text(
        json.dumps(asdict(cfg), ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )


def get_lan_ips() -> list[str]:
    """Возвращает список локальных IPv4-адресов с приоритетом активного LAN/Wi-Fi."""
    ips: list[str] = []

    # 1. Основной исходящий интерфейс (обычно Wi-Fi / Ethernet роутера)
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.connect(("8.8.8.8", 80))
            primary = s.getsockname()[0]
            if primary and not primary.startswith("127."):
                ips.append(primary)
    except OSError:
        pass

    # 2. Остальные локальные адреса (на случай смены сети, точки доступа или VPN)
    try:
        hostname = socket.gethostname()
        for addr in socket.gethostbyname_ex(hostname)[2]:
            if addr and not addr.startswith("127.") and addr not in ips:
                ips.append(addr)
    except OSError:
        pass

    # Поднимаем частные домашние сети 192.168.x.x и 10.x.x.x выше виртуальных адаптеров
    order = {ip: idx for idx, ip in enumerate(ips)}

    def score(ip: str) -> tuple[int, int]:
        idx = order[ip]
        if idx == 0:
            return (0, idx)
        if ip.startswith("192.168."):
            return (1, idx)
        if ip.startswith("10."):
            return (2, idx)
        if ip.startswith("172."):
            return (3, idx)
        return (4, idx)

    ips.sort(key=score)
    return ips or ["127.0.0.1"]
