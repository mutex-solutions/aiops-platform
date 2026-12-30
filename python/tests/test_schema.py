# SPDX-License-Identifier: Apache-2.0
"""The configSchema derived from a config class (ADR-048 decision 35; lane M4).

A plugin has at most one config class, a dataclass, and its schema is JSON Schema 2020-12
derived by the SDK itself: the type map of ADR-048 decision 35, a scalar default written
as ``default``, and the two markers ``Volatile[T]`` and ``Tenant[T]``. Any other
annotation is refused, and the one file ``sdk/plugin/testdata/derivation.json`` holds the
cases that the SDK's derivation and the Go one of ``sdk/plugin`` both read, so the two
cannot drift on a type that both have (G4-D33).
"""

from __future__ import annotations

import dataclasses
import json
from pathlib import Path
from typing import Any

import pytest

#: The reason of every mark here, which make check lists and counts (ADR-063 decision 29).
ROOT = Path(__file__).resolve().parents[2]
DERIVATION = json.loads((ROOT / "sdk" / "plugin" / "testdata" / "derivation.json").read_text())
CASES = {case["name"]: case for case in DERIVATION["cases"]}


def schema():
    """schema returns the module that derives the schema."""
    from aiops_sdk import _schema

    return _schema


def config(fields: list[tuple]) -> type:
    """config returns a config class of the fields given, as dataclasses makes one.

    A field is a pair of its name and its type, or a triple that adds the default, so the
    annotation is the object itself and not a name that a module has to hold.
    """
    made = []
    for spec in fields:
        if len(spec) == 2 or isinstance(spec[2], dataclasses.Field):
            made.append(spec)
        else:
            name, annotation, default = spec
            made.append((name, annotation, dataclasses.field(default=default)))
    return dataclasses.make_dataclass("Config", made, frozen=True)


def classes():
    """classes returns the config class of each case of the shared file."""
    from aiops_sdk import Tenant, Volatile

    note = config([("note", str)])
    return {
        "bool": config([("value", bool)]),
        "dataclass": config([("value", note)]),
        "float": config([("value", float)]),
        "int": config([("value", int)]),
        "list": config([("value", list[str])]),
        "map": config([("value", dict[str, str])]),
        "str": config([("value", str)]),
        "tenant": config([("value", Tenant[str])]),
        "volatile": config([("value", Volatile[str])]),
    }


@pytest.mark.parametrize("name", sorted(CASES), ids=sorted(CASES))
def test_the_case_of_the_shared_file_is_the_schema_of_its_class(name):
    """Each case of sdk/plugin/testdata/derivation.json is the schema of the same class."""
    assert schema().derive(classes()[name]) == CASES[name]["schema"]


def test_the_shared_file_holds_each_type_of_the_map():
    """The shared file names every type of the map of ADR-048 decision 35 and no other."""
    assert sorted(CASES) == sorted(classes())
    assert DERIVATION["version"] == 1


def test_a_plugin_that_names_no_config_takes_the_closed_empty_object():
    """No config class gives the closed empty object, never the schema every value takes."""
    empty = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "type": "object",
        "properties": {},
        "additionalProperties": False,
    }
    assert schema().derive(None) == empty
    assert schema().derive(config([])) == empty


def test_only_a_scalar_default_is_written():
    """A bool, an int, a float and a str default are written; no other default is."""
    _schema = schema()

    Config = dataclasses.make_dataclass(
        "Config",
        [
            ("flag", bool, dataclasses.field(default=True)),
            ("count", int, dataclasses.field(default=3)),
            ("ratio", float, dataclasses.field(default=1.5)),
            ("text", str, dataclasses.field(default="x")),
            ("items", list[str], dataclasses.field(default_factory=list)),
            ("table", dict[str, str], dataclasses.field(default_factory=dict)),
        ],
    )
    properties = _schema.derive(Config)["properties"]
    assert properties["flag"] == {"type": "boolean", "default": True}
    assert properties["count"] == {"type": "integer", "default": 3}
    assert properties["ratio"] == {"type": "number", "default": 1.5}
    assert properties["text"] == {"type": "string", "default": "x"}
    assert properties["items"] == {"type": "array", "items": {"type": "string"}}
    assert properties["table"] == {"type": "object", "additionalProperties": {"type": "string"}}


def test_the_two_markers_mark_the_field():
    """Volatile marks a field volatile, and Tenant marks it tenant and volatile."""
    _schema = schema()
    from aiops_sdk import Tenant, Volatile

    marked = config(
        [
            ("plain", str, ""),
            ("volatile", Volatile[str], ""),
            ("tenant", Tenant[str], ""),
            ("listed", Volatile[list[str]], dataclasses.field(default_factory=list)),
        ]
    )
    properties = _schema.derive(marked)["properties"]
    assert properties["plain"] == {"type": "string", "default": ""}
    assert properties["volatile"] == {"type": "string", "default": "", "x-aiops-volatile": True}
    assert properties["tenant"] == {
        "type": "string",
        "default": "",
        "x-aiops-volatile": True,
        "x-aiops-tenant": True,
    }
    assert properties["listed"] == {
        "type": "array",
        "items": {"type": "string"},
        "x-aiops-volatile": True,
    }
    assert _schema.volatile(marked)
    assert _schema.volatile(None) is False
    assert _schema.volatile_paths(marked) == (("listed",), ("tenant",), ("volatile",))


