"""Process inspection and control for the daemon scripts, standard library only.

The few operations ``daemon.py``, ``restart.py``, ``build_and_restart_all.py``
and ``dummy-harness.py`` need: does a pid exist, which binary is it, what argv
and working directory it runs with, its parent chain, and stopping it and
waiting for it. Shaped after the subset of psutil these scripts used, which
this replaces so the scripts run on a bare ``python3`` with no venv and no
package download.

Linux reads ``/proc``. Windows calls kernel32 / ntdll / shell32 through ctypes,
using the same system calls psutil 7.2.2 makes (``psutil/arch/windows/proc.c``,
``proc_info.c``, ``proc_utils.c``). Other platforms are not supported:
``Process`` raises ``AccessDenied`` there for anything beyond ``pid_exists``.

What differs from psutil:

- ``Process.cwd()`` raises ``AccessDenied`` on Windows. psutil reads it out of
  the target's memory (its PEB); nothing here needs it badly enough for that.
- A Linux zombie (exited, not yet reaped by its parent) does not exist here:
  ``pid_exists`` and ``is_running`` answer False for it, and ``wait`` returns
  once the process is one. psutil counts a zombie as existing, so a daemon
  that crashed right after spawn while its parent had not reaped it yet passed
  ``daemon_up``'s "still alive after 0.5s?" check.
- ``Process.cmdline()`` on Windows uses ``NtQueryInformationProcess(
  ProcessCommandLineInformation)``, which psutil uses only when reading the
  PEB is refused. It needs Windows 8.1 or later.

Pid reuse is guarded the way psutil guards it: ``Process`` records the
process's start time when it is created, and ``send_signal`` / ``terminate`` /
``kill`` raise ``NoSuchProcess`` instead of signalling when the pid now has a
different start time.
"""

from __future__ import annotations

import os
import signal
import sys
import time

_LINUX = sys.platform.startswith("linux")
_WINDOWS = os.name == "nt"


class Error(Exception):
    """Base of every error this module raises about a process."""


class NoSuchProcess(Error):
    def __init__(self, pid: int, msg: str = "") -> None:
        super().__init__(f"process {pid} does not exist" + (f" ({msg})" if msg else ""))
        self.pid = pid


class AccessDenied(Error):
    def __init__(self, pid: int, msg: str = "") -> None:
        super().__init__(f"access to process {pid} denied" + (f" ({msg})" if msg else ""))
        self.pid = pid


class TimeoutExpired(Error):
    def __init__(self, pid: int, timeout: float | None) -> None:
        super().__init__(f"process {pid} still running after {timeout}s")
        self.pid = pid
        self.timeout = timeout


# --- Linux ------------------------------------------------------------------


def _linux_read(pid: int, name: str) -> bytes:
    try:
        with open(f"/proc/{pid}/{name}", "rb") as f:
            return f.read()
    except (FileNotFoundError, ProcessLookupError):
        raise NoSuchProcess(pid) from None
    except PermissionError:
        raise AccessDenied(pid, name) from None


def _linux_readlink(pid: int, name: str) -> str:
    try:
        return os.readlink(f"/proc/{pid}/{name}")
    except PermissionError:
        raise AccessDenied(pid, name) from None
    except (FileNotFoundError, ProcessLookupError):
        # A live process whose link cannot be read (a kernel thread has no
        # exe) is told apart from a gone one by its stat file.
        _linux_stat(pid)
        raise AccessDenied(pid, f"{name} unreadable") from None


def _linux_stat(pid: int) -> list[str]:
    """``/proc/<pid>/stat`` fields from the state on (field 3 is index 0).

    The comm field before them is in parentheses and may itself contain
    spaces and parentheses, so the split starts after the LAST ``)``."""
    data = _linux_read(pid, "stat")
    return data[data.rindex(b")") + 2:].decode("ascii").split()


def _linux_comm(pid: int) -> str:
    data = _linux_read(pid, "stat")
    return os.fsdecode(data[data.index(b"(") + 1:data.rindex(b")")])


