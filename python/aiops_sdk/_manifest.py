# SPDX-License-Identifier: Apache-2.0
"""The manifest of a Python plugin, written from plugin.toml and the decorators.

``aiops-sdk manifest`` writes the whole of ``plugin.yaml``: the hand-written half as
``plugin.toml`` holds it, in the order of the table of ADR-048 decision 4, and then the
seven generated fields in the order of its decision 1. The bytes are fixed, because the
digest of the first message of the protocol covers them (ADR-048 decision 27; ADR-063
decision 58): one YAML document in ASCII with LF line ends, every mapping and every list
in block style, every string double-quoted, and the keys of ``requires.definitions`` and
of every mapping inside ``configSchema`` in the order of their code points, so the same
``plugin.toml``, module and SDK give the same bytes on every run.

The command checks the TOML form of each key of decision 25, the value of ``runtimes``
and what the decorators declare, and it checks no rule of the schema: step 1 of ``plugin
check`` reads the written file with the one reader, which holds the only copy of those
rules (ADR-048 decision 26).
"""

from __future__ import annotations

import importlib
import json
import sys
import tomllib
import typing
from pathlib import Path

from . import _decl, _schema
from ._wire import zz_glue

#: HEADER is the one comment line of the file: it names the command and the file it read.
HEADER = "# aiops-sdk manifest wrote this file from plugin.toml: do not edit it by hand.\n"

#: STRINGS are the keys of plugin.toml that hold one string each (ADR-048 decision 25).
STRINGS = ("manifestVersion", "id", "version", "title", "description", "license", "source", "stability", "entrypoint")

#: REQUIRED are the keys of plugin.toml that every plugin writes.
REQUIRED = ("manifestVersion", "id", "version", "title", "license", "publisher", "stability", "scope", "runtimes", "entrypoint", "python")

#: TABLES are the tables of plugin.toml that hold strings, by the keys each may hold.
TABLES = {"publisher": ("id", "name", "url"), "support": ("url", "email")}

#: LISTS are the tables of plugin.toml that hold sets of strings.
LISTS = {"capabilities": ("network", "secrets")}

#: INTEGRATION are the keys of one entry of [[integrates]] (ADR-048 decision 5).
INTEGRATION = ("system", "versions", "tested", "credential", "license")

#: DURABLE is the kind of durable state that a plugin keeps through a callback, by the
#: definition of the callback (ADR-048, its note of 2026-12-23 on the callbacks of S3).
DURABLE = {"blob": "blob", "kv": "kv", "secrets": "secretScope"}

#: PYTHON are the keys of the [python] table: the module, since the decorators carry the
#: rest (ADR-048 decisions 25 and 47).
PYTHON = ("module",)


class ManifestError(ValueError):
    """ManifestError is what the command refuses, one line each.

    Every refusal is a line of its own, so a plugin.toml that breaks three rules gives
    three lines and no file (G4-D13).
    """

    def __init__(self, *lines: str):
        self.lines = tuple(lines)
        super().__init__("\n".join(lines))


class Document(typing.NamedTuple):
    """Document is the manifest of one plugin: its fields in file order, and its bytes."""

    fields: tuple[tuple[str, object], ...]

    def document(self) -> str:
        """document returns the file that the fields make, ASCII with LF line ends."""
        out = [HEADER]
        for key, value in self.fields:
            out.extend(_field(key, value))
        return "".join(out)


def build(plugin_dir: Path | str) -> Document:
    """build reads plugin.toml and the plugin's module and returns its manifest."""
    plugin_dir = Path(plugin_dir)
    try:
        with open(plugin_dir / "plugin.toml", "rb") as f:
            toml = tomllib.load(f)
    except OSError as e:
        raise ManifestError(f"plugin.toml: {e.strerror or e}") from e
    except tomllib.TOMLDecodeError as e:
        raise ManifestError(f"plugin.toml: {e}") from e
    except UnicodeDecodeError as e:
        raise ManifestError(f"plugin.toml: {e}") from e
    refusals, values = _read_toml(toml)
    if refusals:
        raise ManifestError(*refusals)
    module = _import(plugin_dir, values["python"]["module"])
    try:
        declared = _decl.declarations(module)
    except _decl.DeclarationError as e:
        raise ManifestError(f"plugin.toml: python.module: {e}") from e
    try:
        schema = _schema.derive(declared.config)
    except _schema.SchemaError as e:
        raise ManifestError(f"plugin.toml: {e}") from e
    examples = _examples(plugin_dir)
    if examples is not None:
        schema["examples"] = examples
    fields = _fields(values, declared, schema)
    return Document(tuple(fields))


