# SPDX-License-Identifier: Apache-2.0
"""The manifest written from plugin.toml and the decorators (lane M4).

``aiops-sdk manifest`` writes the whole of ``plugin.yaml`` (ADR-048 decisions 25 to 27 and
36; ADR-041 decision 29; G4-D13 and G4-D46): the hand-written half as ``plugin.toml``
holds it, then the seven generated fields, in the closed shape whose bytes the digest of
the first message covers. The cases here hold the keys and the TOML forms that the command
reads and refuses, the order and the bytes of the file, the fields that the decorators
make, the command line, and the corpus of decision 27, whose every case is written by the
command and read back through ``aiopsctl plugin check --json``, the manifest as boot's
strict reader read it (G4-D15 and G4-D43), on the throwaway home that ``AIOPS_HOME``
names (G4-D38, its note of 2026-12-11 at ADR-048 decision 27).
"""

from __future__ import annotations

import dataclasses
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import tomllib
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
TESTS = Path(__file__).resolve().parent
PLUGINS = TESTS / "plugins"
CORPUS = TESTS / "corpus"
AGAINST = ROOT / "test" / "dist" / "distribution.yaml"

#: ORDER is the order of the whole file: the hand-written fields of decision 4, with
#: entrypoint after runtimes, then the seven generated fields of decision 1.
ORDER = (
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
    "uses",
    "provides",
    "registers",
    "hooks",
    "configSchema",
    "durable",
    "requires",
)

#: SPECIALS are the strings of decision 27 that a reader would type if they stood plain.
SPECIALS = ["yes", "no", "on", "off", "true", "null", "~", "1.0", "0755", "0x1F", "1e3", "2001-12-14", "${env:X}"]

#: The one string of decision 27 that holds each special character.
TRICKY = ' a # b: c\t"d"\\ \u00e9\nz '


def manifest():
    """manifest returns the module that writes the manifest."""
    from aiops_sdk import _manifest

    return _manifest


def declarations():
    """declarations returns the module that reads what a plugin declares."""
    from aiops_sdk import _decl

    return _decl


def schema():
    """schema returns the module that derives the configSchema."""
    from aiops_sdk import _schema

    return _schema


def majors():
    """majors returns the protocol majors that the SDK speaks."""
    from aiops_sdk._wire.zz_glue import MAJORS

    return list(MAJORS)


def console() -> Path:
    """console returns the console script that the wheel installs, aiops-sdk."""
    script = Path(sys.executable).with_name("aiops-sdk")
    assert script.exists(), f"{script}: the wheel installs the console script, so make python-env runs first"
    return script


def aiopsctl() -> str:
    """aiopsctl returns the aiopsctl of the repository, which make python builds and exports."""
    found = os.environ.get("AIOPSCTL") or shutil.which("aiopsctl")
    assert found, "AIOPSCTL names the aiopsctl that make python builds, or aiopsctl stands on PATH"
    return found


def home() -> str:
    """home returns the throwaway home that make python writes for the Python job."""
    found = os.environ.get("AIOPS_HOME")
    assert found, "AIOPS_HOME names the home that make python hands the Python job (G4-D38)"
    return found


MODULE = '''# SPDX-License-Identifier: Apache-2.0
"""The plugin of one case."""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "plug"


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
'''

TOML = '''manifestVersion = "1.0"
id = "aiops-test/{name}"
version = "0.1.0"
title = "The case {name}"
license = "Apache-2.0"
publisher = {{id = "aiops-test"}}
stability = "experimental"
scope = ["process"]
runtimes = ["remote"]
entrypoint = "python -m plugin"

[python]
module = "plugin"
'''

EVERY_KEY_TOML = '''manifestVersion = "1.0"
id = "aiops-test/ticket-connector-jira"
version = "0.4.0"
title = "Ticket connector for jira"
description = "Feeds a ticket row into jira."
license = "Apache-2.0"
source = "https://example.com/ticket-connector"
stability = "preview"
scope = ["process"]
runtimes = ["remote"]
entrypoint = "python -m plugin"

[publisher]
id = "aiops-test"
name = "The test publisher"
url = "https://example.com"

[support]
url = "https://example.com/support"
email = "support@example.com"

[capabilities]
network = ["config:/endpoint"]
secrets = ["jira-token"]

[[integrates]]
system = "jira"
versions = "9"
tested = ["9.4"]
credential = "read-only"
license = "Apache-2.0"

[python]
module = "plugin"
'''

EVERY_KEY_MODULE = MODULE.replace(
    '    name: str = "plug"',
    '    name: str = "plug"\n    endpoint: str = "https://jira.example.com"',
)

DECLARED_MODULE = '''# SPDX-License-Identifier: Apache-2.0
from dataclasses import dataclass

from aiops_sdk import contributes, listens
from aiops_sdk.defs import echoers_v0
from defs import probe_v0


@dataclass
class Config:
    name: str = "plug"


@contributes(echoers_v0.DEFINITION, needs=(probe_v0.PROBE,), config=Config)
class Echoer(echoers_v0.Echoer):
    pass


@listens(probe_v0.PROBE_SEEN, "early", wants=(probe_v0.PROBE,))
def seen(ctx):
    return None
'''


def plugin(tmp_path: Path, *, text: str, source: str = MODULE, name: str = "case") -> Path:
    """plugin writes one plugin directory of plugin.toml and its module, each named alone."""
    module = "plugin_" + name.replace("-", "_")
    directory = tmp_path / name
    directory.mkdir()
    (directory / "plugin.toml").write_text(text.replace('module = "plugin"', f'module = "{module}"'))
    (directory / f"{module}.py").write_text(source)
    return directory


