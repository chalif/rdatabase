"""Official Python SDK for rdatabase."""

from .client import Client
from .errors import RDatabaseError
from .models import (
    CountResult,
    Event,
    EventInput,
    GroupCount,
    ListResult,
)

__all__ = [
    "Client",
    "RDatabaseError",
    "Event",
    "EventInput",
    "ListResult",
    "CountResult",
    "GroupCount",
]

__version__ = "0.1.0"
