"""Деинсталлятор KirillDesk для Windows."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tkinter as tk
from pathlib import Path
from tkinter import messagebox

APP_DIR = Path(__file__).resolve().parent.parent


def main() -> None:
    root = tk.Tk()
    root.withdraw()

    if not messagebox.askyesno("Удаление KirillDesk", f"Удалить KirillDesk из:\n{APP_DIR}?"):
        return

    keep_inbox = messagebox.askyesno(
        "Сохранить файлы?",
        "Сохранить папку inbox с переданными файлами?\n\nДа — оставить inbox, Нет — удалить всё.",
    )

    # 1. Останавливаем фоновый сервер
    run_py = APP_DIR / "run.py"
    if run_py.is_file():
        subprocess.run([sys.executable, str(run_py), "--stop"], cwd=str(APP_DIR), capture_output=True, timeout=10)

    # 2. Удаляем ярлыки
    appdata = Path(os.environ.get("APPDATA", str(Path.home())))
    startup_lnk = appdata / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "Startup" / "KirillDesk.lnk"
    startup_lnk.unlink(missing_ok=True)
    sm_dir = appdata / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "KirillDesk"
    if sm_dir.exists():
        shutil.rmtree(sm_dir, ignore_errors=True)
    try:
        desk_out = subprocess.check_output(
            ["powershell", "-NoProfile", "-Command", "[Environment]::GetFolderPath('Desktop')"],
            timeout=10,
        ).decode("utf-8", errors="replace").strip()
        if desk_out:
            (Path(desk_out) / "KirillDesk.lnk").unlink(missing_ok=True)
    except Exception:
        pass

    # 3. Удаляем файлы программы
    for item in ("kirilldesk", "data", "run.py", "README.md", "config.json"):
        p = APP_DIR / item
        if p.is_dir():
            shutil.rmtree(p, ignore_errors=True)
        elif p.is_file():
            p.unlink(missing_ok=True)

    if not keep_inbox and (APP_DIR / "inbox").exists():
        shutil.rmtree(APP_DIR / "inbox", ignore_errors=True)

    messagebox.showinfo("Удалено", "KirillDesk удалён с компьютера.")


if __name__ == "__main__":
    main()