def document(directory: Path) -> str:
    """document is the file that the command writes for the directory."""
    return manifest().build(directory).document()


def top_level(text: str) -> list[str]:
    """top_level returns the name of each top-level field of the file, in order."""
    out = []
    for line in text.splitlines():
        if not line or line.startswith((" ", "#", "-")):
            continue
        out.append(line.split(":")[0])
    return out


def yaml_scalar(text: str) -> object:
    """yaml_scalar reads one scalar of the closed shape of the manifest."""
    if text == "{}":
        return {}
    if text == "[]":
        return []
    if text == "true":
        return True
    if text == "false":
        return False
    if text == "null":
        return None
    if text.startswith('"'):
        assert text.endswith('"') and len(text) >= 2, text
        out = []
        i = 1
        while i < len(text) - 1:
            ch = text[i]
            if ch != "\\":
                out.append(ch)
                i += 1
                continue
            esc = text[i + 1]
            i += 2
            if esc in '"\\/':
                out.append(esc)
            elif esc in "ntrbf":
                out.append({"n": "\n", "t": "\t", "r": "\r", "b": "\b", "f": "\f"}[esc])
            elif esc == "u":
                out.append(chr(int(text[i : i + 4], 16)))
                i += 4
            elif esc == "U":
                out.append(chr(int(text[i : i + 8], 16)))
                i += 8
            else:
                raise AssertionError(f"unknown escape \\{esc}")
        return "".join(out)
    try:
        return int(text)
    except ValueError:
        return float(text)


def yaml_split(line: str) -> tuple[object, str] | None:
    """yaml_split reads one key of a mapping line, or None when the line is no mapping."""
    if line.startswith('"'):
        i = 1
        while i < len(line):
            if line[i] == "\\":
                i += 2
                continue
            if line[i] == '"':
                break
            i += 1
        if i + 1 < len(line) and line[i + 1] == ":":
            return yaml_scalar(line[: i + 1]), line[i + 2 :].strip()
        return None
    if ":" not in line:
        return None
    key, rest = line.split(":", 1)
    return key, rest.strip()


def yaml_block(lines: list[tuple[int, str]], at: int, indent: int) -> tuple[object, int]:
    """yaml_block reads a mapping or a sequence at one indent."""
    if lines[at][1].startswith("- "):
        return yaml_sequence(lines, at, indent)
    return yaml_mapping(lines, at, indent)


def yaml_value(lines: list[tuple[int, str]], at: int, indent: int, tail: str) -> tuple[object, int]:
    """yaml_value reads what follows the colon of a mapping line."""
    if tail:
        return yaml_scalar(tail), at
    if at < len(lines) and lines[at][0] > indent:
        return yaml_block(lines, at, lines[at][0])
    return None, at


def yaml_mapping(
    lines: list[tuple[int, str]], at: int, indent: int, head: str | None = None
) -> tuple[dict, int]:
    """yaml_mapping reads the keys of a mapping at one indent, one head key or more."""
    out = {}

    def entry(text: str, at: int) -> int:
        split = yaml_split(text)
        assert split is not None, text
        key, tail = split
        value, at = yaml_value(lines, at, indent, tail)
        out[key] = value
        return at

    if head is not None:
        at = entry(head, at)
    while at < len(lines) and lines[at][0] == indent and not lines[at][1].startswith("- "):
        text = lines[at][1]
        at += 1
        at = entry(text, at)
    return out, at


def yaml_sequence(
    lines: list[tuple[int, str]], at: int, indent: int, head: str | None = None
) -> tuple[list, int]:
    """yaml_sequence reads the entries of a sequence at one indent."""
    out = []

    def item(rest: str, at: int) -> int:
        if rest.startswith("- "):
            value, at = yaml_sequence(lines, at, indent + 2, head=rest)
        elif yaml_split(rest) is not None:
            value, at = yaml_mapping(lines, at, indent + 2, head=rest)
        else:
            value, at = yaml_scalar(rest), at
        out.append(value)
        return at

    if head is not None:
        at = item(head[2:], at)
    while at < len(lines) and lines[at][0] == indent and lines[at][1].startswith("- "):
        rest = lines[at][1][2:]
        at += 1
        at = item(rest, at)
    return out, at


def yaml_read(text: str) -> object:
    """yaml_read reads the block-style manifest back as the values it stands for."""
    lines = []
    for raw in text.splitlines():
        stripped = raw.lstrip(" ")
        if not stripped or stripped.startswith("#"):
            continue
        assert "\t" not in raw
        lines.append((len(raw) - len(stripped), stripped))
    value, at = yaml_block(lines, 0, 0)
    assert at == len(lines), f"unread lines of the manifest: {lines[at:]}"
    return value


def refusals() -> dict:
    """refusals returns one plugin.toml that the command refuses, by the name of the fault."""
    base = TOML.format(name="case")
    return {
        "an unknown key": base.replace('stability = "experimental"', 'stability = "experimental"\nhomepage = "https://example.com"'),
        "an unknown table": base + '\n[brand]\nid = "aiops-test"\n',
        "a scope that is a string": base.replace('scope = ["process"]', 'scope = "process"'),
        "a string key that is a number": base.replace('manifestVersion = "1.0"', "manifestVersion = 1.0"),
        "the key instantiable": base + "\ninstantiable = true\n",
        "runtimes that is no remote": base.replace('runtimes = ["remote"]', 'runtimes = ["inproc"]'),
        "a publisher with no id": base.replace('publisher = {id = "aiops-test"}', 'publisher = {name = "acme"}'),
        "a python table with no module": base.replace('[python]\nmodule = "plugin"', "[python]"),
        "a python table of another key": base.replace(
            '[python]\nmodule = "plugin"', '[python]\nmodule = "plugin"\nconfig = "Config"'
        ),
        "a capabilities table that is an array": base + '\n[[capabilities]]\nnetwork = ["config:/name"]\n',
        "an integrates entry with no versions": base
        + '\n[[integrates]]\nsystem = "jira"\ntested = ["9"]\ncredential = "read-only"\n',
        "an integrates entry of another key": base
        + '\n[[integrates]]\nsystem = "jira"\nversions = "9"\ntested = ["9"]\ncredential = "read-only"\nphone = "x"\n',
        "a support table of another key": base + '\n[support]\nphone = "x"\n',
        "a title that is no string": base.replace('title = "The case case"', "title = 7"),
    }