def write(plugin_dir: Path | str, out: Path | str | None = None) -> Path:
    """write builds the manifest and writes it, to DIR/plugin.yaml or to FILE."""
    plugin_dir = Path(plugin_dir)
    document = build(plugin_dir).document()
    target = Path(out) if out is not None else plugin_dir / "plugin.yaml"
    with open(target, "w", encoding="ascii", newline="\n") as f:
        f.write(document)
    return target


def _read_toml(toml: dict) -> tuple[list[str], dict]:
    """_read_toml checks the keys and the TOML forms of plugin.toml, decision 25's table."""
    refusals: list[str] = []
    for key, value in toml.items():
        if key in STRINGS or key in ("scope", "runtimes", "integrates", "python"):
            continue
        if key in TABLES or key in LISTS:
            continue
        refusals.append(f"plugin.toml: {key}: no such key: the keys of plugin.toml are those of ADR-048 decision 25")
    for key in REQUIRED:
        if key not in toml:
            refusals.append(f"plugin.toml: {key}: a manifest of code states it (ADR-048 decision 4)")
    for key in STRINGS:
        if key in toml and not isinstance(toml[key], str):
            refusals.append(f"plugin.toml: {key}: a string is a string in double quotes, not {_form(toml[key])}")
    for key in ("publisher", "support", "capabilities", "python"):
        if key in toml and not isinstance(toml[key], dict):
            refusals.append(f"plugin.toml: {key}: {key} is a table, not {_form(toml[key])}")
    if isinstance(toml.get("publisher"), dict):
        refusals.extend(_table(toml["publisher"], "publisher", TABLES["publisher"], "id"))
    if isinstance(toml.get("support"), dict):
        refusals.extend(_table(toml["support"], "support", TABLES["support"], None))
    if isinstance(toml.get("capabilities"), dict):
        for key, value in toml["capabilities"].items():
            if key not in LISTS["capabilities"]:
                refusals.append(f"plugin.toml: capabilities: {key}: no such key: it holds network and secrets")
            elif not _strings(value):
                refusals.append(f"plugin.toml: capabilities.{key}: an array of strings, not {_form(value)}")
    if isinstance(toml.get("python"), dict):
        refusals.extend(_table(toml["python"], "python", PYTHON, "module"))
    if "scope" in toml and not _strings(toml["scope"]):
        refusals.append(f"plugin.toml: scope: an array of strings, not {_form(toml['scope'])}")
    if "runtimes" in toml and not _strings(toml["runtimes"]):
        refusals.append(f"plugin.toml: runtimes: an array of strings, not {_form(toml['runtimes'])}")
    if _strings(toml.get("runtimes")) and toml["runtimes"] != ["remote"]:
        refusals.append(
            f"plugin.toml: runtimes: {toml['runtimes']}: a Python plugin is always remote, so runtimes is [\"remote\"]"
        )
    if "integrates" in toml:
        refusals.extend(_integrates(toml["integrates"]))
    return refusals, toml


def _table(table: dict, name: str, keys: tuple[str, ...], required: str | None) -> list[str]:
    """_table checks the keys of one table of plugin.toml and the strings it holds."""
    refusals = []
    for key, value in table.items():
        if key not in keys:
            refusals.append(f"plugin.toml: {name}: {key}: no such key: {name} holds {', '.join(keys)}")
        elif not isinstance(value, str):
            refusals.append(f"plugin.toml: {name}.{key}: a string, not {_form(value)}")
    if required is not None and not isinstance(table.get(required), str):
        refusals.append(f"plugin.toml: {name}.{required}: a manifest states it (ADR-048 decision 4)")
    return refusals


def _integrates(value: object) -> list[str]:
    """_integrates checks the form of the entries of [[integrates]] (ADR-048 decision 5)."""
    if not isinstance(value, list) or not all(isinstance(e, dict) for e in value):
        return [f"plugin.toml: integrates: an array of tables, not {_form(value)}"]
    refusals = []
    for i, entry in enumerate(value):
        for key, item in entry.items():
            if key not in INTEGRATION:
                refusals.append(f"plugin.toml: integrates[{i}]: {key}: no such key: an entry holds {', '.join(INTEGRATION)}")
            elif key == "tested" and not _strings(item):
                refusals.append(f"plugin.toml: integrates[{i}].tested: an array of strings, not {_form(item)}")
            elif key != "tested" and not isinstance(item, str):
                refusals.append(f"plugin.toml: integrates[{i}].{key}: a string, not {_form(item)}")
        for key in INTEGRATION[:4]:
            if key not in entry:
                refusals.append(f"plugin.toml: integrates[{i}]: {key}: an entry states it (ADR-048 decision 5)")
    return refusals


