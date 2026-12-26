"""Точка входа KirillDesk: запускает локальный сервер, управляет тихим фоном и автозапуском Windows."""

from __future__ import annotations

import argparse
import os
import sys
import threading
import webbrowser
from pathlib import Path

from kirilldesk import __version__
from kirilldesk.autostart import (
    get_pid_file,
    get_working_set_mb,
    install_autostart,
    is_autostart_enabled,
    read_running_pid,
    spawn_background,
    stop_background,
    uninstall_autostart,
)
from kirilldesk.config import DEFAULT_CONFIG_PATH, get_lan_ips, load_config, save_config
from kirilldesk.qr import render_ascii
from kirilldesk.server import KirillDeskServer


def _safe_print(text: str = "") -> None:
    if sys.stdout is None:
        return
    try:
        print(text)
    except Exception:
        pass


def main() -> None:
    if sys.platform == "win32":
        for stream in (sys.stdout, sys.stderr):
            if stream is not None:
                try:
                    stream.reconfigure(encoding="utf-8")  # type: ignore[attr-defined]
                except Exception:
                    pass

    parser = argparse.ArgumentParser(description="KirillDesk — быстрый обмен файлами и заметками между телефоном и ПК")
    parser.add_argument("--port", type=int, help="Порт сервера (по умолчанию из config.json, 8787)")
    parser.add_argument("--dir", type=str, help="Папка для приёма файлов (по умолчанию inbox/)")
    parser.add_argument("--no-browser", action="store_true", help="Не открывать браузер автоматически")
    parser.add_argument("--no-auth", action="store_true", help="Отключить код доступа в домашней сети")
    parser.add_argument("--quiet", action="store_true", help="Тихий режим без вывода в консоль (для pythonw)")
    parser.add_argument("--background", action="store_true", help="Запустить сервер тихо в фоне и выйти")
    parser.add_argument("--stop", action="store_true", help="Остановить фоновый сервер KirillDesk")
    parser.add_argument("--status", action="store_true", help="Показать статус, память и адрес сервера")
    parser.add_argument("--install-autostart", action="store_true", help="Добавить тихий автозапуск с Windows")
    parser.add_argument("--uninstall-autostart", action="store_true", help="Убрать автозапуск с Windows")
    args = parser.parse_args()

    cfg = load_config(DEFAULT_CONFIG_PATH)
    changed = False
    if args.port:
        cfg.port = args.port
        changed = True
    if args.dir:
        cfg.inbox_dir = str(Path(args.dir).resolve())
        changed = True
    if args.no_auth:
        cfg.auth_enabled = False
        changed = True
    if changed:
        save_config(cfg, DEFAULT_CONFIG_PATH)

    local_url = f"http://127.0.0.1:{cfg.port}/"

    if args.uninstall_autostart:
        removed = uninstall_autostart()
        _safe_print("Автозапуск удалён." if removed else "Автозапуск и так не был включён.")
        return

    if args.install_autostart:
        link = install_autostart()
        _safe_print(f"Тихий автозапуск включён: {link}")
        if not read_running_pid(cfg):
            pid = spawn_background()
            _safe_print(f"KirillDesk запущен в фоне (PID {pid}): {local_url}")
        return

    if args.stop:
        stopped = stop_background(cfg)
        _safe_print("KirillDesk остановлен." if stopped else "Фоновый KirillDesk не запущен.")
        return

    if args.status:
        pid = read_running_pid(cfg)
        ip = get_lan_ips()[0]
        _safe_print(f"KirillDesk v{__version__}")
        _safe_print(f"  Статус:     {'работает (PID ' + str(pid) + ')' if pid else 'не запущен'}")
        if pid:
            ram = get_working_set_mb(pid)
            if ram is not None:
                _safe_print(f"  ОЗУ (RAM):  {ram:.2f} МБ (Working Set)")
        _safe_print(f"  Автозапуск: {'включён' if is_autostart_enabled() else 'выключен'}")
        _safe_print(f"  ПК:         {local_url}")
        _safe_print(f"  Телефон:    http://{ip}:{cfg.port}/")
        return

    if args.background:
        existing = read_running_pid(cfg)
        if existing:
            _safe_print(f"KirillDesk уже работает в фоне (PID {existing}): {local_url}")
            return
        pid = spawn_background()
        _safe_print(f"KirillDesk запущен тихо в фоне (PID {pid}): {local_url}")
        return

    # Защита от двойного запуска: если сервер уже работает, просто открываем его в браузере
    existing = read_running_pid(cfg)
    if existing:
        if not args.quiet:
            _safe_print(f"KirillDesk уже запущен (PID {existing}): {local_url}")
        if not args.no_browser:
            webbrowser.open(local_url)
        return

    try:
        server = KirillDeskServer(
            (cfg.host, cfg.port),
            cfg,
            DEFAULT_CONFIG_PATH,
            quiet=args.quiet or (sys.stdout is None),
        )
    except OSError as exc:
        if not args.quiet:
            _safe_print(f"Не удалось занять порт {cfg.port}: {exc}")
        return

    pid_file = get_pid_file(cfg)
    pid_file.write_text(str(os.getpid()), encoding="utf-8")

    ips = get_lan_ips()
    primary_ip = ips[0]
    pair_url = server.build_pair_url(primary_ip)

    if not args.quiet and sys.stdout is not None:
        _safe_print("=" * 56)
        _safe_print(f"  KirillDesk v{__version__} запущен!")
        _safe_print(f"  ПК:       {local_url}")
        _safe_print(f"  Телефон:  {pair_url}")
        if cfg.auth_enabled:
            _safe_print(f"  Код:      {cfg.token}")
        _safe_print(f"  Папка:    {cfg.resolved_inbox()}")
        _safe_print("=" * 56)
        _safe_print("  Наведи камеру телефона на QR-код ниже (Wi-Fi должен быть один):\n")
        _safe_print(render_ascii(pair_url))
        _safe_print("\n  Нажми Ctrl+C чтобы остановить сервер.\n")

    if not args.no_browser:
        threading.Timer(0.6, lambda: webbrowser.open(local_url)).start()

    try:
        server.serve_forever()
    except KeyboardInterrupt:
        if not args.quiet:
            _safe_print("\nОстановка KirillDesk...")
    finally:
        server.shutdown_event.set()
        server.server_close()
        try:
            if pid_file.is_file() and pid_file.read_text(encoding="utf-8").strip() == str(os.getpid()):
                pid_file.unlink(missing_ok=True)
        except Exception:
            pass


if __name__ == "__main__":
    main()