def test_the_whole_file_lies_in_the_order_of_the_decisions(tmp_path):
    """The file is the hand-written half then the seven generated fields, in that order."""
    directory = plugin(tmp_path, text=EVERY_KEY_TOML, source=EVERY_KEY_MODULE)
    text = document(directory)
    lines = text.splitlines()
    assert lines[0].startswith("# ")
    assert "aiops-sdk manifest" in lines[0] and "plugin.toml" in lines[0]
    assert [line for line in lines if line.startswith("#")] == [lines[0]]
    assert text.isascii() and "\r" not in text
    assert text.endswith("\n") and not text.endswith("\n\n")
    assert "---" not in lines
    assert top_level(text) == list(ORDER)
    assert text.index("runtimes:") < text.index("entrypoint:") < text.index("capabilities:")
    assert text.index("uses:") < text.index("provides:") < text.index("registers:") < text.index("hooks:")
    assert text.index("hooks:") < text.index("configSchema:") < text.index("durable:") < text.index("requires:")


def test_every_key_of_decision_25_round_trips(tmp_path):
    """Each key, table and TOML form of decision 25 is written as plugin.toml holds it."""
    directory = plugin(tmp_path, text=EVERY_KEY_TOML, source=EVERY_KEY_MODULE)
    fields = dict(manifest().build(directory).fields)
    assert fields["manifestVersion"] == "1.0"
    assert fields["id"] == "aiops-test/ticket-connector-jira"
    assert fields["version"] == "0.4.0"
    assert fields["title"] == "Ticket connector for jira"
    assert fields["description"] == "Feeds a ticket row into jira."
    assert fields["license"] == "Apache-2.0"
    assert fields["publisher"] == {"id": "aiops-test", "name": "The test publisher", "url": "https://example.com"}
    assert fields["source"] == "https://example.com/ticket-connector"
    assert fields["support"] == {"url": "https://example.com/support", "email": "support@example.com"}
    assert fields["stability"] == "preview"
    assert fields["scope"] == ["process"]
    assert fields["runtimes"] == ["remote"]
    assert fields["entrypoint"] == "python -m plugin"
    assert fields["capabilities"] == {"network": ["config:/endpoint"], "secrets": ["jira-token"]}
    assert fields["integrates"] == [
        {"system": "jira", "versions": "9", "tested": ["9.4"], "credential": "read-only", "license": "Apache-2.0"}
    ]
    assert "instantiable" not in fields


def test_an_empty_list_in_a_table_entry_is_written_as_brackets(tmp_path):
    """An empty list of a table entry is [] (ADR-048 decision 27)."""
    text = EVERY_KEY_TOML.replace('tested = ["9.4"]', "tested = []")
    directory = plugin(tmp_path, text=text, source=EVERY_KEY_MODULE, name="empty-tested")
    written = document(directory)
    assert "  tested: []\n" in written
    assert yaml_read(written)["integrates"][0]["tested"] == []


@pytest.mark.parametrize("fault", sorted(refusals()), ids=sorted(refusals()))
def test_a_key_a_table_or_a_form_outside_the_table_is_refused(tmp_path, fault):
    """A key, a table or a TOML form outside decision 25's table is refused."""
    directory = plugin(tmp_path, text=refusals()[fault])
    with pytest.raises(manifest().ManifestError) as refused:
        manifest().build(directory)
    assert "plugin.toml" in str(refused.value)


def test_every_refusal_is_one_line(tmp_path):
    """A plugin.toml that breaks three rules gives three lines and writes no file."""
    text = TOML.format(name="broken")
    text = text.replace('scope = ["process"]', 'scope = "process"')
    text = text.replace('stability = "experimental"', 'stability = "experimental"\nhomepage = "https://example.com"')
    text = text.replace('[python]\nmodule = "plugin"', "[python]")
    directory = plugin(tmp_path, text=text, name="broken")
    with pytest.raises(manifest().ManifestError) as refused:
        manifest().build(directory)
    assert len(refused.value.lines) == 3


def test_the_bytes_of_decision_27(tmp_path):
    """The file is ASCII, LF, quoted, escaped and sorted, and two runs give the same bytes."""
    tricky = json.dumps(TRICKY)
    text = TOML.format(name="bytes").replace('title = "The case bytes"', f"title = \" Special \"\ndescription = {tricky}")
    source = MODULE.replace('    name: str = "plug"', f"    name: str = {tricky}")
    directory = plugin(tmp_path, text=text, source=source, name="bytes")
    written = document(directory)

    assert 'title: " Special "' in written
    assert 'description: " a # b: c\\u0009\\"d\\"\\\\ \\u00e9\\u000az "' in written
    assert written.isascii()
    assert "\t" not in written
    assert document(directory) == written
    assert all(line.count('"') % 2 == 0 for line in written.splitlines())