def _strings(value: object) -> bool:
    """_strings reports whether value is an array of strings."""
    return isinstance(value, list) and all(isinstance(v, str) for v in value)


def _form(value: object) -> str:
    """_form names the TOML form that a value holds, as a refusal tells it."""
    return {
        bool: "a boolean",
        int: "an integer",
        float: "a float",
        str: "a string",
        list: "an array",
        dict: "a table",
    }.get(type(value), type(value).__name__)


def _import(plugin_dir: Path, name: str) -> object:
    """_import imports the module that [python] names, with DIR first on sys.path.

    The command puts DIR, and nothing else, first on ``sys.path``, so the plugin's own
    package and a definition module of the test tree are importable without a copy
    (G4-D46).
    """
    sys.path.insert(0, str(plugin_dir))
    # Both forms of manifest import the author's code. Only plugin.yaml may be written.
    previous = sys.dont_write_bytecode
    sys.dont_write_bytecode = True
    try:
        return importlib.import_module(name)
    except KeyboardInterrupt:
        raise
    except BaseException as e:  # the module is the plugin's, and any failure is its import
        raise ManifestError(f"plugin.toml: python.module: {name} does not import: {e}") from e
    finally:
        sys.dont_write_bytecode = previous


def _examples(plugin_dir: Path) -> list | None:
    """_examples reads testdata/config/*.json, in the byte order of their names.

    They are the root examples of the configSchema, as plugingen writes them for a Go
    plugin (ADR-048 decision 35; ADR-047 decision 12). Each file is one JSON object:
    boot.ParseConfigExample refuses a duplicate key at any depth and a root that is not a
    mapping, and JSON holds no NaN or Infinity.
    """
    found = sorted((plugin_dir / "testdata" / "config").glob("*.json"), key=lambda p: p.name.encode())
    if not found:
        return None
    return [_example(path) for path in found]


def _example(path: Path) -> dict:
    """_example reads one config example as one JSON object without duplicate keys."""

    def pairs(items: list[tuple[str, object]]) -> dict:
        out = {}
        for key, value in items:
            if key in out:
                raise ValueError(f"key {json.dumps(key)} appears twice in a config mapping")
            out[key] = value
        return out

    def reject(name: str):
        raise ValueError(f"{name} is not a JSON value")

    # Match boot.MaxDepth: count the root and every value, but not map keys.
    def check_depth(node: object, depth: int = 1) -> None:
        if depth > 32:
            raise ValueError("nesting deeper than 32")
        if isinstance(node, (list, dict)):
            for child in node.values() if isinstance(node, dict) else node:
                check_depth(child, depth + 1)

    try:
        limit = 1 << 20  # boot.MaxFileBytes, before UTF-8 decoding
        with path.open("rb") as source:
            raw = source.read(limit + 1)
        if len(raw) > limit:
            raise ValueError(f"a config is larger than {limit} bytes")
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=pairs, parse_constant=reject)
        check_depth(value)
    except RecursionError as e:
        raise ManifestError(f"{path.name}: the config example does not read: nesting deeper than 32") from e
    except (OSError, ValueError) as e:
        raise ManifestError(f"{path.name}: the config example does not read: {e}") from e
    if not isinstance(value, dict):
        raise ManifestError(f"{path.name}: the config example does not read: config must be a mapping")
    return value


