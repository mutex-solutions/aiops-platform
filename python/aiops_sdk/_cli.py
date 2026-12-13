# SPDX-License-Identifier: Apache-2.0
"""The command line of aiops-sdk (ADR-041 decision 29; G4-D13).

``aiops-sdk manifest [--out FILE] [DIR]`` writes ``plugin.yaml`` from ``plugin.toml`` and
the decorators of the module that it names. DIR defaults to ``.``; the command writes
``DIR/plugin.yaml``, or with ``--out`` writes FILE and leaves DIR as it was, so a caller
that compares the two documents reads neither from a half-written file. It exits 0 on
success, 1 with one line per refusal on stderr, and 2 on a usage error. The two calls are
those of ADR-061 decision 51, and ``aiopsctl`` starts the console script as a program, not
an interpreter.
"""

from __future__ import annotations

import sys

from . import _manifest

#: USAGE is the line that a usage error prints after its reason.
USAGE = "usage: aiops-sdk manifest [--out FILE] [DIR]"


class UsageError(ValueError):
    """UsageError is a command line that the command does not know."""


def main(argv: list[str] | None = None) -> int:
    """main runs one command of aiops-sdk and returns its exit code."""
    arguments = list(sys.argv[1:] if argv is None else argv)
    try:
        out, directory = _parse(arguments)
    except UsageError as e:
        print(f"aiops-sdk: {e}", file=sys.stderr)
        print(USAGE, file=sys.stderr)
        return 2
    try:
        _manifest.write(directory, out)
    except _manifest.ManifestError as e:
        for line in e.lines:
            print(f"aiops-sdk: {line}", file=sys.stderr)
        return 1
    except OSError as e:
        print(f"aiops-sdk: {e}", file=sys.stderr)
        return 1
    return 0


def _parse(arguments: list[str]) -> tuple[str | None, str]:
    """_parse returns the file of --out, or None, and the plugin directory."""
    if not arguments or arguments[0] != "manifest":
        raise UsageError(f"no such command: {arguments[0] if arguments else 'nothing'}")
    out, directory = None, None
    rest = arguments[1:]
    while rest:
        argument = rest.pop(0)
        if argument == "--out":
            if out is not None:
                raise UsageError("--out is given once")
            if not rest:
                raise UsageError("--out takes the file to write")
            out = rest.pop(0)
        elif argument.startswith("-"):
            raise UsageError(f"no such flag: {argument}")
        elif directory is not None:
            raise UsageError(f"one plugin directory is given, not two: {directory} and {argument}")
        else:
            directory = argument
    return out, directory if directory is not None else "."