def test_an_integer_outside_int64_is_refused_and_its_bounds_are_written(tmp_path):
    """An integer of a configSchema default fits int64 (ADR-048 decision 27)."""
    for name, value in (("over", 2**63), ("under", -2**63 - 1)):
        directory = plugin(
            tmp_path,
            text=TOML.format(name="big-" + name),
            source=MODULE.replace('    name: str = "plug"', f'    name: str = "plug"\n    big: int = {value}'),
            name="big-" + name,
        )
        result = subprocess.run([str(console()), "manifest", str(directory)], capture_output=True, text=True)
        assert result.returncode == 1, result.stderr
        assert "configSchema.properties.big.default" in result.stderr
        assert not (directory / "plugin.yaml").exists()
    for name, value in (("max", 2**63 - 1), ("min", -(2**63))):
        directory = plugin(
            tmp_path,
            text=TOML.format(name="edge-" + name),
            source=MODULE.replace('    name: str = "plug"', f'    name: str = "plug"\n    big: int = {value}'),
            name="edge-" + name,
        )
        result = subprocess.run([str(console()), "manifest", str(directory)], capture_output=True, text=True)
        assert result.returncode == 0, result.stderr
        assert f'"default": {value}' in (directory / "plugin.yaml").read_text()


def test_a_lone_surrogate_is_refused_with_its_field_path(tmp_path):
    """A string that holds a lone surrogate is refused with the path of its field (ADR-048 decision 27)."""
    source = MODULE.replace('    name: str = "plug"', '    name: str = "a\\ud800b"')
    directory = plugin(tmp_path, text=TOML.format(name="surrogate-default"), source=source, name="surrogate-default")
    with pytest.raises(manifest().ManifestError) as refused:
        document(directory)
    assert "configSchema.properties.name.default" in str(refused.value)

    directory = plugin(tmp_path, text=TOML.format(name="surrogate-example"), name="surrogate-example")
    configs = directory / "testdata" / "config"
    configs.mkdir(parents=True)
    (configs / "10-example.json").write_text(json.dumps({"name": "a\ud800b"}))
    with pytest.raises(manifest().ManifestError) as refused:
        document(directory)
    assert "configSchema.examples[0].name" in str(refused.value)


def test_the_keys_that_are_data_stand_sorted_and_quoted(tmp_path):
    """configSchema's keys stand in the order of their code points, inside a quoted shape."""
    directory = plugin(tmp_path, text=EVERY_KEY_TOML, source=EVERY_KEY_MODULE, name="sorted")
    written = document(directory)
    schema_block = written.split("configSchema:\n")[1].split("durable:\n")[0]
    schema_keys = [line.strip().split(":")[0] for line in schema_block.splitlines() if line.startswith('  "')]
    assert schema_keys == sorted(schema_keys)
    assert schema_keys[0] == '"$schema"'
    assert '"additionalProperties"' in schema_keys and '"properties"' in schema_keys and '"type"' in schema_keys
    assert written.count('"default":') == 2


def test_the_generated_fields_of_a_declaration(tmp_path):
    """uses, registers, hooks, configSchema, durable and requires come from the decorators."""
    directory = plugin(tmp_path, text=TOML.format(name="probe-user"), source=DECLARED_MODULE, name="probe-user")
    fields = dict(manifest().build(directory).fields)
    assert fields["uses"] == [{"key": "probe", "major": 0, "as": "need"}]
    assert fields["provides"] == []
    assert fields["registers"] == [{"key": "echoers", "major": 0}]
    assert fields["hooks"] == [{"hook": "probe/seen", "stage": "early"}]
    assert fields["durable"] == []
    assert fields["requires"] == {"remoteProtocol": majors(), "definitions": {"echoers": ["0.2"], "probe": ["0.1"]}}
    assert "pluginApi" not in fields["requires"]
    assert fields["configSchema"]["type"] == "object"
    assert fields["configSchema"]["additionalProperties"] is False
    written = document(directory)
    assert written.index('    "echoers":\n') < written.index('    "probe":\n')


def test_config_field_metadata_round_trips_without_changing_remote_requirements(tmp_path):
    """The writer emits annotations in configSchema without adding pluginApi to requires."""
    source = MODULE.replace("from dataclasses import dataclass", "from dataclasses import dataclass, field").replace(
        '    name: str = "plug"',
        '    name: str = field(default="plug", metadata={"title": "Name", "description": "Registration name"})\n'
        '    token: str = field(default="", metadata={"x-aiops-secret": True})',
    )
    directory = plugin(tmp_path, text=TOML.format(name="field-metadata"), source=source, name="field-metadata")
    fields = yaml_read(document(directory))
    assert fields["configSchema"]["properties"] == {
        "name": {"type": "string", "default": "plug", "title": "Name", "description": "Registration name"},
        "token": {"type": "string", "default": "", "x-aiops-secret": True},
    }
    assert fields["requires"] == {"remoteProtocol": majors(), "definitions": {"echoers": ["0.2"]}}


