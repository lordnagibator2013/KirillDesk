"""Управление фоновым запуском, автозапуском Windows и «спящим режимом» памяти для KirillDesk."""

from __future__ import annotations

import ctypes
import gc
import os
import subprocess
import sys
from pathlib import Path
from typing import Any

from .config import BASE_DIR, Config

STARTUP_LINK_NAME = "KirillDesk.lnk"


def get_pythonw_executable() -> Path:
    """Возвращает путь к pythonw.exe (запуск без окна консоли)."""
    exe = Path(sys.executable)
    if sys.platform == "win32":
        pyw = exe.with_name("pythonw.exe")
        if pyw.is_file():
            return pyw
    return exe


def get_startup_link_path() -> Path:
    appdata = os.environ.get("APPDATA")
    if appdata:
        return Path(appdata) / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "Startup" / STARTUP_LINK_NAME
    return BASE_DIR / STARTUP_LINK_NAME


def is_autostart_enabled() -> bool:
    return get_startup_link_path().is_file()


def install_autostart() -> Path:
    """Создаёт стандартный ярлык в папке Автозагрузка Windows (без правки реестра)."""
    link_path = get_startup_link_path()
    link_path.parent.mkdir(parents=True, exist_ok=True)

    pythonw = get_pythonw_executable()
    run_py = BASE_DIR / "run.py"

    if sys.platform != "win32":
        raise RuntimeError("Автозагрузка через ярлык поддерживается только на Windows")

    ps_script = (
        "$ws = New-Object -ComObject WScript.Shell; "
        f"$sc = $ws.CreateShortcut('{str(link_path).replace("'", "''")}'); "
        f"$sc.TargetPath = '{str(pythonw).replace("'", "''")}'; "
        f"$sc.Arguments = '\"{str(run_py).replace("'", "''")}\" --no-browser --quiet'; "
        f"$sc.WorkingDirectory = '{str(BASE_DIR).replace("'", "''")}'; "
        "$sc.Description = 'KirillDesk — локальный Wi-Fi хаб (Телефон <-> ПК)'; "
        "$sc.WindowStyle = 7; "
        "$sc.Save()"
    )
    subprocess.run(
        ["powershell", "-NoProfile", "-Command", ps_script],
        check=True,
        capture_output=True,
        timeout=10,
    )
    return link_path


def uninstall_autostart() -> bool:
    link_path = get_startup_link_path()
    if link_path.exists():
        link_path.unlink(missing_ok=True)
        return True
    return False


def trim_process_memory() -> bool:
    """Сбрасывает неиспользуемые страницы процесса из физической ОЗУ (Windows Working Set)."""
    gc.collect()
    if sys.platform != "win32":
        return False
    try:
        k32 = ctypes.windll.kernel32
        k32.GetCurrentProcess.restype = ctypes.c_void_p
        psapi = ctypes.windll.psapi
        psapi.EmptyWorkingSet.argtypes = [ctypes.c_void_p]
        psapi.EmptyWorkingSet.restype = ctypes.c_int
        return bool(psapi.EmptyWorkingSet(k32.GetCurrentProcess()))
    except Exception:
        return False


def get_working_set_mb(pid: int | None = None) -> float | None:
    """Возвращает текущее физическое потребление ОЗУ процесса (Working Set) в МБ."""
    if sys.platform != "win32":
        return None
    try:
        class PROCESS_MEMORY_COUNTERS(ctypes.Structure):
            _fields_ = [
                ("cb", ctypes.c_uint32),
                ("PageFaultCount", ctypes.c_uint32),
                ("PeakWorkingSetSize", ctypes.c_size_t),
                ("WorkingSetSize", ctypes.c_size_t),
                ("QuotaPeakPagedPoolUsage", ctypes.c_size_t),
                ("QuotaPagedPoolUsage", ctypes.c_size_t),
                ("QuotaPeakNonPagedPoolUsage", ctypes.c_size_t),
                ("QuotaNonPagedPoolUsage", ctypes.c_size_t),
                ("PagefileUsage", ctypes.c_size_t),
                ("PeakPagefileUsage", ctypes.c_size_t),
            ]

        k32 = ctypes.windll.kernel32
        psapi = ctypes.windll.psapi
        psapi.GetProcessMemoryInfo.argtypes = [ctypes.c_void_p, ctypes.POINTER(PROCESS_MEMORY_COUNTERS), ctypes.c_uint32]
        psapi.GetProcessMemoryInfo.restype = ctypes.c_int

        handle = None
        close_after = False
        if pid is None or pid == os.getpid():
            k32.GetCurrentProcess.restype = ctypes.c_void_p
            handle = k32.GetCurrentProcess()
        else:
            k32.OpenProcess.restype = ctypes.c_void_p
            handle = k32.OpenProcess(0x0400 | 0x0010, False, pid)
            close_after = True

        if not handle:
            return None
        try:
            counters = PROCESS_MEMORY_COUNTERS()
            counters.cb = ctypes.sizeof(counters)
            if psapi.GetProcessMemoryInfo(handle, ctypes.byref(counters), counters.cb):
                return round(counters.WorkingSetSize / (1024 * 1024), 2)
        finally:
            if close_after:
                k32.CloseHandle.argtypes = [ctypes.c_void_p]
                k32.CloseHandle(handle)
    except Exception:
        return None
    return None


def get_pid_file(cfg: Config) -> Path:
    return cfg.resolved_data() / "kirilldesk.pid"


def read_running_pid(cfg: Config) -> int | None:
    pid_file = get_pid_file(cfg)
    if not pid_file.is_file():
        return None
    try:
        pid = int(pid_file.read_text(encoding="utf-8").strip())
    except Exception:
        return None
    if is_pid_alive(pid):
        return pid
    pid_file.unlink(missing_ok=True)
    return None


def is_pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if sys.platform == "win32":
        try:
            k32 = ctypes.windll.kernel32
            k32.OpenProcess.restype = ctypes.c_void_p
            k32.GetExitCodeProcess.argtypes = [ctypes.c_void_p, ctypes.POINTER(ctypes.c_uint32)]
            handle = k32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
            if not handle:
                return False
            try:
                code = ctypes.c_uint32()
                if k32.GetExitCodeProcess(handle, ctypes.byref(code)):
                    return code.value == 259  # STILL_ACTIVE
            finally:
                k32.CloseHandle.argtypes = [ctypes.c_void_p]
                k32.CloseHandle(handle)
        except Exception:
            return False
        return False
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


def spawn_background() -> int:
    """Запускает KirillDesk тихо в фоне через pythonw.exe (без окна консоли)."""
    pythonw = get_pythonw_executable()
    run_py = BASE_DIR / "run.py"
    kwargs: dict[str, Any] = {
        "cwd": str(BASE_DIR),
        "stdin": subprocess.DEVNULL,
        "stdout": subprocess.DEVNULL,
        "stderr": subprocess.DEVNULL,
    }
    if sys.platform == "win32":
        kwargs["creationflags"] = 0x00000008 | 0x00000200 | 0x08000000  # DETACHED | NEW_GROUP | CREATE_NO_WINDOW
    proc = subprocess.Popen([str(pythonw), str(run_py), "--no-browser", "--quiet"], **kwargs)
    return proc.pid


def stop_background(cfg: Config) -> bool:
    pid = read_running_pid(cfg)
    if not pid:
        return False
    if sys.platform == "win32":
        subprocess.run(["taskkill", "/PID", str(pid), "/F"], capture_output=True, timeout=5)
    else:
        try:
            os.kill(pid, 15)
        except OSError:
            pass
    get_pid_file(cfg).unlink(missing_ok=True)
    return True
