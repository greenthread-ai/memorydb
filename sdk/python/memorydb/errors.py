"""Typed exceptions mapped from MemoryDB HTTP error responses.

Every error body has the shape {"error": {"code": ..., "message": ...}}.
Messages never contain request text or vectors.
"""

from __future__ import annotations


class MemoryDBError(Exception):
    """Base class for all MemoryDB client errors."""

    status: int = 0
    code: str = "UNKNOWN"

    def __init__(self, message: str, *, status: int | None = None, code: str | None = None,
                 request_id: str | None = None) -> None:
        super().__init__(message)
        self.message = message
        if status is not None:
            self.status = status
        if code is not None:
            self.code = code
        self.request_id = request_id

    def __str__(self) -> str:
        rid = f" (request {self.request_id})" if self.request_id else ""
        return f"{self.code}: {self.message}{rid}"


class InvalidArgument(MemoryDBError):
    """400: the request is malformed or violates a limit."""
    status, code = 400, "INVALID_ARGUMENT"


class Unauthenticated(MemoryDBError):
    """401: missing or unknown bearer token (server runs with MEMORY_AUTH_FILE)."""
    status, code = 401, "UNAUTHENTICATED"


class PermissionDenied(MemoryDBError):
    """403: the token may not access this namespace, is read-only, or is not admin."""
    status, code = 403, "PERMISSION_DENIED"


class NotFound(MemoryDBError):
    """404: the event does not exist in that namespace."""
    status, code = 404, "NOT_FOUND"


class AlreadyExists(MemoryDBError):
    """409: an event with this ID exists with different content (conflicting replay)."""
    status, code = 409, "ALREADY_EXISTS"


class ResourceExhausted(MemoryDBError):
    """429: quota, memory budget, body size or queue limit reached (retryable for queue limits)."""
    status, code = 429, "RESOURCE_EXHAUSTED"


class Unavailable(MemoryDBError):
    """503: the backend or embedding provider is unavailable, or the server is draining."""
    status, code = 503, "UNAVAILABLE"


class DeadlineExceeded(MemoryDBError):
    """504: the request deadline expired on the server."""
    status, code = 504, "DEADLINE_EXCEEDED"


class Internal(MemoryDBError):
    """500: unexpected server error."""
    status, code = 500, "INTERNAL"


class ConnectionFailed(MemoryDBError):
    """The server could not be reached (after retries)."""
    status, code = 0, "CONNECTION_FAILED"


_BY_STATUS: dict[int, type[MemoryDBError]] = {
    400: InvalidArgument,
    401: Unauthenticated,
    403: PermissionDenied,
    404: NotFound,
    409: AlreadyExists,
    429: ResourceExhausted,
    500: Internal,
    503: Unavailable,
    504: DeadlineExceeded,
}


def error_for(status: int, code: str, message: str, request_id: str | None) -> MemoryDBError:
    cls = _BY_STATUS.get(status, MemoryDBError)
    return cls(message, status=status, code=code or cls.code, request_id=request_id)