def test_manifest_durable_from_uses(tmp_path):
    """durable holds the kind of state behind each callback that uses names, once and sorted, and nothing else (ADR-048, note of 2026-12-23)."""
    source = """
from aiops_sdk import contributes
from aiops_sdk.defs import blob_v0, echoers_v0, kv_v0, metrics_v0, secrets_v0, stampers_v0, tracer_v0


@contributes(echoers_v0.DEFINITION, needs=(secrets_v0.SECRETS, kv_v0.KV), wants=(blob_v0.BLOB, metrics_v0.METRICS, tracer_v0.TRACER))
class Echoer(echoers_v0.Echoer):
    pass


@contributes(stampers_v0.DEFINITION, wants=(kv_v0.KV,))
class Stamper(stampers_v0.Stamper):
    pass
"""
    directory = plugin(tmp_path, text=TOML.format(name="keeps"), source=source, name="keeps")
    assert dict(manifest().build(directory).fields)["durable"] == [{"kind": "blob"}, {"kind": "kv"}, {"kind": "secretScope"}]
    assert 'durable:\n  - kind: "blob"\n  - kind: "kv"\n  - kind: "secretScope"\nrequires:\n' in document(directory)
    telemetry = plugin(tmp_path, text=TOML.format(name="tells"), source=source.replace("needs=(secrets_v0.SECRETS, kv_v0.KV), wants=(blob_v0.BLOB, ", "wants=(").replace("(kv_v0.KV,)", "()"), name="tells")
    assert dict(manifest().build(telemetry).fields)["durable"] == []


def test_a_stage_that_the_hook_does_not_carry_is_refused(tmp_path):
    """A listener at a stage that the hook does not declare is refused where the module imports."""
    source = DECLARED_MODULE.replace('@listens(probe_v0.PROBE_SEEN, "early", wants=(probe_v0.PROBE,))', '@listens(probe_v0.PROBE_SEEN, "middle")')
    directory = plugin(tmp_path, text=TOML.format(name="bad-stage"), source=source, name="bad-stage")
    with pytest.raises(manifest().ManifestError) as refused:
        manifest().build(directory)
    assert "middle" in str(refused.value)


def test_the_examples_are_the_config_examples_in_byte_order(tmp_path):
    """testdata/config/*.json are the root examples, in the byte order of their names."""
    directory = plugin(tmp_path, text=TOML.format(name="examples"), name="examples")
    configs = directory / "testdata" / "config"
    configs.mkdir(parents=True)
    (configs / "20-later.json").write_text('{"name": "later"}')
    (configs / "10-earlier.json").write_text('{"name": "earlier"}')
    fields = dict(manifest().build(directory).fields)
    assert fields["configSchema"]["examples"] == [{"name": "earlier"}, {"name": "later"}]


def test_duplicate_keys_in_config_examples_are_refused(tmp_path):
    """A duplicate key anywhere in an example is refused, as boot.ParseConfig refuses it."""
    cases = [
        ("root", '{"name": "a", "name": "b"}', "name"),
        ("object", '{"nested": {"name": "a", "name": "b"}}', "name"),
        ("list", '{"items": [{"name": "a", "name": "b"}]}', "name"),
        ("deep", '{"a": [{"b": {"c": 1, "c": 2}}]}', "c"),
    ]
    for label, text, key in cases:
        directory = plugin(tmp_path, text=TOML.format(name=f"duplicate-{label}"), name=f"duplicate-{label}")
        configs = directory / "testdata" / "config"
        configs.mkdir(parents=True)
        (configs / "10-example.json").write_text(text)
        with pytest.raises(manifest().ManifestError) as refused:
            manifest().build(directory)
        assert "10-example.json" in str(refused.value)
        assert f'key "{key}" appears twice in a config mapping' in str(refused.value)


def test_a_config_example_that_is_not_a_json_object_is_refused(tmp_path):
    """An example whose root is not an object is refused, as boot.ParseConfig requires a mapping."""
    cases = [
        ("list", '[{"name": "a"}]'),
        ("string", '"a"'),
        ("number", "1"),
        ("boolean", "true"),
        ("null", "null"),
    ]
    for label, text in cases:
        directory = plugin(tmp_path, text=TOML.format(name=f"nonobject-{label}"), name=f"nonobject-{label}")
        configs = directory / "testdata" / "config"
        configs.mkdir(parents=True)
        (configs / "10-example.json").write_text(text)
        with pytest.raises(manifest().ManifestError) as refused:
            manifest().build(directory)
        assert "10-example.json" in str(refused.value)
        assert "config must be a mapping" in str(refused.value)


def test_a_config_example_outside_json_grammar_is_refused(tmp_path):
    """A constant that JSON does not hold is a parsing error, not a config value."""
    for label, constant in (("nan", "NaN"), ("infinity", "Infinity"), ("negative-infinity", "-Infinity")):
        directory = plugin(tmp_path, text=TOML.format(name=f"constant-{label}"), name=f"constant-{label}")
        configs = directory / "testdata" / "config"
        configs.mkdir(parents=True)
        (configs / "10-example.json").write_text(f'{{"name": {constant}}}')
        with pytest.raises(manifest().ManifestError) as refused:
            manifest().build(directory)
        assert "10-example.json" in str(refused.value)
        assert "does not read" in str(refused.value)
        assert constant in str(refused.value)


def test_a_config_example_that_does_not_parse_is_refused(tmp_path):
    """Malformed or undecodable example bytes are one refusal naming the file."""
    cases = [
        ("malformed", b'{"name": '),
        ("empty", b""),
        ("invalid-utf8", b'{"name": "\xff"}'),
    ]
    for label, raw in cases:
        directory = plugin(tmp_path, text=TOML.format(name=f"unreadable-{label}"), name=f"unreadable-{label}")
        configs = directory / "testdata" / "config"
        configs.mkdir(parents=True)
        (configs / f"10-{label}.json").write_bytes(raw)
        with pytest.raises(manifest().ManifestError) as refused:
            manifest().build(directory)
        assert f"10-{label}.json" in str(refused.value)
        assert "does not read" in str(refused.value)