def _linux_pid_exists(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        pass  # exists, owned by someone else
    # kill(2) also accepts a THREAD id of another process, and a zombie.
    try:
        status = _linux_read(pid, "status").decode("ascii", "replace")
    except NoSuchProcess:
        return False
    except AccessDenied:
        return True
    fields = dict(line.split(":", 1) for line in status.splitlines() if ":" in line)
    if fields.get("Tgid", "").strip() != str(pid):
        return False
    return not fields.get("State", "").strip().startswith("Z")


# --- Windows ----------------------------------------------------------------

if _WINDOWS:
    import ctypes
    from ctypes import wintypes

    _k32 = ctypes.WinDLL("kernel32", use_last_error=True)
    _ntdll = ctypes.WinDLL("ntdll")
    _shell32 = ctypes.WinDLL("shell32", use_last_error=True)

    _PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
    _SYNCHRONIZE = 0x00100000
    _STILL_ACTIVE = 259
    _ERROR_ACCESS_DENIED = 5
    _ERROR_INVALID_PARAMETER = 87
    _ERROR_INSUFFICIENT_BUFFER = 122
    _WAIT_OBJECT_0 = 0x0
    _WAIT_TIMEOUT = 0x102
    _INFINITE = 0xFFFFFFFF
    _TH32CS_SNAPPROCESS = 0x2
    _INVALID_HANDLE_VALUE = wintypes.HANDLE(-1).value
    _PROCESS_COMMAND_LINE_INFORMATION = 60
    _STATUS_BUFFER_OVERFLOW = 0x80000005
    _STATUS_INFO_LENGTH_MISMATCH = 0xC0000004
    _STATUS_BUFFER_TOO_SMALL = 0xC0000023

    class _UNICODE_STRING(ctypes.Structure):
        _fields_ = [("Length", wintypes.USHORT), ("MaximumLength", wintypes.USHORT),
                    ("Buffer", ctypes.c_void_p)]

    class _PROCESSENTRY32W(ctypes.Structure):
        _fields_ = [("dwSize", wintypes.DWORD), ("cntUsage", wintypes.DWORD),
                    ("th32ProcessID", wintypes.DWORD), ("th32DefaultHeapID", ctypes.c_size_t),
                    ("th32ModuleID", wintypes.DWORD), ("cntThreads", wintypes.DWORD),
                    ("th32ParentProcessID", wintypes.DWORD), ("pcPriClassBase", wintypes.LONG),
                    ("dwFlags", wintypes.DWORD), ("szExeFile", wintypes.WCHAR * 260)]

    _k32.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
    _k32.OpenProcess.restype = wintypes.HANDLE
    _k32.CloseHandle.argtypes = [wintypes.HANDLE]
    _k32.GetExitCodeProcess.argtypes = [wintypes.HANDLE, ctypes.POINTER(wintypes.DWORD)]
    _k32.GetProcessTimes.argtypes = [wintypes.HANDLE] + [ctypes.POINTER(wintypes.FILETIME)] * 4
    _k32.QueryFullProcessImageNameW.argtypes = [wintypes.HANDLE, wintypes.DWORD,
                                                wintypes.LPWSTR, ctypes.POINTER(wintypes.DWORD)]
    _k32.WaitForSingleObject.argtypes = [wintypes.HANDLE, wintypes.DWORD]
    _k32.WaitForSingleObject.restype = wintypes.DWORD
    _k32.CreateToolhelp32Snapshot.argtypes = [wintypes.DWORD, wintypes.DWORD]
    _k32.CreateToolhelp32Snapshot.restype = wintypes.HANDLE
    _k32.Process32FirstW.argtypes = [wintypes.HANDLE, ctypes.POINTER(_PROCESSENTRY32W)]
    _k32.Process32NextW.argtypes = [wintypes.HANDLE, ctypes.POINTER(_PROCESSENTRY32W)]
    _k32.LocalFree.argtypes = [ctypes.c_void_p]
    _k32.LocalFree.restype = ctypes.c_void_p
    _ntdll.NtQueryInformationProcess.argtypes = [wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p,
                                                 wintypes.ULONG, ctypes.POINTER(wintypes.ULONG)]
    _ntdll.NtQueryInformationProcess.restype = ctypes.c_ulong  # NTSTATUS, compared unsigned
    _shell32.CommandLineToArgvW.argtypes = [wintypes.LPCWSTR, ctypes.POINTER(ctypes.c_int)]
    _shell32.CommandLineToArgvW.restype = ctypes.POINTER(wintypes.LPWSTR)

    def _win_open(pid: int, access: int):
        h = _k32.OpenProcess(access, False, pid)
        if h:
            return h
        err = ctypes.get_last_error()
        if err == _ERROR_INVALID_PARAMETER:
            raise NoSuchProcess(pid)
        if err == _ERROR_ACCESS_DENIED:
            raise AccessDenied(pid, "OpenProcess")
        raise ctypes.WinError(err)

    def _win_exit_code(h) -> int:
        code = wintypes.DWORD()
        if not _k32.GetExitCodeProcess(h, ctypes.byref(code)):
            raise ctypes.WinError(ctypes.get_last_error())
        return code.value

    def _win_pid_exists(pid: int) -> bool:
        try:
            h = _win_open(pid, _PROCESS_QUERY_LIMITED_INFORMATION)
        except NoSuchProcess:
            return False
        except AccessDenied:
            return True
        try:
            # An exited process whose handle someone still holds keeps its pid;
            # it is not running. (One that exits with code 259 reads as running
            # here, as it does in psutil.)
            return _win_exit_code(h) == _STILL_ACTIVE
        finally:
            _k32.CloseHandle(h)

    def _win_start_time(pid: int) -> int:
        h = _win_open(pid, _PROCESS_QUERY_LIMITED_INFORMATION)
        try:
            if _win_exit_code(h) != _STILL_ACTIVE:
                raise NoSuchProcess(pid, "exited")
            t = [wintypes.FILETIME() for _ in range(4)]
            if not _k32.GetProcessTimes(h, *(ctypes.byref(x) for x in t)):
                raise ctypes.WinError(ctypes.get_last_error())
            return (t[0].dwHighDateTime << 32) | t[0].dwLowDateTime
        finally:
            _k32.CloseHandle(h)

    def _win_exe(pid: int) -> str:
        h = _win_open(pid, _PROCESS_QUERY_LIMITED_INFORMATION)
        try:
            n = 260
            while True:
                buf = ctypes.create_unicode_buffer(n)
                size = wintypes.DWORD(n)
                if _k32.QueryFullProcessImageNameW(h, 0, buf, ctypes.byref(size)):
                    return buf.value
                err = ctypes.get_last_error()
                if err != _ERROR_INSUFFICIENT_BUFFER or n >= 32768:
                    raise ctypes.WinError(err)
                n *= 2
        finally:
            _k32.CloseHandle(h)

    def _win_cmdline(pid: int) -> list[str]:
        h = _win_open(pid, _PROCESS_QUERY_LIMITED_INFORMATION)
        try:
            need = wintypes.ULONG(0)
            st = _ntdll.NtQueryInformationProcess(h, _PROCESS_COMMAND_LINE_INFORMATION,
                                                  None, 0, ctypes.byref(need))
            if st not in (_STATUS_BUFFER_OVERFLOW, _STATUS_BUFFER_TOO_SMALL,
                          _STATUS_INFO_LENGTH_MISMATCH):
                raise AccessDenied(pid, f"NtQueryInformationProcess status 0x{st:08X}")
            buf = ctypes.create_string_buffer(need.value)
            st = _ntdll.NtQueryInformationProcess(h, _PROCESS_COMMAND_LINE_INFORMATION,
                                                  buf, need, ctypes.byref(need))
            if st != 0:
                raise AccessDenied(pid, f"NtQueryInformationProcess status 0x{st:08X}")
            us = _UNICODE_STRING.from_buffer(buf)
            line = ctypes.wstring_at(us.Buffer, us.Length // 2) if us.Buffer else ""
        finally:
            _k32.CloseHandle(h)
        if not line:
            return []
        argc = ctypes.c_int(0)
        argv = _shell32.CommandLineToArgvW(line, ctypes.byref(argc))
        if not argv:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            return [argv[i] for i in range(argc.value)]
        finally:
            _k32.LocalFree(argv)

    def _win_ppid(pid: int) -> int:
        snap = _k32.CreateToolhelp32Snapshot(_TH32CS_SNAPPROCESS, 0)
        if snap == _INVALID_HANDLE_VALUE:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            entry = _PROCESSENTRY32W()
            entry.dwSize = ctypes.sizeof(entry)
            ok = _k32.Process32FirstW(snap, ctypes.byref(entry))
            while ok:
                if entry.th32ProcessID == pid:
                    return entry.th32ParentProcessID
                ok = _k32.Process32NextW(snap, ctypes.byref(entry))
        finally:
            _k32.CloseHandle(snap)
        raise NoSuchProcess(pid)

    def _win_wait(pid: int, timeout: float | None) -> int | None:
        try:
            h = _win_open(pid, _SYNCHRONIZE | _PROCESS_QUERY_LIMITED_INFORMATION)
        except NoSuchProcess:
            return None
        try:
            ms = _INFINITE if timeout is None else max(0, int(timeout * 1000))
            r = _k32.WaitForSingleObject(h, ms)
            if r == _WAIT_TIMEOUT:
                raise TimeoutExpired(pid, timeout)
            if r != _WAIT_OBJECT_0:
                raise ctypes.WinError(ctypes.get_last_error())
            return _win_exit_code(h)
        finally:
            _k32.CloseHandle(h)


# --- public API -------------------------------------------------------------


def pid_exists(pid: int) -> bool:
    """Whether a running process has *pid* (a Linux zombie does not count)."""
    if pid <= 0:
        return False
    if _WINDOWS:
        return _win_pid_exists(pid)
    if _LINUX:
        return _linux_pid_exists(pid)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def _start_time(pid: int):
    """An identity for *pid*'s current process: equal for the same process,
    different once the pid is reused. Raises NoSuchProcess when none runs."""
    if _WINDOWS:
        return _win_start_time(pid)
    if _LINUX:
        fields = _linux_stat(pid)
        if fields[0] == "Z":
            raise NoSuchProcess(pid, "zombie")
        return int(fields[19])  # field 22, starttime
    if not pid_exists(pid):
        raise NoSuchProcess(pid)
    return None


def _unsupported(pid: int, what: str) -> AccessDenied:
    return AccessDenied(pid, f"{what} is not implemented on {sys.platform}")


class Process:
    """A process, pinned to the one *pid* names now (see the module doc)."""

    def __init__(self, pid: int) -> None:
        if pid <= 0:
            raise NoSuchProcess(pid)
        self.pid = pid
        self._start = _start_time(pid)

    def __repr__(self) -> str:
        return f"procutil.Process(pid={self.pid})"

    def is_running(self) -> bool:
        """Whether this same process (not a later one on its pid) still runs."""
        try:
            return _start_time(self.pid) == self._start
        except (NoSuchProcess, AccessDenied):
            return False

    def _check(self) -> None:
        if not self.is_running():
            raise NoSuchProcess(self.pid, "exited, or its pid now names another process")

    def exe(self) -> str:
        """Absolute path of the executable. On Linux a replaced binary reads
        ``<path> (deleted)``, as the kernel reports it."""
        if _WINDOWS:
            return _win_exe(self.pid)
        if _LINUX:
            return _linux_readlink(self.pid, "exe")
        raise _unsupported(self.pid, "exe()")

    def name(self) -> str:
        """Linux: the kernel's comm (at most 15 bytes). Windows: the
        executable's file name."""
        if _WINDOWS:
            return os.path.basename(_win_exe(self.pid))
        if _LINUX:
            return _linux_comm(self.pid)
        raise _unsupported(self.pid, "name()")

    def cmdline(self) -> list[str]:
        if _WINDOWS:
            return _win_cmdline(self.pid)
        if _LINUX:
            data = _linux_read(self.pid, "cmdline")
            if not data:
                return []
            # Every argument ends in one NUL; strip only the last, or a
            # trailing empty argument goes with it.
            if data.endswith(b"\0"):
                data = data[:-1]
            return [os.fsdecode(a) for a in data.split(b"\0")]
        raise _unsupported(self.pid, "cmdline()")

    def cwd(self) -> str:
        if _LINUX:
            return _linux_readlink(self.pid, "cwd")
        raise _unsupported(self.pid, "cwd()")

    def ppid(self) -> int:
        if _WINDOWS:
            return _win_ppid(self.pid)
        if _LINUX:
            return int(_linux_stat(self.pid)[1])
        raise _unsupported(self.pid, "ppid()")

    def parents(self) -> list["Process"]:
        """Parent, grandparent, ... up to the first one that is gone or pid 0."""
        out: list[Process] = []
        seen = {self.pid}
        pid = self.pid
        while True:
            try:
                pid = Process(pid).ppid()
                if pid <= 0 or pid in seen:
                    return out
                seen.add(pid)
                out.append(Process(pid))
            except Error:
                return out

    def send_signal(self, sig: int) -> None:
        self._check()
        if _WINDOWS and sig not in (getattr(signal, "CTRL_C_EVENT", None),
                                    getattr(signal, "CTRL_BREAK_EVENT", None)):
            sig = signal.SIGTERM  # os.kill turns it into TerminateProcess
        try:
            os.kill(self.pid, sig)
        except ProcessLookupError:
            raise NoSuchProcess(self.pid) from None
        except PermissionError:
            raise AccessDenied(self.pid, "kill") from None
        except OSError as e:
            if _WINDOWS and getattr(e, "winerror", None) == _ERROR_INVALID_PARAMETER:
                raise NoSuchProcess(self.pid) from None
            raise

    def terminate(self) -> None:
        """SIGTERM; TerminateProcess on Windows."""
        self.send_signal(signal.SIGTERM)

    def kill(self) -> None:
        """SIGKILL; TerminateProcess on Windows."""
        self.send_signal(signal.SIGTERM if _WINDOWS else signal.SIGKILL)

    def wait(self, timeout: float | None = None) -> int | None:
        """Wait for the process to end. Returns its exit code when this
        process is its parent (POSIX) or on Windows, otherwise None. Raises
        TimeoutExpired if it still runs after *timeout* seconds."""
        if _WINDOWS:
            return _win_wait(self.pid, timeout)
        deadline = None if timeout is None else time.monotonic() + timeout
        delay = 0.0001
        while True:
            try:
                pid, status = os.waitpid(self.pid, os.WNOHANG)
                if pid == self.pid:
                    return os.waitstatus_to_exitcode(status)
            except ChildProcessError:
                if not self.is_running():
                    return None
            if deadline is not None and time.monotonic() >= deadline:
                raise TimeoutExpired(self.pid, timeout)
            time.sleep(delay)
            delay = min(delay * 2, 0.04)
