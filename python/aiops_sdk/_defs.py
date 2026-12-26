# SPDX-License-Identifier: Apache-2.0
"""The objects that the generated modules of aiops_sdk import (ADR-048 decision 31).

The module of a definition and major holds one ``Definition``, the objects of the keys and
of the hooks that its ``definition.yaml`` declares, the base class of each registry, the
table of the calls of its service and the grpcio handler that ``serve()`` serves them with.
The names of those declarations follow ADR-048 decision 31, and the adapter generator and
the definition lint refuse one that the rule refuses (``tools/internal/pynames``).
"""

from __future__ import annotations

from typing import NamedTuple


class Definition(NamedTuple):
    """One definition at one major, as Identify and the manifest name it."""

    name: str
    major: int
    minor: int
    mark: str

    def __str__(self) -> str:
        return f"{self.name}@{self.major}.{self.minor}"


class Key(NamedTuple):
    """A registry key of a definition, or a key that a plugin calls through the context.

    ``attribute`` is the name of the call-context attribute of the key, which the one rule
    of ``tools/internal/pynames`` computes when it writes the module, so that the Python
    side reads the name the Go side refused (G4-D12).
    """

    name: str
    major: int
    attribute: str


class Hook(NamedTuple):
    """A hook that a definition marks remote, with the stages of its chain in order."""

    name: str
    stages: tuple[str, ...]


class Method(NamedTuple):
    """One call of the service of a generated module.

    ``name`` is the proto name of the call and ``path`` its full method name, ``request``
    and ``reply`` are the generated message classes, ``method`` is the name of the method of
    the base class that serves it, and ``fields`` are the fields of the request, in
    field-number order, which that method takes after the context (G4-D8).
    """

    name: str
    path: str
    request: type
    reply: type
    method: str
    fields: tuple[str, ...]


class Contribution:
    """The base of a generated base class: the registry key that a contribution provides."""

    key: Key | None = None


class DefinitionError(Exception):
    """The base of the errors that the proto of a definition declares in its enum ``Error``.

    A caller of a contribution tells such an error from every other one: it crosses as
    UNKNOWN with its text, and with ``name`` in the trailer ``aiops-error`` of a call of the
    definition whose module holds the class (ADR-041 decision 10).
    """

    name = ""