@pytest.mark.parametrize("encoding", ["utf-8-sig", "utf-16", "utf-16-le", "utf-32"])
def test_config_example_requires_utf8_without_a_bom(tmp_path, encoding):
    directory = plugin(tmp_path, text=TOML.format(name="encoding"), name="encoding")
    configs = directory / "testdata" / "config"
    configs.mkdir(parents=True)
    (configs / "sample.json").write_bytes('{"name":"é"}'.encode(encoding))
    with pytest.raises(manifest().ManifestError, match="sample.json"):
        manifest().build(directory)


def test_config_example_file_limit_counts_original_bytes(tmp_path):
    directory = plugin(tmp_path, text=TOML.format(name="size"), name="size")
    path = directory / "testdata" / "config" / "size.json"
    path.parent.mkdir(parents=True)
    raw = '{"name":"é"}'.encode().ljust(1 << 20)
    path.write_bytes(raw)
    assert dict(manifest().build(directory).fields)["configSchema"]["examples"] == [{"name": "é"}]
    path.write_bytes(raw + b" ")
    with pytest.raises(manifest().ManifestError, match=r"size\.json: .*1048576 bytes"):
        manifest().build(directory)


@pytest.mark.parametrize("opening, closing", [("[", "]"), ('{"k":', "}")])
def test_config_example_depth_counts_root_and_leaf(tmp_path, opening, closing):
    directory = plugin(tmp_path, text=TOML.format(name="depth"), name="depth")
    path = directory / "testdata" / "config" / "depth.json"
    path.parent.mkdir(parents=True)
    # The root mapping and its terminal scalar each count as one level.
    path.write_text('{"k":' + opening * 30 + '"ok"' + closing * 30 + "}")
    manifest().build(directory)
    for count in (31, 1200):
        path.write_text('{"k":' + opening * count + '"bad"' + closing * count + "}")
        with pytest.raises(manifest().ManifestError, match=r"depth\.json: .*deeper than 32"):
            manifest().build(directory)


def test_a_valid_json_object_example_is_kept(tmp_path):
    """A JSON object example, with nested data and every JSON scalar, is a root example."""
    example = {
        "name": "plug",
        "nested": {"list": [1, 2.5, True, False, None, "ascii"], "empty": {}},
        "unicode": "é",
    }
    directory = plugin(tmp_path, text=TOML.format(name="valid-example"), name="valid-example")
    configs = directory / "testdata" / "config"
    configs.mkdir(parents=True)
    (configs / "10-valid.json").write_text(json.dumps(example))
    fields = dict(manifest().build(directory).fields)
    assert fields["configSchema"]["examples"] == [example]


def test_nested_examples_and_defaults_round_trip_through_a_yaml_reader(tmp_path):
    """Nested maps and lists of configSchema at any depth read back as they were written."""
    example = {
        "obj": {"a": {"b": {"c": "d"}}},
        "list": [
            {"obj": {"a": "y"}},
            {"deep": [[{"x": {"y": [1, {"z": True}]}}]]},
        ],
    }
    directory = plugin(tmp_path, text=TOML.format(name="nested"), name="nested")
    configs = directory / "testdata" / "config"
    configs.mkdir(parents=True)
    (configs / "10-nested.json").write_text(json.dumps(example))
    parsed = yaml_read(document(directory))
    assert parsed["configSchema"]["examples"] == [example]
    assert parsed["configSchema"]["properties"]["name"]["default"] == "plug"

    nested = {"a": {"b": [{"c": {"d": [1, 2, {"e": "f"}]}}]}}
    schema = {"examples": [nested], "properties": {"value": {"default": nested}}}
    read = yaml_read(manifest().Document((("configSchema", schema),)).document())
    assert read["configSchema"] == schema


def test_the_command_line_forms_of_the_decision(tmp_path):
    """aiops-sdk manifest [--out FILE] [DIR] exits 0, 1 and 2 as G4-D13 has it."""
    from aiops_sdk import _cli

    directory = plugin(tmp_path, text=TOML.format(name="cli"), name="cli")
    assert _cli.main(["manifest", str(directory)]) == 0
    assert (directory / "plugin.yaml").exists()
    written = (directory / "plugin.yaml").read_text()

    out = tmp_path / "elsewhere.yaml"
    assert _cli.main(["manifest", "--out", str(out), str(directory)]) == 0
    assert out.read_text() == written

    fresh = plugin(tmp_path, text=TOML.format(name="fresh"), name="fresh-dir")
    assert _cli.main(["manifest", "--out", str(tmp_path / "fresh.yaml"), str(fresh)]) == 0
    assert not (fresh / "plugin.yaml").exists()

    broken = plugin(tmp_path, text=refusals()["an unknown key"], name="broken")
    assert _cli.main(["manifest", str(broken)]) == 1
    assert not (broken / "plugin.yaml").exists()

    assert _cli.main([]) == 2
    assert _cli.main(["manifest", "--nope"]) == 2
    assert _cli.main(["manifest", "a", "b"]) == 2
    assert _cli.main(["new"]) == 2


def test_invalid_utf8_in_plugin_toml_is_refused_in_one_line(tmp_path, capsys):
    """Invalid UTF-8 in plugin.toml is a ManifestError naming plugin.toml (ADR-041 d35; G4-D13)."""
    from aiops_sdk import _cli

    directory = plugin(tmp_path, text=TOML.format(name="bad-utf8"), name="bad-utf8")
    (directory / "plugin.toml").write_bytes(b'id = "\xff"\n')
    with pytest.raises(manifest().ManifestError) as refused:
        manifest().build(directory)
    assert "plugin.toml" in str(refused.value)
    assert _cli.main(["manifest", str(directory)]) == 1
    lines = capsys.readouterr().err.splitlines()
    assert len(lines) == 1 and lines[0].startswith("aiops-sdk: ") and "plugin.toml" in lines[0]
    assert not (directory / "plugin.yaml").exists()


