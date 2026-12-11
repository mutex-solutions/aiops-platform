# SPDX-License-Identifier: Apache-2.0
"""The decoder of a row's config into the config class (ADR-048 decision 35; lane M4).

The tree that reaches the SDK has been validated against the manifest's ``configSchema``
before the proxy sends it, so a refusal here is a defect of the derivation or of the
decoder, and it names the path of the key (ADR-048 decision 35). One widening holds: a
``float`` field takes an integer, as ``number`` admits one, while an ``int`` field takes
neither a float nor a boolean.
"""

from __future__ import annotations

import dataclasses

import pytest

#: The reason of every mark here, which make check lists and counts (ADR-063 decision 29).

def schema():
    """schema returns the module that derives the schema and decodes the config."""
    from aiops_sdk import _schema

    return _schema


def config(fields: list[tuple], name: str = "Config") -> type:
    """config returns a config class of the fields given: name, annotation, optional default."""
    made = []
    for spec in fields:
        if len(spec) == 2:
            made.append(spec)
        elif isinstance(spec[2], dataclasses.Field):
            made.append(spec)
        else:
            field_name, annotation, default = spec
            made.append((field_name, annotation, dataclasses.field(default=default)))
    return dataclasses.make_dataclass(name, made)


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_a_float_field_takes_an_integer():
    """A float field takes an integer, and the value it holds is a float."""
    _schema = schema()
    Config = config([("ratio", float, 0.0)])
    decoded = _schema.decode(Config, {"ratio": 3})
    assert decoded.ratio == 3.0
    assert isinstance(decoded.ratio, float)
    assert _schema.decode(Config, {"ratio": 1.5}).ratio == 1.5


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_an_int_field_takes_neither_a_float_nor_a_boolean():
    """An int field takes an integer alone, with the path of the key in the refusal."""
    _schema = schema()
    Config = config([("count", int, 0)])
    assert _schema.decode(Config, {"count": 3}).count == 3
    for refused in (3.5, True, "3", None):
        with pytest.raises(_schema.DecodeError) as error:
            _schema.decode(Config, {"count": refused})
        assert "config.count" in str(error.value)


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_a_boolean_field_takes_no_integer_and_a_string_takes_no_number():
    """A bool field takes true or false alone, and a str field takes a string alone."""
    _schema = schema()
    Config = config([("flag", bool, False), ("text", str, "")])
    assert _schema.decode(Config, {"flag": True, "text": "x"}) == Config(flag=True, text="x")
    for tree in ({"flag": 1}, {"text": 3}):
        with pytest.raises(_schema.DecodeError) as error:
            _schema.decode(Config, tree)
        assert "config." in str(error.value)


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_the_refusals_carry_the_key_path():
    """An unknown key, a wrong value and a tree that is no mapping each name the path."""
    _schema = schema()
    inner = config([("count", int, 0)], name="Inner")
    Config = config([("inner", inner, dataclasses.field(default_factory=inner)), ("tags", list[str], dataclasses.field(default_factory=list))])

    with pytest.raises(_schema.DecodeError) as error:
        _schema.decode(Config, {"extra": 1})
    assert "config.extra" in str(error.value)

    with pytest.raises(_schema.DecodeError) as error:
        _schema.decode(Config, {"inner": {"count": "three"}})
    assert "config.inner.count" in str(error.value)

    with pytest.raises(_schema.DecodeError) as error:
        _schema.decode(Config, {"tags": ["ok", 2]})
    assert "config.tags[1]" in str(error.value)

    with pytest.raises(_schema.DecodeError) as error:
        _schema.decode(Config, ["no"])
    assert "config" in str(error.value)


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_an_absent_key_takes_the_default_or_the_empty_value():
    """A key that the config leaves out takes its default, or the empty value of its type."""
    _schema = schema()
    inner = config([("count", int), ("text", str)])
    Config = config(
        [
            ("count", int),
            ("inner", inner),
            ("name", str, "a-name"),
            ("tags", list[str], dataclasses.field(default_factory=list)),
            ("table", dict[str, int], dataclasses.field(default_factory=dict)),
        ]
    )
    decoded = _schema.decode(Config, {})
    assert decoded.name == "a-name"
    assert decoded.count == 0
    assert decoded.inner == inner(count=0, text="")
    assert decoded.tags == []
    assert decoded.table == {}


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_a_mapping_of_strings_decodes_each_value():
    """A dict[str, T] field takes a mapping and decodes each value as T."""
    _schema = schema()
    Config = config([("table", dict[str, int], dataclasses.field(default_factory=dict))])
    assert _schema.decode(Config, {"table": {"a": 1, "b": 2}}).table == {"a": 1, "b": 2}
    with pytest.raises(_schema.DecodeError) as error:
        _schema.decode(Config, {"table": {"a": "one"}})
    assert "config.table.a" in str(error.value)


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_a_marked_field_decodes_to_the_value_it_holds():
    """A Volatile[T] or a Tenant[T] field holds the plain value of T."""
    _schema = schema()
    from aiops_sdk import Tenant, Volatile

    Config = config([("note", Volatile[str], ""), ("tenant", Tenant[str], "")])
    decoded = _schema.decode(Config, {"note": "a", "tenant": "b"})
    assert (decoded.note, decoded.tenant) == ("a", "b")


@pytest.mark.xfail(strict=True, reason="expectfail: M4 declarations")
def test_a_plugin_that_names_no_config_decodes_to_none():
    """A plugin with no config class takes no config, and its tree is ignored."""
    assert schema().decode(None, {"anything": [1, 2]}) is None
