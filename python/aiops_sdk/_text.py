# SPDX-License-Identifier: Apache-2.0
"""The text of the protocol: what "not valid UTF-8" means for a Python str (ADR-041
decisions 10 and 19 and their additions of 2026-12-02 and 2026-12-03; G4-D18).

A `str` cannot be encoded as UTF-8 in one way alone: a lone surrogate. `serve()` refuses
such a value locally, before it builds the frame, with an error that names the field; in
the text of a status each lone surrogate becomes U+FFFD instead, as gRPC does for the
message of a status, so the frame is sent and the session stays or ends as its code says.
Bytes read from the wire decode strictly.
"""

from __future__ import annotations

_SURROGATES = range(0xD800, 0xE000)


class Utf8Error(Exception):
    """A str of a field that is not valid UTF-8; its text names the field."""


def check(field: str, value: str) -> str:
    """check refuses value, the str of field, that is not valid UTF-8, and returns it."""
    try:
        value.encode("utf-8")
    except UnicodeEncodeError:
        raise Utf8Error(f"the field {field} is not valid UTF-8") from None
    return value


def check_message(msg, prefix: str = "") -> None:
    """check_message refuses each str field of msg, and of each message it holds, that is not valid UTF-8."""
    for f, value in msg.ListFields():
        name = prefix + f.full_name
        if f.type == f.TYPE_STRING:
            for x in value if f.is_repeated else (value,):
                check(name, x)
        elif f.type == f.TYPE_MESSAGE and f.message_type.GetOptions().map_entry:
            key, val = f.message_type.fields_by_name["key"], f.message_type.fields_by_name["value"]
            for k, v in value.items():
                if key.type == key.TYPE_STRING:
                    check(name, k)
                if val.type == val.TYPE_STRING:
                    check(name, v)
                elif val.type == val.TYPE_MESSAGE:
                    check_message(v, prefix)
        elif f.type == f.TYPE_MESSAGE:
            for x in value if f.is_repeated else (value,):
                check_message(x, prefix)


def status(text: str) -> str:
    """status replaces each lone surrogate of a status text with U+FFFD."""
    if not any(ord(c) in _SURROGATES for c in text):
        return text
    return "".join("\ufffd" if ord(c) in _SURROGATES else c for c in text)


def decode(raw: bytes) -> str:
    """decode reads the bytes of a frame, strictly: bytes that are not valid UTF-8 break its form."""
    return raw.decode("utf-8")