def test_a_module_whose_import_exits_zero_is_refused_in_one_line(tmp_path, capsys):
    """A BaseException other than KeyboardInterrupt in the import is one refusal line (G4-D13)."""
    from aiops_sdk import _cli

    directory = plugin(tmp_path, text=TOML.format(name="exits"), source="import sys\nsys.exit(0)\n", name="exits")
    with pytest.raises(manifest().ManifestError) as refused:
        manifest().build(directory)
    assert "plugin.toml" in str(refused.value) and "does not import" in str(refused.value)
    assert _cli.main(["manifest", str(directory)]) == 1
    lines = capsys.readouterr().err.splitlines()
    assert len(lines) == 1 and lines[0].startswith("aiops-sdk: ")
    assert not (directory / "plugin.yaml").exists()


def test_dir_stands_first_on_the_path_so_a_package_beside_plugin_toml_imports(tmp_path):
    """The command imports the module of DIR, wherever the process runs from."""
    directory = tmp_path / "package-plugin"
    (directory / "pkg").mkdir(parents=True)
    (directory / "plugin.toml").write_text(TOML.format(name="package").replace('module = "plugin"', 'module = "pkg"'))
    (directory / "pkg" / "__init__.py").write_text(MODULE)
    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    result = subprocess.run(
        [str(console()), "manifest", str(directory)],
        cwd=elsewhere,
        capture_output=True,
        text=True,
        env={key: value for key, value in os.environ.items() if key != "PYTHONPATH"},
    )
    assert result.returncode == 0, result.stderr
    assert (directory / "plugin.yaml").exists()


def plugin_dirs() -> list[Path]:
    """plugin_dirs returns each plugin.toml directory of the test tree."""
    return [
        path
        for tree in (PLUGINS, CORPUS)
        if tree.exists()
        for path in sorted(tree.iterdir())
        if (path / "plugin.toml").exists()
    ]


def test_each_committed_manifest_is_the_one_the_command_writes(tmp_path):
    """Each committed plugin.yaml is the file that the command writes now."""
    found = plugin_dirs()
    assert found, "the test tree holds the plugins that the Python job writes"
    out = tmp_path / "plugin.yaml"
    for directory in found:
        assert (directory / "plugin.yaml").exists(), f"{directory}: the committed manifest is missing"
        result = subprocess.run(
            [str(console()), "manifest", "--out", str(out), str(directory)],
            capture_output=True,
            text=True,
            cwd=tmp_path,
            env={**os.environ, "PYTHONPATH": str(TESTS)},
        )
        assert result.returncode == 0, result.stderr
        assert (directory / "plugin.yaml").read_text() == out.read_text(), f"{directory}: the manifest is stale"


def test_probe_user_declares_a_need_a_want_and_both_stages():
    """probe_user shows decisions 33 and 34: a need wins over a want, and both stages stand."""
    fields = dict(manifest().build(PLUGINS / "probe_user").fields)
    assert fields["uses"] == [{"key": "probe", "major": 0, "as": "need"}]
    assert fields["registers"] == [{"key": "echoers", "major": 0}]
    assert fields["hooks"] == [{"hook": "probe/seen", "stage": "early"}, {"hook": "probe/seen", "stage": "late"}]
    assert fields["requires"]["definitions"] == {"echoers": ["0.2"], "probe": ["0.1"]}
    assert fields["requires"]["remoteProtocol"] == majors()


def import_case(case: Path, module: str):
    """import_case imports the module of one case under a name of its own."""
    name = "case_" + case.name.replace("-", "_")
    if name in sys.modules:
        return sys.modules[name]
    spec = importlib.util.spec_from_file_location(name, case / f"{module}.py")
    loaded = importlib.util.module_from_spec(spec)
    sys.modules[name] = loaded
    spec.loader.exec_module(loaded)
    return loaded


def read_case(case: Path):
    """read_case returns the plugin.toml of the case, its module and its declarations."""
    toml = tomllib.loads((case / "plugin.toml").read_text())
    module = import_case(case, toml["python"]["module"])
    return toml, module, declarations().declarations(module)


def config_examples(case: Path) -> list | None:
    """config_examples reads testdata/config/*.json of the case, in the byte order of names."""
    found = sorted((case / "testdata" / "config").glob("*.json"), key=lambda p: p.name.encode())
    if not found:
        return None
    return [json.loads(path.read_text()) for path in found]


