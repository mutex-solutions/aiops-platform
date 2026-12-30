# SPDX-License-Identifier: Apache-2.0
"""The config type in its schema and its decoder (ADR-048 decision 35).

A Python plugin declares its config as one dataclass, and this module turns it into the
``configSchema`` of the plugin's manifest and decodes a row's config into it. Both use the
one type map of ADR-048 decision 35 and the standard library alone, so the derivation
takes no schema library (ADR-048 decision 26) and the decoder refuses what the schema
refuses:

- a union, an optional type, ``Any``, a tuple, a set, a class that is not a dataclass and
  a class that holds itself are refused, since no row of the map names them;
- a ``float`` field takes an integer, as ``number`` admits one, while an ``int`` field
  takes neither a float nor a boolean (ADR-048 decision 35; sdk/plugin/validate.go:42-44);
- ``Volatile[T]`` writes the schema of ``T`` marked ``x-aiops-volatile``, and
  ``Tenant[T]`` marks it ``x-aiops-tenant`` and ``x-aiops-volatile``, since every
  tenant-writable field is volatile (ADR-048 decisions 9 and 35).

Use ``dataclasses.field(metadata={"title": "…", "description": "…"})`` for help on a
field, and ``metadata={"x-aiops-secret": True}`` to mark a string field for secret
references in the manager (ADR-073 decision 14). These annotations do not change decoding.

The cases that both derivations share stand in ``sdk/plugin/testdata/derivation.json``,
which the Go test of ``sdk/plugin`` and ``python/tests/test_schema.py`` both read, so the
two cannot drift on a type that both have (G4-D33).
"""

from __future__ import annotations

import dataclasses
import types
import typing

#: The dialect of every derived schema: JSON Schema 2020-12 (ADR-048 decision 9).
DIALECT = "https://json-schema.org/draft/2020-12/schema"

#: The two annotation keywords on the subschema of a field (ADR-048 decision 9).
VOLATILE = "x-aiops-volatile"
TENANT = "x-aiops-tenant"

#: The annotation for a field that takes a secret reference in the manager (ADR-073 decision 14).
SECRET = "x-aiops-secret"

T = typing.TypeVar("T")


class Volatile(typing.Generic[T]):
    """Volatile marks a field whose committed change is handed to the contribution.

    It stands in place of ``T`` as the annotation of a field and writes the schema of
    ``T`` marked ``x-aiops-volatile``. It carries no value of its own: a decoded field
    holds the plain ``T`` (ADR-048 decisions 9, 35 and 49; ADR-063 decision 49).
    """


class Tenant(typing.Generic[T]):
    """Tenant marks a field that a tenant may write.

    It stands in place of ``T`` as the annotation of a field and writes both
    ``x-aiops-tenant`` and ``x-aiops-volatile``, since every tenant-writable field is
    volatile (ADR-048 decision 35).
    """


class SchemaError(ValueError):
    """SchemaError is a config type outside the map of ADR-048 decision 35."""


class DecodeError(ValueError):
    """DecodeError is a config that the class does not take, with the path of the key."""


def derive(config: type | None) -> dict:
    """derive returns the configSchema of the config class, at the root of the document.

    ``None`` is the config of a plugin that names no class: the closed empty object that
    plugin.Define derives from an empty struct, never ``{}`` (ADR-048 decision 35).
    """
    if config is None:
        return {"$schema": DIALECT, "type": "object", "properties": {}, "additionalProperties": False}
    return {"$schema": DIALECT, **_schema_of(config, "config", ())}


def volatile(config: type | None) -> bool:
    """volatile reports whether the class holds a Volatile or a Tenant field."""
    return bool(volatile_paths(config))


def volatile_paths(config: type | None) -> tuple[tuple[str, ...], ...]:
    """volatile_paths returns the path of each marked field, sorted, as lists of keys.

    The segment ``*`` stands for any list index or mapping key, the shape that
    ``plugin.Describe`` gives in Go (ADR-059 decision 44): the paths of the subschemas
    marked ``x-aiops-volatile``.
    """
    if config is None:
        return ()
    paths: list[tuple[str, ...]] = []
    _paths(config, (), paths)
    return tuple(sorted(paths))


def decode(config: type | None, tree: object, path: str = "config") -> object:
    """decode builds the config class from the JSON value of a row's config.

    It refuses a key that the class does not hold and a value of another type, naming the
    path of the key. ``config`` is ``None`` for a plugin that names no class, and then the
    tree is ignored (ADR-048 decision 35; ADR-041 decision 31).
    """
    if config is None:
        return None
    return _decode(config, tree, path, ())