def test_a_nested_marker_is_found_where_the_subschema_stands():
    """A marker below a list or a nested class is at the path that the subschema names."""
    _schema = schema()
    from aiops_sdk import Volatile

    inner = config([("url", Volatile[str], "")])
    outer = config(
        [
            ("inner", inner, dataclasses.field(default_factory=inner)),
            ("many", list[inner], dataclasses.field(default_factory=list)),
        ]
    )
    assert _schema.volatile_paths(outer) == (("inner", "url"), ("many", "*", "url"))
    assert _schema.derive(outer)["properties"]["inner"]["properties"]["url"] == {
        "type": "string",
        "default": "",
        "x-aiops-volatile": True,
    }


def test_field_metadata_annotates_the_schema_without_changing_decoding():
    """Manager help and secret metadata belong to each field, including nested fields."""
    from aiops_sdk import Volatile

    _schema = schema()
    inner = config(
        [
            ("alias", str, dataclasses.field(metadata={"title": "Alias", "description": "", "unrelated": None})),
            ("token", Volatile[str], dataclasses.field(metadata={"x-aiops-secret": True})),
        ]
    )
    outer = config([("accounts", list[inner], dataclasses.field(metadata={"description": "Remote accounts"}))])
    accounts = _schema.derive(outer)["properties"]["accounts"]
    assert accounts["description"] == "Remote accounts"
    assert accounts["items"]["properties"] == {
        "alias": {"type": "string", "title": "Alias", "description": ""},
        "token": {"type": "string", "x-aiops-secret": True, "x-aiops-volatile": True},
    }
    assert _schema.volatile_paths(outer) == (("accounts", "*", "token"),)
    decoded = _schema.decode(outer, {"accounts": [{"alias": "test", "token": "resolved"}]})
    assert decoded == outer(accounts=[inner(alias="test", token="resolved")])


@pytest.mark.parametrize(
    "annotation, key, value",
    [
        (str, "title", True),
        (str, "description", None),
        (str, "x-aiops-secret", False),
        (str, "x-aiops-secret", None),
        (str, "x-aiops-secret", 1),
        (str, "x-aiops-secret", "true"),
        (int, "x-aiops-secret", True),
        (list[str], "x-aiops-secret", True),
    ],
)
def test_bad_field_metadata_names_the_path_and_keyword(annotation, key, value):
    """Invalid metadata is refused before it reaches the manifest, at the annotated field."""
    _schema = schema()
    inner = config([("value", annotation, dataclasses.field(metadata={key: value}))])
    with pytest.raises(_schema.SchemaError, match=rf"config\.inner\.value: {key}"):
        _schema.derive(config([("inner", inner)]))


#: REFUSALS name each annotation that the map refuses (ADR-048 decision 35).
REFUSALS = (
    "a mapping keyed by an int",
    "any",
    "bare list",
    "non-dataclass",
    "optional",
    "self-holding",
    "self-holding inside a list",
    "set",
    "tenant of a union",
    "tuple",
    "union",
    "volatile of a tuple",
)


def refused(name):
    """refused returns a config class of one field of the annotation that its name gives."""
    from aiops_sdk import Tenant, Volatile

    class NotADataclass:
        value = ""

    def one(annotation):
        return dataclasses.make_dataclass("Refused", [("value", annotation, dataclasses.field(default=None))])

    holding = dataclasses.make_dataclass("Holding", [("value", str, dataclasses.field(default=""))])
    holding.__annotations__["value"] = holding
    inside = dataclasses.make_dataclass(
        "Inside",
        [("more", list[holding], dataclasses.field(default_factory=list))],
    )
    return one(
        {
            "a mapping keyed by an int": dict[int, str],
            "any": Any,
            "bare list": list,
            "non-dataclass": NotADataclass,
            "optional": str | None,
            "self-holding": holding,
            "self-holding inside a list": inside,
            "set": set[str],
            "tenant of a union": Tenant[int | str],
            "tuple": tuple[str, str],
            "union": int | str,
            "volatile of a tuple": Volatile[tuple[int, int]],
        }[name]
    )


@pytest.mark.parametrize("name", REFUSALS)
def test_the_map_refuses_what_it_does_not_name(name):
    """A union, an optional type, Any, a tuple, a set, a non-dataclass and a self-holding class are refused."""
    with pytest.raises(schema().SchemaError) as refused_error:
        schema().derive(refused(name))
    assert "config.value" in str(refused_error.value)


def test_an_annotation_that_raises_is_a_schema_error_naming_class_and_path():
    """An annotation string that raises while resolving is a SchemaError naming class and path."""
    for annotation in ("1/0", "1 +"):
        Broken = dataclasses.make_dataclass(
            "Broken", [("value", annotation, dataclasses.field(default=None))]
        )
        with pytest.raises(schema().SchemaError) as refused:
            schema().derive(Broken)
        assert "config" in str(refused.value)
        assert "Broken" in str(refused.value)
