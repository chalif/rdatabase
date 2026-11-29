"""Exceptions raised by the rdatabase Python client."""

from __future__ import annotations


class RDatabaseError(Exception):
    """A non-2xx API response or a transport failure.

    ``status`` is 0 for network/timeout errors.
    """

    def __init__(
        self,
        status: int,
        code: str,
        message: str,
        field: str | None = None,
        request_id: str | None = None,
    ) -> None:
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message
        self.field = field
        self.request_id = request_id

    def __repr__(self) -> str:
        return (
            f"RDatabaseError(status={self.status}, code={self.code!r}, "
            f"message={self.message!r}, field={self.field!r}, "
            f"request_id={self.request_id!r})"
        )