def _marker(annotation: object) -> tuple[object, tuple[tuple[str, bool], ...]] | None:
    """_marker returns the annotation under a marker and the keywords that it adds."""
    origin = typing.get_origin(annotation)
    if origin is Volatile:
        return typing.get_args(annotation)[0], ((VOLATILE, True),)
    if origin is Tenant:
        return typing.get_args(annotation)[0], ((VOLATILE, True), (TENANT, True))
    return None


def _schema_of(annotation: object, path: str, open: tuple[type, ...]) -> dict:
    """_schema_of returns the schema of one annotation: its row of the type map."""
    marked = _marker(annotation)
    if marked is not None:
        inner, marks = marked
        schema = _schema_of(inner, path, open)
        for key, value in marks:
            schema[key] = value
        return schema
    if annotation is bool:
        return {"type": "boolean"}
    if annotation is int:
        return {"type": "integer"}
    if annotation is float:
        return {"type": "number"}
    if annotation is str:
        return {"type": "string"}
    if isinstance(annotation, types.UnionType) or typing.get_origin(annotation) is typing.Union:
        raise SchemaError(f"{path}: a union or an optional type is not a type of the map of ADR-048 decision 35")
    if annotation is typing.Any:
        raise SchemaError(f"{path}: Any is not a type of the map of ADR-048 decision 35")
    origin, args = typing.get_origin(annotation), typing.get_args(annotation)
    if origin is not None:
        if origin is list and args:
            return {"type": "array", "items": _schema_of(args[0], path + "[]", open)}
        if origin is dict and len(args) == 2:
            if args[0] is not str:
                raise SchemaError(f"{path}: a mapping key must be a string, not {_name(args[0])}")
            return {"type": "object", "additionalProperties": _schema_of(args[1], path + ".*", open)}
        raise SchemaError(f"{path}: {_name(annotation)} is not a type of the map of ADR-048 decision 35")
    if annotation in (list, dict, tuple, set, frozenset):
        raise SchemaError(f"{path}: {annotation.__name__} needs its element type, as in {annotation.__name__}[...]")
    if isinstance(annotation, type) and dataclasses.is_dataclass(annotation):
        return _class_schema(annotation, path, open)
    raise SchemaError(f"{path}: {_name(annotation)} is not a type of the map of ADR-048 decision 35")


def _class_schema(config: type, path: str, open: tuple[type, ...]) -> dict:
    """_class_schema returns the schema of a dataclass, refusing a class that holds itself.

    A field whose default is a bool, an int, a float or a str writes it as ``default``,
    as the Go derivation gives the tag to a scalar field alone; no other default is
    written, and no keyword makes a key required (ADR-048 decision 35).
    """
    if config in open:
        raise SchemaError(f"{path}: {config.__name__} holds itself, and no config type is recursive")
    open += (config,)
    properties = {}
    for field, annotation in _fields(config, path):
        field_path = f"{path}.{field.name}"
        schema = _schema_of(annotation, field_path, open)
        default = field.default
        if isinstance(default, (bool, int, float, str)) and default is not dataclasses.MISSING:
            schema["default"] = default
        for key in ("title", "description"):
            if key in field.metadata:
                value = field.metadata[key]
                if not isinstance(value, str):
                    raise SchemaError(f"{field_path}: {key} must be a string")
                schema[key] = value
        if SECRET in field.metadata:
            if field.metadata[SECRET] is not True:
                raise SchemaError(f"{field_path}: {SECRET} must be true")
            if schema["type"] != "string":
                raise SchemaError(f"{field_path}: {SECRET} marks only a string field")
            schema[SECRET] = True
        properties[field.name] = schema
    return {"type": "object", "properties": properties, "additionalProperties": False}


def _fields(config: type, path: str) -> list[tuple[dataclasses.Field, object]]:
    """_fields returns each field of the class and its annotation, in the order declared."""
    hints = _hints(config, path)
    return [(field, hints[field.name]) for field in dataclasses.fields(config)]


def _hints(config: type, path: str) -> dict[str, object]:
    """_hints resolves the annotations of the class through the module that declares it."""
    try:
        return typing.get_type_hints(config)
    except Exception as e:
        raise SchemaError(f"{path}: the annotations of {config.__name__} do not resolve: {e}") from e


def _name(annotation: object) -> str:
    """_name returns the name that a refusal gives an annotation."""
    if annotation is None or annotation is type(None):
        return "None"
    if isinstance(annotation, type):
        return annotation.__name__
    return repr(annotation)


def _paths(annotation: object, path: tuple[str, ...], out: list[tuple[str, ...]]) -> None:
    """_paths records the path of each marker under the annotation, in order."""
    marked = _marker(annotation)
    if marked is not None:
        out.append(path)
        _paths(marked[0], path, out)
        return
    origin, args = typing.get_origin(annotation), typing.get_args(annotation)
    if origin is list and args:
        _paths(args[0], path + ("*",), out)
    elif origin is dict and len(args) == 2:
        _paths(args[1], path + ("*",), out)
    elif isinstance(annotation, type) and dataclasses.is_dataclass(annotation):
        for field, inner in _fields(annotation, "config"):
            _paths(inner, path + (field.name,), out)