def _fields(values: dict, declared: _decl.Declarations, schema: dict) -> list[tuple[str, object]]:
    """_fields returns the fields of the manifest, the hand-written half then the generated.

    A set is written sorted, as decision 3 has it: scope, runtimes, the two capabilities
    and the tested versions of an integration (ADR-048 decisions 3 and 27).
    """
    fields: list[tuple[str, object]] = []
    for key in (
        "manifestVersion",
        "id",
        "version",
        "title",
        "description",
        "license",
        "publisher",
        "source",
        "support",
        "stability",
        "scope",
        "runtimes",
        "entrypoint",
        "capabilities",
        "integrates",
    ):
        if key not in values:
            continue
        value = values[key]
        if key in ("scope", "runtimes"):
            value = sorted(value)
        elif key == "capabilities":
            value = {name: sorted(value[name]) for name in ("network", "secrets") if name in value}
        elif key == "integrates":
            value = [
                {name: sorted(entry[name]) if name == "tested" else entry[name] for name in INTEGRATION if name in entry}
                for entry in value
            ]
        fields.append((key, value))
    fields.append(("uses", [{"key": use.key.name, "major": use.key.major, "as": use.kind} for use in declared.uses]))
    fields.append(("provides", []))
    registers = {(c.key.name, c.key.major) for c in declared.contributions}
    fields.append(("registers", [{"key": key, "major": major} for key, major in sorted(registers)]))
    hooks = {(listener.hook.name, listener.stage) for listener in declared.listeners}
    fields.append(("hooks", [{"hook": hook, "stage": stage} for hook, stage in sorted(hooks)]))
    fields.append(("configSchema", schema))
    kinds = {DURABLE[use.definition.name] for use in declared.uses if use.definition.name in DURABLE}
    fields.append(("durable", [{"kind": kind} for kind in sorted(kinds)]))
    versions: dict[str, dict[int, int]] = {}
    for definition in declared.definitions:
        versions.setdefault(definition.name, {})[definition.major] = definition.minor
    fields.append(
        (
            "requires",
            {
                "remoteProtocol": sorted(set(zz_glue.MAJORS)),
                "definitions": {
                    name: [f"{major}.{versions[name][major]}" for major in sorted(versions[name])]
                    for name in sorted(versions)
                },
            },
        )
    )
    return fields


# The closed shape of the file: one key or one entry to a line, two spaces a level.

#: INT64 are the bounds of an integer that decision 27 writes.
INT64_MIN = -(2**63)
INT64_MAX = 2**63 - 1


def _field(key: str, value: object) -> list[str]:
    """_field renders one top-level field of the file."""
    if key == "publisher":
        return _mapping(key, {k: value[k] for k in ("id", "name", "url") if k in value})
    if key == "support":
        return _mapping(key, {k: value[k] for k in ("url", "email") if k in value})
    if key == "capabilities":
        return _mapping(key, {k: value[k] for k in ("network", "secrets") if k in value})
    if key == "integrates":
        return _list(key, [{k: entry[k] for k in INTEGRATION if k in entry} for entry in value])
    if key in ("uses", "registers", "hooks"):
        return _list(key, value)
    if key == "configSchema":
        if not value:
            return [f"{key}: {{}}\n"]
        out = [f"{key}:\n"]
        for name in sorted(value, key=_codes):
            out.extend(_data(name, value[name], "  ", path=f"{key}.{name}"))
        return out
    if key == "requires":
        out = [f"{key}:\n"]
        if "pluginApi" in value:
            out.append(f'  pluginApi: {_scalar(value["pluginApi"], f"{key}.pluginApi")}\n')
        out.append("  remoteProtocol:\n")
        out.extend(f"    - {_scalar(major, f'{key}.remoteProtocol[{i}]')}\n" for i, major in enumerate(value["remoteProtocol"]))
        if not value["definitions"]:
            out.append("  definitions: {}\n")
        else:
            out.append("  definitions:\n")
            for name, majors in value["definitions"].items():
                out.append(f"    {_quoted(name, f'{key}.definitions')}:\n")
                out.extend(f"      - {_scalar(major, f'{key}.definitions.{name}[{i}]')}\n" for i, major in enumerate(majors))
        return out
    if isinstance(value, list):
        return _list(key, value)
    return [f"{key}: {_scalar(value, key)}\n"]


def _mapping(key: str, value: dict) -> list[str]:
    """_mapping renders a mapping of the schema's own fields, its keys plain."""
    if not value:
        return [f"{key}: {{}}\n"]
    out = [f"{key}:\n"]
    for name, item in value.items():
        out.extend(_entry(name, item, 1, f"{key}.{name}"))
    return out


def _entry(name: str, value: object, level: int, path: str) -> list[str]:
    """_entry renders one key of a mapping of the schema's own fields."""
    pad = "  " * level
    if isinstance(value, dict):
        if not value:
            return [f"{pad}{name}: {{}}\n"]
        out = [f"{pad}{name}:\n"]
        for name_in, item in value.items():
            out.extend(_entry(name_in, item, level + 1, f"{path}.{name_in}"))
        return out
    if isinstance(value, list):
        return _list(name, value, pad, path)
    return [f"{pad}{name}: {_scalar(value, path)}\n"]


