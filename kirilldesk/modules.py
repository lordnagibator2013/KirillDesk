"""Модульная система KirillDesk — позволяет легко дописывать свои инструменты (удалённое управление, буфер, скриншоты и т.д.)."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import threading
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable

from .autostart import (
    get_working_set_mb,
    install_autostart,
    is_autostart_enabled,
    trim_process_memory,
    uninstall_autostart,
)


@dataclass
class ModuleAction:
    id: str
    label: str
    description: str
    handler: Callable[[dict[str, Any]], dict[str, Any]]
    localhost_only: bool = False


@dataclass
class DeskModule:
    id: str
    name: str
    description: str
    actions: list[ModuleAction] = field(default_factory=list)


class ModuleRegistry:
    def __init__(self) -> None:
        self._modules: dict[str, DeskModule] = {}

    def register(self, module: DeskModule) -> None:
        self._modules[module.id] = module

    def describe(self, is_localhost: bool) -> list[dict[str, Any]]:
        result = []
        for mod in self._modules.values():
            actions = [
                {
                    "id": act.id,
                    "label": act.label,
                    "description": act.description,
                    "localhost_only": act.localhost_only,
                }
                for act in mod.actions
                if (is_localhost or not act.localhost_only)
            ]
            if actions:
                result.append({
                    "id": mod.id,
                    "name": mod.name,
                    "description": mod.description,
                    "actions": actions,
                })
        return result

    def run_action(self, module_id: str, action_id: str, payload: dict[str, Any], is_localhost: bool) -> tuple[int, dict[str, Any]]:
        mod = self._modules.get(module_id)
        if not mod:
            return 404, {"error": f"Модуль '{module_id}' не найден"}
        for act in mod.actions:
            if act.id == action_id:
                if act.localhost_only and not is_localhost:
                    return 403, {"error": "Это действие доступно только с самого ПК"}
                try:
                    return 200, act.handler(payload)
                except Exception as exc:
                    return 500, {"error": str(exc)}
        return 404, {"error": f"Действие '{action_id}' не найдено"}


def register_builtin_modules(
    registry: ModuleRegistry,
    inbox_dir: Path,
    on_shutdown: Callable[[], None] | None = None,
) -> None:
    """Подключает встроенные полезные модули (папка, диск, буфер Windows, память и автозапуск)."""

    def disk_info(_: dict[str, Any]) -> dict[str, Any]:
        usage = shutil.disk_usage(inbox_dir)
        gb = 1024 ** 3
        return {
            "message": f"Свободно {usage.free / gb:.1f} ГБ из {usage.total / gb:.1f} ГБ",
            "free_bytes": usage.free,
            "total_bytes": usage.total,
            "inbox_path": str(inbox_dir),
        }

    def open_inbox(_: dict[str, Any]) -> dict[str, Any]:
        if sys.platform == "win32":
            os.startfile(str(inbox_dir))  # type: ignore[attr-defined]
        elif sys.platform == "darwin":
            subprocess.Popen(["open", str(inbox_dir)])
        else:
            subprocess.Popen(["xdg-open", str(inbox_dir)])
        return {"message": f"Папка открыта: {inbox_dir}"}

    def send_to_pc_clipboard(payload: dict[str, Any]) -> dict[str, Any]:
        text = str(payload.get("text", ""))
        if not text:
            return {"message": "Пустой текст — нечего копировать"}
        if sys.platform == "win32":
            subprocess.run(
                ["powershell", "-NoProfile", "-Command", "Set-Clipboard -Value ([Console]::In.ReadToEnd())"],
                input=text.encode("utf-8"),
                check=True,
                timeout=5,
            )
            return {"message": "Скопировано в буфер обмена ПК"}
        return {"message": "Буфер ПК пока поддерживается только на Windows"}

    def pull_pc_clipboard(_: dict[str, Any]) -> dict[str, Any]:
        if sys.platform == "win32":
            out = subprocess.check_output(
                ["powershell", "-NoProfile", "-Command", "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; Get-Clipboard -Raw"],
                timeout=5,
            )
            text = out.decode("utf-8", errors="replace").strip()
            return {"text": text, "message": "Буфер ПК прочитан" if text else "Буфер ПК пуст"}
        return {"text": "", "message": "Поддерживается только на Windows"}

    def memory_sleep(_: dict[str, Any]) -> dict[str, Any]:
        before = get_working_set_mb()
        trim_process_memory()
        after = get_working_set_mb()
        if before is not None and after is not None:
            return {"message": f"ОЗУ (Working Set): {before:.1f} МБ → {after:.1f} МБ", "before_mb": before, "after_mb": after}
        return {"message": "Память оптимизирована"}

    def toggle_autostart(_: dict[str, Any]) -> dict[str, Any]:
        if is_autostart_enabled():
            uninstall_autostart()
            return {"enabled": False, "message": "Автозапуск с Windows отключён"}
        path = install_autostart()
        return {"enabled": True, "message": f"Автозапуск включён ({path.name})"}

    actions = [
        ModuleAction(
            id="disk_info",
            label="Место на диске",
            description="Проверить свободное место в папке приёма",
            handler=disk_info,
        ),
        ModuleAction(
            id="open_inbox",
            label="Открыть папку inbox",
            description="Открыть папку с файлами в Проводнике Windows",
            handler=open_inbox,
            localhost_only=True,
        ),
        ModuleAction(
            id="pc_clipboard_set",
            label="Скопировать на ПК",
            description="Скопировать текст сразу в буфер обмена Windows (Ctrl+V)",
            handler=send_to_pc_clipboard,
        ),
        ModuleAction(
            id="pc_clipboard_get",
            label="Взять из буфера ПК",
            description="Забрать текущий текст из буфера обмена Windows",
            handler=pull_pc_clipboard,
        ),
        ModuleAction(
            id="memory_sleep",
            label="Усыпить память (RAM)",
            description="Сбросить лишние страницы из физической ОЗУ прямо сейчас",
            handler=memory_sleep,
            localhost_only=True,
        ),
        ModuleAction(
            id="toggle_autostart",
            label="Автозапуск с Windows (вкл/выкл)",
            description="Переключить тихий автозапуск KirillDesk при старте Windows",
            handler=toggle_autostart,
            localhost_only=True,
        ),
    ]

    if on_shutdown is not None:
        def stop_server(_: dict[str, Any]) -> dict[str, Any]:
            threading.Timer(0.25, on_shutdown).start()
            return {"message": "KirillDesk останавливается…"}

        actions.append(
            ModuleAction(
                id="stop_server",
                label="Остановить сервер",
                description="Выключить фоновый процесс KirillDesk",
                handler=stop_server,
                localhost_only=True,
            )
        )

    registry.register(
        DeskModule(
            id="pc_tools",
            name="Инструменты ПК",
            description="Папка, диск, буфер Windows, память и автозапуск",
            actions=actions,
        )
    )
