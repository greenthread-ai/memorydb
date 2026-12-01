"""Helpers to run a local ``memoryd`` for tests, demos and benchmarks."""

from __future__ import annotations

import json
import os
import signal
import subprocess
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path
from typing import Iterator


def find_memoryd() -> str:
    """$MEMORYD, else bin/memoryd in the repository containing this SDK."""
    env = os.environ.get("MEMORYD")
    if env:
        return env
    repo = Path(__file__).resolve().parents[3]
    cand = repo / "bin" / "memoryd"
    if not cand.exists():
        raise FileNotFoundError(f"{cand} not found: run `make build` or set MEMORYD")
    return str(cand)


class Server:
    def __init__(self, proc: subprocess.Popen, url: str, db_path: str, log_path: str, logf) -> None:
        self.proc, self.url, self.db_path, self.log_path = proc, url, db_path, log_path
        self._logf = logf

    def stop(self, timeout: float = 20.0) -> int:
        """SIGTERM (graceful drain) and wait; returns the exit code."""
        if self.proc.poll() is None:
            self.proc.send_signal(signal.SIGTERM)
            try:
                self.proc.wait(timeout)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        if not self._logf.closed:
            self._logf.close()
        return self.proc.returncode

    def log(self) -> str:
        return Path(self.log_path).read_text(errors="replace")


def start_memoryd(db_path: str, *, dim: int | None = 4, backend: str = "cpu",
                  extra_env: dict[str, str] | None = None, startup_timeout: float = 120.0) -> Server:
    """Starts memoryd on ephemeral loopback ports. ``dim`` creates a precomputed-vector
    profile on a new database; ``dim=None`` reuses the profile stored in the database."""
    log_path = db_path + ".memoryd.log"
    env = dict(os.environ)
    env.pop("MEMORY_EMBED_DIM", None)
    if dim is not None:
        env["MEMORY_EMBED_DIM"] = str(dim)
    env.update({"MEMORY_DB_PATH": db_path, "MEMORY_BACKEND": backend,
                "MEMORY_HTTP_ADDR": "127.0.0.1:0", "MEMORY_GRPC_ADDR": "127.0.0.1:0",
                "MEMORY_EMBED_PROVIDER": env.get("MEMORY_EMBED_PROVIDER", "none")})
    if extra_env:
        env.update(extra_env)
    logf = open(log_path, "w")
    proc = subprocess.Popen([find_memoryd()], stdout=subprocess.DEVNULL, stderr=logf, env=env)
    deadline = time.monotonic() + startup_timeout
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            logf.close()
            raise RuntimeError(f"memoryd exited with {proc.returncode}: {Path(log_path).read_text()[-2000:]}")
        for line in Path(log_path).read_text(errors="replace").splitlines():
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if rec.get("msg") == "listening":
                return Server(proc, "http://" + rec["http"], db_path, log_path, logf)
        time.sleep(0.05)
    proc.kill()
    proc.wait()
    logf.close()
    raise TimeoutError("memoryd did not start")


@contextmanager
def memoryd(dim: int = 4, backend: str = "cpu", db_path: str | None = None, **kw) -> Iterator[Server]:
    """Context manager: a memoryd on a temporary (or given) database."""
    tmp = None
    if db_path is None:
        tmp = tempfile.TemporaryDirectory(prefix="memorydb-")
        db_path = os.path.join(tmp.name, "memory.db")
    srv = start_memoryd(db_path, dim=dim, backend=backend, **kw)
    try:
        yield srv
    finally:
        srv.stop()
        if tmp is not None:
            tmp.cleanup()