def _list(key: str, value: list, pad: str = "", path: str | None = None) -> list[str]:
    """_list renders a list of scalars or of tables, one entry to a line."""
    path = key if path is None else path
    if not value:
        return [f"{pad}{key}: []\n"]
    out = [f"{pad}{key}:\n"]
    for i, item in enumerate(value):
        if isinstance(item, dict):
            out.extend(_table_entry(item, pad + "  ", f"{path}[{i}]"))
        else:
            out.append(f"{pad}  - {_scalar(item, f'{path}[{i}]')}\n")
    return out


def _table_entry(entry: dict, pad: str, path: str) -> list[str]:
    """_table_entry renders one entry of a list of tables, its keys in their order."""
    out = []
    for i, (name, value) in enumerate(entry.items()):
        lead = "- " if i == 0 else "  "
        if isinstance(value, list):
            if not value:
                out.append(f"{pad}{lead}{name}: []\n")
            else:
                out.append(f"{pad}{lead}{name}:\n")
                out.extend(f"{pad}    - {_scalar(item, f'{path}.{name}[{j}]')}\n" for j, item in enumerate(value))
        else:
            out.append(f"{pad}{lead}{name}: {_scalar(value, f'{path}.{name}')}\n")
    return out


# The configSchema holds data: every key under it is quoted, in the order of its code
# points, and its examples are config trees of mappings, lists and scalars.


def _data(name: str, value: object, pad: str, path: str) -> list[str]:
    """_data renders one key of a mapping inside configSchema, its key quoted."""
    head = pad + _quoted(name, path)
    if isinstance(value, dict) and value:
        out = [head + ":\n"]
        for key in sorted(value, key=_codes):
            out.extend(_data(key, value[key], pad + "  ", path=f"{path}.{key}"))
        return out
    if isinstance(value, list) and value:
        out = [head + ":\n"]
        for i, item in enumerate(value):
            out.extend(_data_value(item, pad + "  ", path=f"{path}[{i}]"))
        return out
    if isinstance(value, dict):
        return [head + ": {}\n"]
    if isinstance(value, list):
        return [head + ": []\n"]
    return [head + ": " + _scalar(value, path) + "\n"]


def _data_value(value: object, pad: str, path: str) -> list[str]:
    """_data_value renders one entry of a list inside configSchema at its dash indent."""
    if isinstance(value, dict) and value:
        lines = []
        for key in sorted(value, key=_codes):
            lines.extend(_data(key, value[key], pad + "  ", f"{path}.{key}"))
        lines[0] = pad + "- " + lines[0][len(pad) + 2 :]
        return lines
    if isinstance(value, list) and value:
        lines = []
        for i, item in enumerate(value):
            lines.extend(_data_value(item, pad + "  ", f"{path}[{i}]"))
        lines[0] = pad + "- " + lines[0][len(pad) + 2 :]
        return lines
    if isinstance(value, dict):
        return [f"{pad}- {{}}\n"]
    if isinstance(value, list):
        return [f"{pad}- []\n"]
    return [f"{pad}- {_scalar(value, path)}\n"]


def _scalar(value: object, path: str) -> str:
    """_scalar renders one scalar of the closed shape (ADR-048 decision 27)."""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, int):
        if not INT64_MIN <= value <= INT64_MAX:
            raise ManifestError(f"plugin.toml: {path}: an integer fits 64 bits (int64), not {value}")
        return f"{value}"
    if isinstance(value, float):
        if value != value or value in (float("inf"), float("-inf")):
            raise ManifestError(f"plugin.toml: a float of a configSchema is finite, not {value}")
        text = repr(value)
        return text if "." in text or "e" in text else text + ".0"
    if isinstance(value, str):
        return _quoted(value, path)
    raise ManifestError(f"plugin.toml: {value!r}: no field of plugin.yaml takes this value")


def _quoted(value: str, path: str) -> str:
    """_quoted renders a string double-quoted, with the escapes of ADR-048 decision 27."""
    out = ['"']
    for ch in value:
        if 0xD800 <= ord(ch) <= 0xDFFF:
            raise ManifestError(
                f"plugin.toml: {path}: a string holds a lone surrogate, which plugin.yaml cannot write (ADR-048 decision 27)"
            )
        if ch == '"':
            out.append('\\"')
        elif ch == "\\":
            out.append("\\\\")
        elif " " <= ch <= "~":
            out.append(ch)
        elif ord(ch) <= 0xFFFF:
            out.append(f"\\u{ord(ch):04x}")
        else:
            out.append(f"\\U{ord(ch):08x}")
    out.append('"')
    return "".join(out)


def _codes(name: str) -> bytes:
    """_codes is the code point order of the keys of a data mapping (decision 27)."""
    return name.encode("utf-8", "surrogatepass")
