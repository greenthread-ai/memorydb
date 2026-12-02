"""MemoryDB Python SDK: a stdlib-only client for the memoryd HTTP API."""

from .client import Chunk, ContextEvent, Event, Hit, MemoryClient, RecallResult, RememberResult, chunk
from .errors import (AlreadyExists, ConnectionFailed, DeadlineExceeded, Internal, InvalidArgument,
                     MemoryDBError, NotFound, PermissionDenied, ResourceExhausted, Unauthenticated,
                     Unavailable)

__version__ = "0.1.0"

__all__ = [
    "MemoryClient", "Chunk", "ContextEvent", "Event", "Hit", "RecallResult", "RememberResult", "chunk",
    "MemoryDBError", "InvalidArgument", "NotFound", "AlreadyExists", "ResourceExhausted",
    "Unavailable", "DeadlineExceeded", "Internal", "ConnectionFailed", "Unauthenticated", "PermissionDenied",
]