def _decode(annotation: object, tree: object, path: str, open: tuple[type, ...]) -> object:
    """_decode returns the value of tree as the annotation, or refuses it with its path."""
    marked = _marker(annotation)
    if marked is not None:
        return _decode(marked[0], tree, path, open)
    if annotation is bool:
        if not isinstance(tree, bool):
            raise DecodeError(f"at {path}: {_show(tree)} is not a boolean")
        return tree
    if annotation is int:
        if isinstance(tree, bool) or not isinstance(tree, int):
            raise DecodeError(f"at {path}: {_show(tree)} is not an integer")
        return tree
    if annotation is float:
        if isinstance(tree, bool) or not isinstance(tree, (int, float)):
            raise DecodeError(f"at {path}: {_show(tree)} is not a number")
        try:
            return float(tree)
        except OverflowError as e:
            raise DecodeError(f"at {path}: {_show(tree)} is not a number that fits a float") from e
    if annotation is str:
        if not isinstance(tree, str):
            raise DecodeError(f"at {path}: {_show(tree)} is not a string")
        return tree
    origin, args = typing.get_origin(annotation), typing.get_args(annotation)
    if origin is list and args:
        if not isinstance(tree, list):
            raise DecodeError(f"at {path}: {_show(tree)} is not a list")
        return [_decode(args[0], item, f"{path}[{i}]", open) for i, item in enumerate(tree)]
    if origin is dict and len(args) == 2:
        if not isinstance(tree, dict):
            raise DecodeError(f"at {path}: {_show(tree)} is not a mapping")
        out = {}
        for key, value in tree.items():
            if not isinstance(key, str):
                raise DecodeError(f"at {path}: a mapping key must be a string, not {_show(key)}")
            out[key] = _decode(args[1], value, f"{path}.{key}", open)
        return out
    if isinstance(annotation, type) and dataclasses.is_dataclass(annotation):
        return _class_value(annotation, tree, path, open)
    raise SchemaError(f"{path}: {_name(annotation)} is not a type of the map of ADR-048 decision 35")


def _class_value(config: type, tree: object, path: str, open: tuple[type, ...]) -> object:
    """_class_value builds the class from a mapping, taking each absent field's value."""
    if not isinstance(tree, dict):
        raise DecodeError(f"at {path}: {_show(tree)} is not a mapping")
    if config in open:
        raise DecodeError(f"at {path}: {config.__name__} holds itself, and no config type is recursive")
    open += (config,)
    hints = _hints(config, path)
    fields = {f.name: f for f in dataclasses.fields(config)}
    for key in tree:
        if key not in fields:
            raise DecodeError(f"at {path}.{key}: the config class holds no {key!r}")
    values = {}
    for name, field in fields.items():
        if name in tree:
            values[name] = _decode(hints[name], tree[name], f"{path}.{name}", open)
        else:
            values[name] = _absent(field, hints[name], f"{path}.{name}", open)
    return config(**values)


def _absent(field: dataclasses.Field, annotation: object, path: str, open: tuple[type, ...]) -> object:
    """_absent returns the value of a field that the config left out.

    A field takes its default, the one its factory gives, or else the empty value of its
    type (ADR-048 decision 35: no keyword makes a key required).
    """
    if field.default is not dataclasses.MISSING:
        return field.default
    if field.default_factory is not dataclasses.MISSING:  # type: ignore[misc]
        return field.default_factory()
    return _zero(annotation, path, open)


def _zero(annotation: object, path: str, open: tuple[type, ...]) -> object:
    """_zero returns the empty value of a type, as a key that the config leaves out takes."""
    marked = _marker(annotation)
    if marked is not None:
        return _zero(marked[0], path, open)
    origin, args = typing.get_origin(annotation), typing.get_args(annotation)
    if origin is list:
        return []
    if origin is dict:
        return {}
    if isinstance(annotation, type) and dataclasses.is_dataclass(annotation):
        return _class_value(annotation, {}, path, open)
    kind = _schema_of(annotation, path, open)["type"]
    return {"boolean": False, "integer": 0, "number": 0.0, "string": ""}[kind]


def _show(value: object) -> str:
    """_show returns a JSON value as a refusal names it."""
    if isinstance(value, bool):
        return "true" if value else "false"
    if value is None:
        return "null"
    if isinstance(value, str):
        return repr(value)
    if isinstance(value, list):
        return "a list"
    if isinstance(value, dict):
        return "a mapping"
    return repr(value)