def expected(case: Path) -> dict:
    """expected returns the fields of the case's manifest, as the input of the case states them."""
    toml, _, declared = read_case(case)
    config_schema = schema().derive(declared.config)
    examples = config_examples(case)
    if examples is not None:
        config_schema["examples"] = examples
    fields = {key: toml[key] for key in ("manifestVersion", "id", "version", "title", "license", "stability")}
    for key in ("description", "source", "entrypoint"):
        if toml.get(key, ""):
            fields[key] = toml[key]
    fields["publisher"] = {"id": toml["publisher"]["id"]}
    for key in ("name", "url"):
        if toml["publisher"].get(key, ""):
            fields["publisher"][key] = toml["publisher"][key]
    if "support" in toml:
        fields["support"] = {key: value for key, value in toml["support"].items() if value}
    fields["scope"] = sorted(toml["scope"])
    fields["runtimes"] = sorted(toml["runtimes"])
    if "capabilities" in toml:
        fields["capabilities"] = {
            key: sorted(toml["capabilities"][key]) for key in ("network", "secrets") if key in toml["capabilities"]
        }
    if "integrates" in toml:
        fields["integrates"] = [
            {
                key: sorted(entry[key]) if key == "tested" else entry[key]
                for key in ("system", "versions", "tested", "credential", "license")
                if key in entry
            }
            for entry in toml["integrates"]
        ]
    fields["uses"] = [{"key": use.key.name, "major": use.key.major, "as": use.kind} for use in declared.uses]
    fields["provides"] = []
    fields["registers"] = [
        {"key": key, "major": major}
        for key, major in sorted({(c.key.name, c.key.major) for c in declared.contributions})
    ]
    fields["hooks"] = [
        {"hook": hook, "stage": stage} for hook, stage in sorted({(l.hook.name, l.stage) for l in declared.listeners})
    ]
    fields["configSchema"] = config_schema
    fields["durable"] = []
    versions: dict[str, list[str]] = {}
    for definition in declared.definitions:
        versions.setdefault(definition.name, []).append(f"{definition.major}.{definition.minor}")
    fields["requires"] = {
        "remoteProtocol": sorted(majors()),
        "definitions": {name: sorted(found) for name, found in sorted(versions.items())},
    }
    return fields


def run_check(case: Path) -> dict:
    """run_check runs plugin check --json on the case against the test distribution."""
    result = subprocess.run(
        [aiopsctl(), "plugin", "check", str(case), "--json", "--against", str(AGAINST)],
        capture_output=True,
        text=True,
        cwd=case,
        env={**os.environ, "AIOPS_HOME": home()},
    )
    report = json.loads(result.stdout)
    assert report["Steps"][0]["Outcome"] == "pass", (report["Steps"][0], result.stderr)
    return report


@pytest.mark.parametrize("command", ["check", "manifest --out", "manifest"])
def test_importing_a_plugin_writes_no_bytecode(command, tmp_path, monkeypatch):
    """An author need not set a bytecode policy for a read-only check (ADR-061 decision 51)."""
    monkeypatch.delenv("PYTHONDONTWRITEBYTECODE", raising=False)
    monkeypatch.delenv("PYTHONPYCACHEPREFIX", raising=False)
    # The check runner needs the copy inside the root module, as for the corpus below.
    with tempfile.TemporaryDirectory(dir=TESTS) as work:
        case = shutil.copytree(
            PLUGINS / "echoer_ok", Path(work) / "echoer_ok", ignore=shutil.ignore_patterns("__pycache__")
        )
        before = {p.relative_to(case): p.read_bytes() for p in case.rglob("*") if p.is_file()}
        if command == "check":
            report = run_check(case)
            assert [step["Outcome"] for step in report["Steps"][:5]] == ["pass"] * 5
        else:
            output = tmp_path / "plugin.yaml" if command == "manifest --out" else case / "plugin.yaml"
            args = ["--out", output] if command == "manifest --out" else []
            subprocess.run([console(), "manifest", *args, case], check=True)
            assert output.read_bytes() == before[Path("plugin.yaml")]
        assert not list(case.rglob("__pycache__"))
        assert {p.relative_to(case): p.read_bytes() for p in case.rglob("*") if p.is_file()} == before


@pytest.mark.parametrize("case", sorted(path.name for path in CORPUS.iterdir() if path.is_dir()))
def test_the_corpus_of_decision_27(case):
    """Each case is written by the command and read back as the input of the case states it.

    The case is copied under the tests, inside the root module of the repository: step 4
    of plugin check compiles the binary that drives a remote process there, and a case
    outside the module answers launch.ErrNotCarried to the aiopsctl of the repository,
    which then answers an error rather than a report (ADR-044 decisions 34 and 44;
    G4-D38's note of 2026-12-11). Steps 1 to 3 are the ones the corpus holds; a step 4
    that the case's process cannot serve fails the step and stands in the report.
    """
    source = CORPUS / case
    work = TESTS / ".corpus"
    copy = work / case
    shutil.rmtree(copy, ignore_errors=True)
    work.mkdir(exist_ok=True)
    try:
        shutil.copytree(source, copy)
        written = copy / "plugin.yaml"
        if written.exists():
            written.unlink()
        result = subprocess.run([str(console()), "manifest", str(copy)], capture_output=True, text=True, cwd=work)
        assert result.returncode == 0, result.stderr
        assert written.exists()
        report = run_check(copy)
        assert report["Manifest"] == expected(source)
        for step in report["Steps"][:3]:
            assert step["Outcome"] == "pass", (step, report["Steps"][3])
    finally:
        shutil.rmtree(copy, ignore_errors=True)
        try:
            work.rmdir()
        except OSError:
            pass


def test_the_corpus_holds_each_string_of_decision_27():
    """The corpus holds each string of decision 27 in a description, a tested entry and a default."""
    described, tested, defaults = [], [], []
    for case in sorted(CORPUS.iterdir()):
        if not (case / "plugin.toml").exists():
            continue
        toml, _, declared = read_case(case)
        described.append(toml.get("description", ""))
        for entry in toml.get("integrates", []):
            tested.extend(entry.get("tested", []))
        if declared.config is not None:
            for field in dataclasses.fields(declared.config):
                if field.default is not dataclasses.MISSING:
                    defaults.append(field.default)
    for string in SPECIALS:
        assert any(string in description.split() for description in described), string
        assert string in tested, string
        assert string in defaults, string
    for feature in (" #", ": ", '"', "\\", "\t", "\n", "\u00e9"):
        assert feature in TRICKY, feature
        assert any(feature in description for description in described), feature
    assert TRICKY.startswith(" ") and TRICKY.endswith(" ")
    assert TRICKY in tested and TRICKY in defaults
