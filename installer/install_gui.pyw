"""Графический установщик KirillDesk для Windows (Tkinter, без внешних зависимостей)."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tkinter as tk
from pathlib import Path
from tkinter import filedialog, messagebox, ttk
import webbrowser

SOURCE_DIR = Path(__file__).resolve().parent.parent
DEFAULT_INSTALL_DIR = Path(os.environ.get("LOCALAPPDATA", str(Path.home()))) / "KirillDesk"


def _pythonw_path() -> Path:
    exe = Path(sys.executable)
    pyw = exe.with_name("pythonw.exe")
    return pyw if pyw.is_file() else exe


def _create_shortcut(link_path: Path, target: str, arguments: str, workdir: str, desc: str, icon: Path | None = None) -> None:
    link_path.parent.mkdir(parents=True, exist_ok=True)
    esc = lambda s: s.replace("'", "''")
    icon_line = f"$sc.IconLocation = '{esc(str(icon))},0'; " if icon and icon.is_file() else ""
    ps = (
        "$ws = New-Object -ComObject WScript.Shell; "
        f"$sc = $ws.CreateShortcut('{esc(str(link_path))}'); "
        f"$sc.TargetPath = '{esc(target)}'; "
        f"$sc.Arguments = '{esc(arguments)}'; "
        f"$sc.WorkingDirectory = '{esc(workdir)}'; "
        f"$sc.Description = '{esc(desc)}'; "
        + icon_line
        + "$sc.WindowStyle = 7; "
        "$sc.Save()"
    )
    subprocess.run(["powershell", "-NoProfile", "-Command", ps], check=True, capture_output=True, timeout=15)


def _copy_project(src: Path, dst: Path) -> None:
    dst.mkdir(parents=True, exist_ok=True)
    # Копируем исходники, не затирая существующие inbox/, data/ и config.json при обновлении
    for item_name in ("kirilldesk", "installer"):
        s = src / item_name
        d = dst / item_name
        if s.is_dir():
            if d.exists():
                shutil.rmtree(d)
            shutil.copytree(s, d, ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
    for file_name in ("run.py", "README.md"):
        s = src / file_name
        if s.is_file():
            shutil.copy2(s, dst / file_name)
    (dst / "inbox").mkdir(exist_ok=True)
    (dst / "data").mkdir(exist_ok=True)


def run_install(
    install_dir: Path,
    add_autostart: bool,
    add_start_menu: bool,
    launch_now: bool,
    add_desktop: bool = True,
) -> None:
    pythonw = _pythonw_path()
    # Если уже запущен старый экземпляр из целевой папки — аккуратно остановим
    if (install_dir / "run.py").is_file():
        subprocess.run(
            [str(Path(sys.executable)), str(install_dir / "run.py"), "--stop"],
            cwd=str(install_dir),
            capture_output=True,
            timeout=10,
        )

    if install_dir.resolve() != SOURCE_DIR.resolve():
        _copy_project(SOURCE_DIR, install_dir)

    appdata = Path(os.environ.get("APPDATA", str(Path.home())))
    run_py = install_dir / "run.py"
    icon_ico = install_dir / "kirilldesk" / "icon.ico"
    uninstall_pyw = install_dir / "installer" / "uninstall.pyw"

    if add_autostart:
        startup_lnk = appdata / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "Startup" / "KirillDesk.lnk"
        _create_shortcut(
            startup_lnk,
            str(pythonw),
            f'"{run_py}" --no-browser --quiet',
            str(install_dir),
            "KirillDesk — тихий Wi-Fi хаб (Телефон <-> ПК)",
            icon=icon_ico,
        )

    if add_desktop:
        desk_out = subprocess.check_output(
            ["powershell", "-NoProfile", "-Command", "[Environment]::GetFolderPath('Desktop')"],
            timeout=10,
        ).decode("utf-8", errors="replace").strip()
        desktop_dir = Path(desk_out) if desk_out else (Path.home() / "Desktop")
        _create_shortcut(
            desktop_dir / "KirillDesk.lnk",
            str(pythonw),
            f'"{run_py}" --quiet',
            str(install_dir),
            "Запустить локальный хост KirillDesk и открыть панель",
            icon=icon_ico,
        )

    if add_start_menu:
        sm_dir = appdata / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "KirillDesk"
        _create_shortcut(
            sm_dir / "KirillDesk.lnk",
            str(pythonw),
            f'"{run_py}" --quiet',
            str(install_dir),
            "Открыть панель KirillDesk",
            icon=icon_ico,
        )
        if uninstall_pyw.is_file():
            _create_shortcut(
                sm_dir / "Удалить KirillDesk.lnk",
                str(pythonw),
                f'"{uninstall_pyw}"',
                str(install_dir),
                "Удалить KirillDesk",
            )

    if launch_now:
        kwargs = {
            "cwd": str(install_dir),
            "stdin": subprocess.DEVNULL,
            "stdout": subprocess.DEVNULL,
            "stderr": subprocess.DEVNULL,
        }
        if sys.platform == "win32":
            kwargs["creationflags"] = 0x00000008 | 0x00000200 | 0x08000000
        subprocess.Popen([str(pythonw), str(run_py), "--no-browser", "--quiet"], **kwargs)
        webbrowser.open("http://127.0.0.1:8787/")


def main() -> None:
    root = tk.Tk()
    root.title("Установка KirillDesk")
    root.geometry("490x370")
    root.resizable(False, False)

    frame = ttk.Frame(root, padding=20)
    frame.pack(fill="both", expand=True)

    ttk.Label(frame, text="KirillDesk — Установщик", font=("Segoe UI", 14, "bold")).pack(anchor="w")
    ttk.Label(
        frame,
        text="Локальный Wi-Fi хаб для обмена файлами, ссылками и буфером между телефоном и ПК.",
        wraplength=440,
    ).pack(anchor="w", pady=(4, 14))

    ttk.Label(frame, text="Папка установки:").pack(anchor="w")
    dir_var = tk.StringVar(value=str(DEFAULT_INSTALL_DIR))
    dir_row = ttk.Frame(frame)
    dir_row.pack(fill="x", pady=(4, 12))
    ttk.Entry(dir_row, textvariable=dir_var).pack(side="left", fill="x", expand=True)

    def browse() -> None:
        chosen = filedialog.askdirectory(initialdir=dir_var.get() or str(Path.home()))
        if chosen:
            dir_var.set(chosen)

    ttk.Button(dir_row, text="Обзор…", command=browse).pack(side="left", padx=(8, 0))

    autostart_var = tk.BooleanVar(value=True)
    desktop_var = tk.BooleanVar(value=True)
    startmenu_var = tk.BooleanVar(value=True)
    launch_var = tk.BooleanVar(value=True)

    ttk.Checkbutton(frame, text="Тихий автозапуск с Windows (~1–2 МБ ОЗУ в простое)", variable=autostart_var).pack(anchor="w", pady=3)
    ttk.Checkbutton(frame, text="Создать ярлык на рабочем столе", variable=desktop_var).pack(anchor="w", pady=3)
    ttk.Checkbutton(frame, text="Создать ярлыки в меню «Пуск» (KirillDesk + Удаление)", variable=startmenu_var).pack(anchor="w", pady=3)
    ttk.Checkbutton(frame, text="Запустить сразу после установки и открыть панель", variable=launch_var).pack(anchor="w", pady=3)

    status_var = tk.StringVar(value="")
    ttk.Label(frame, textvariable=status_var).pack(anchor="w", pady=(10, 0))

    btn_row = ttk.Frame(frame)
    btn_row.pack(fill="x", side="bottom", pady=(12, 0))

    def on_install() -> None:
        target = Path(dir_var.get().strip())
        if not str(target):
            messagebox.showerror("Ошибка", "Укажи папку для установки.")
            return
        status_var.set("Установка…")
        root.update_idletasks()
        try:
            run_install(target, autostart_var.get(), startmenu_var.get(), launch_var.get(), add_desktop=desktop_var.get())
        except Exception as exc:
            status_var.set("")
            messagebox.showerror("Ошибка установки", str(exc))
            return
        messagebox.showinfo(
            "Готово!",
            f"KirillDesk установлен в:\n{target}\n\nПанель доступна на http://127.0.0.1:8787/",
        )
        root.destroy()

    ttk.Button(btn_row, text="Отмена", command=root.destroy).pack(side="right")
    ttk.Button(btn_row, text="Установить", command=on_install).pack(side="right", padx=(0, 8))

    root.mainloop()


if __name__ == "__main__":
    main()
