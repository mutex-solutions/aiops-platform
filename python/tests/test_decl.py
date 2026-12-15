# SPDX-License-Identifier: Apache-2.0
"""The declarations of a Python plugin (ADR-048 decisions 31 to 36; lane M4).

A plugin marks its contributions with ``@contributes``, its listeners with ``@listens``
and names its config class with the ``config`` argument of either, and the SDK reads what
one module declares so that ``aiops-sdk manifest`` can write it and ``serve()`` can serve
it (ADR-048 decisions 31 to 35 and 47; ADR-041 decisions 29 and 31).

The cases here read the declarations of a module alone: every object a decorator takes is
one of the plugin's generated modules, and a class that derives from none of the
contribution base classes of a definition, from two of them, or from the base class of
another definition, is refused where the module is imported.
"""

from __future__ import annotations

import dataclasses
import runpy
import sys
import types

import pytest

#: The reason of every mark here, which make check lists and counts (ADR-063 decision 29).

def sdk():
    """sdk returns the package that a plugin imports."""
    import aiops_sdk

    return aiops_sdk


def decl():
    """decl returns the module that reads the declarations of a module."""
    from aiops_sdk import _decl

    return _decl


def echoers():
    """echoers returns the generated module of the definition echoers at major 0."""
    from aiops_sdk.defs import echoers_v0

    return echoers_v0


def stampers():
    """stampers returns the generated module of the definition stampers at major 0."""
    from aiops_sdk.defs import stampers_v0

    return stampers_v0


def probe():
    """probe returns the generated module of the test definition, under python/tests."""
    import defs.probe_v0

    return defs.probe_v0


def module_of(*objects):
    """module_of returns a module that holds the declarations of the objects given."""
    module = types.ModuleType("declaration_under_test")
    for obj in objects:
        module.__dict__[getattr(obj, "__name__", "declared")] = obj
    return module


def config_class():
    """config_class returns a config class of one string field."""
    from aiops_sdk import Volatile

    @dataclasses.dataclass
    class Config:
        name: str = "echoer"
        note: Volatile[str] = ""

    return Config


def test_contributes_takes_the_key_from_the_base_class():
    """A contribution registers under the key that its base class carries."""
    _decl, generated = decl(), echoers()

    @_decl.contributes(generated.DEFINITION)
    class Echoer(generated.Echoer):
        def echo(self, ctx, msg):
            return msg

    (contribution,) = _decl.declarations(module_of(Echoer)).contributions
    assert contribution.cls is Echoer
    assert contribution.key == generated.ECHOERS
    assert contribution.definition == generated.DEFINITION
    assert str(contribution.definition) == "echoers@0.2"
    assert contribution.config is None
    assert contribution.needs == () and contribution.wants == ()


def test_contributes_refuses_a_class_with_no_contribution_base():
    """A class that derives from no contribution base class has no key to register under."""
    _decl, generated = decl(), echoers()

    with pytest.raises(_decl.DeclarationError) as refused:

        @_decl.contributes(generated.DEFINITION)
        class Plain:
            pass

    assert "Plain" in str(refused.value)


def test_contributes_refuses_a_class_with_two_contribution_bases():
    """A class that derives from two definitions has no one key to register under."""
    _decl, echo, stamp = decl(), echoers(), stampers()

    class Both(echo.Echoer, stamp.Stamper):
        pass

    with pytest.raises(_decl.DeclarationError) as refused:
        _decl.contributes(echo.DEFINITION)(Both)

    assert "Both" in str(refused.value)


def test_contributes_refuses_the_base_class_of_another_definition():
    """The definition that the decorator names is the one of the base class."""
    _decl, echo, stamp = decl(), echoers(), stampers()

    class Echoer(echo.Echoer):
        pass

    with pytest.raises(_decl.DeclarationError) as refused:
        _decl.contributes(stamp.DEFINITION)(Echoer)

    assert "stampers@0.2" in str(refused.value)


def test_contributes_refuses_a_name_that_is_no_object_of_a_module():
    """A definition and a key are objects of a generated module, never strings."""
    _decl, generated = decl(), echoers()
    from aiops_sdk._defs import Key

    class Echoer(generated.Echoer):
        pass

    with pytest.raises(_decl.DeclarationError):
        _decl.contributes("echoers")
    with pytest.raises(_decl.DeclarationError):
        _decl.contributes(generated.DEFINITION, needs=[Key(name="probe", major=0, attribute="probe")])(Echoer)


def test_contributes_inspects_the_definition_once():
    """contributes reads the type of its definition once, and returns the decorator."""
    _decl = decl()
    from aiops_sdk._defs import Definition

    class DefinitionProxy:
        """DefinitionProxy reports Definition once, and refuses a second inspection."""

        inspected = False

        @property
        def __class__(self):
            if self.inspected:
                raise AssertionError("contributes read the type of the definition twice")
            self.inspected = True
            return Definition

    decorate = _decl.contributes(DefinitionProxy())
    assert callable(decorate)


def test_needs_and_wants_stand_on_both_decorators():
    """Both decorators name the callbacks that the plugin calls, and a need wins."""
    _decl = decl()
    echo, probe_module = echoers(), probe()

    @_decl.contributes(echo.DEFINITION, needs=(probe_module.PROBE,))
    class Echoer(echo.Echoer):
        pass

    @_decl.listens(probe_module.PROBE_SEEN, "early", wants=(probe_module.PROBE,))
    def seen(ctx):
        return None

    declared = _decl.declarations(module_of(Echoer, seen))
    (contribution,) = declared.contributions
    assert contribution.needs == (probe_module.PROBE,)
    assert contribution.wants == ()
    (listener,) = declared.listeners
    assert listener.wants == (probe_module.PROBE,)
    assert listener.needs == ()
    (use,) = declared.uses
    assert use.key == probe_module.PROBE
    assert use.kind == "need"
    assert use.definition == probe_module.DEFINITION
    assert declared.definitions == (echo.DEFINITION, probe_module.DEFINITION)


def test_a_want_alone_is_written_as_a_want():
    """A key that only a want names is a want, with the key and the major of its object."""
    _decl, probe_module = decl(), probe()

    @_decl.listens(probe_module.PROBE_SEEN, "late", wants=[probe_module.PROBE])
    def seen(ctx):
        return None

    (use,) = _decl.declarations(module_of(seen)).uses
    assert (use.key, use.kind) == (probe_module.PROBE, "want")


def test_one_config_class_per_module():
    """Every decorator of a module that names a config class names the same one."""
    _decl, generated = decl(), echoers()
    Config = config_class()

    @dataclasses.dataclass
    class Other:
        name: str = "other"

    @_decl.contributes(generated.DEFINITION, config=Config)
    class Echoer(generated.Echoer):
        pass

    @_decl.listens(probe().PROBE_SEEN, "early", config=Config)
    def seen(ctx):
        return None

    declared = _decl.declarations(module_of(Echoer, seen))
    assert declared.config is Config
    assert declared.contributions[0].config is Config
    assert declared.listeners[0].config is Config

    @_decl.listens(probe().PROBE_SEEN, "late", config=Other)
    def also_seen(ctx):
        return None

    with pytest.raises(_decl.DeclarationError) as refused:
        _decl.declarations(module_of(Echoer, seen, also_seen))
    assert "Config" in str(refused.value) and "Other" in str(refused.value)

    with pytest.raises(_decl.DeclarationError):
        _decl.listens(probe().PROBE_SEEN, "early", config=object)


def test_listens_refuses_a_stage_that_the_hook_does_not_carry():
    """A listener is registered at a stage that the hook declares, by name."""
    _decl, probe_module = decl(), probe()

    with pytest.raises(_decl.DeclarationError) as refused:
        _decl.listens(probe_module.PROBE_SEEN, "middle")
    assert "early" in str(refused.value) and "late" in str(refused.value)

    with pytest.raises(_decl.DeclarationError):
        _decl.listens(probe_module.PROBE_SEEN, "default")
    with pytest.raises(_decl.DeclarationError):
        _decl.listens("probe/seen", "early")

    @_decl.listens(probe_module.PROBE_SEEN, stage="late")
    def seen(ctx):
        return None

    (listener,) = _decl.declarations(module_of(seen)).listeners
    assert listener.func is seen
    assert listener.hook == probe_module.PROBE_SEEN
    assert listener.stage == "late"
    assert listener.definition == probe_module.DEFINITION


def test_a_key_may_not_declare_a_private_context_attribute(monkeypatch):
    """The SDK refuses a key that names a private or dunder attribute of the context (G4-D12)."""
    _decl = decl()
    from aiops_sdk import _defs

    definition = _defs.Definition(name="toys", major=0, minor=1, mark="callback")
    hook = _defs.Hook(name="toy/spine", stages=("early",))
    public = _defs.Key(name="toy", major=0, attribute="toy")
    private = _defs.Key(name="_deadline", major=0, attribute="_deadline")
    later_major = _defs.Key(name="_deadline", major=1, attribute="_deadline")
    dunder = _defs.Key(name="toySpine", major=0, attribute="__class__")
    generated = types.ModuleType("toys_v0")
    generated.DEFINITION = definition
    generated.TOY = public
    generated.DEADLINE = private
    generated.DEADLINE_V1 = later_major
    generated.TOY_DUNDER = dunder
    generated.TOY_SEEN = hook
    monkeypatch.setitem(sys.modules, "toys_v0", generated)

    @_decl.listens(hook, "early", needs=[public])
    def seen_public(ctx):
        return None

    assert _decl.declarations(module_of(seen_public)).uses[0].key == public

    with pytest.raises(_decl.DeclarationError) as refused:

        @_decl.listens(hook, "early", needs=[private])
        def seen_private(ctx):
            return None

    assert "_deadline" in str(refused.value)

    with pytest.raises(_decl.DeclarationError):

        @_decl.listens(hook, "early", needs=[later_major])
        def seen_later_major(ctx):
            return None

    with pytest.raises(_decl.DeclarationError):

        @_decl.listens(hook, "early", wants=[dunder])
        def seen_dunder(ctx):
            return None


def test_the_markers_are_exported_and_stand_in_a_config_class():
    """Volatile[T] and Tenant[T] are annotations of the package, and a class may hold both."""
    package, _decl = sdk(), decl()
    echo = echoers()
    Config = config_class()

    @_decl.contributes(echo.DEFINITION, config=Config)
    class Echoer(echo.Echoer):
        pass

    declared = _decl.declarations(module_of(Echoer))
    assert declared.config is Config
    assert declared.config is Config
    assert package.Volatile[str] is not None
    assert package.Tenant[str] is not None


def test_two_keys_that_name_one_context_attribute_are_refused(monkeypatch):
    """Two keys that one attribute names are refused, and one key named twice is one use."""
    _decl = decl()
    from aiops_sdk import _defs

    definition = _defs.Definition(name="toys", major=0, minor=1, mark="callback")
    hook = _defs.Hook(name="toy/spine", stages=("early",))
    key = _defs.Key(name="toySpine", major=0, attribute="toy_spine")
    other = _defs.Key(name="toy.spine", major=0, attribute="toy_spine")
    generated = types.ModuleType("toys_v0")
    generated.DEFINITION = definition
    generated.TOY_SPINE = key
    generated.TOY_DOT_SPINE = other
    generated.TOY_SEEN = hook
    monkeypatch.setitem(sys.modules, "toys_v0", generated)

    @_decl.listens(hook, "early", needs=[key], wants=[other])
    def seen(ctx):
        return None

    with pytest.raises(_decl.DeclarationError) as refused:
        _decl.declarations(module_of(seen))
    assert "toy_spine" in str(refused.value)

    @_decl.listens(hook, "early", needs=[key], wants=[key])
    def again(ctx):
        return None

    (use,) = _decl.declarations(module_of(again)).uses
    assert use.key == key


#: The reason of the mark below, which make check lists and counts (ADR-063 decision 29).


@pytest.mark.xfail(
    strict=True,
    reason="expectfail: the program reads the package, and not the __main__ that holds the declarations (S2b report §4 (bn) 3)",
)
def test_the_program_reads_the_declarations_main_holds(tmp_path, monkeypatch):
    """The program reads the declarations that its __main__ holds (ADR-061 decision 51)."""
    package = tmp_path / "acme_probe"
    package.mkdir()
    (package / "__init__.py").write_text('"""The package of the probe."""\n')
    (package / "__main__.py").write_text(
        "import sys\n"
        "from dataclasses import dataclass\n"
        "\n"
        "from aiops_sdk import _decl, contributes\n"
        "from aiops_sdk.defs import echoers_v0\n"
        "\n"
        "\n"
        "@dataclass\n"
        "class Config:\n"
        '    """Config is the row config."""\n'
        "\n"
        '    name: str = "probe"\n'
        "\n"
        "\n"
        "@contributes(echoers_v0.DEFINITION, config=Config)\n"
        "class Echoer(echoers_v0.Echoer):\n"
        '    """Echoer answers the calls of its activation."""\n'
        "\n"
        "    def registration_name(self, config):\n"
        "        return config.name\n"
        "\n"
        "    def echo(self, ctx, msg):\n"
        "        return msg\n"
        "\n"
        "\n"
        'assert _decl.plugin_module() is sys.modules["__main__"], "the program read another module"\n'
        'assert [c.cls.__name__ for c in _decl.declarations(_decl.plugin_module()).contributions] == ["Echoer"]\n'
    )
    monkeypatch.setattr(sys, "dont_write_bytecode", True)
    monkeypatch.syspath_prepend(str(tmp_path))
    runpy.run_module("acme_probe", run_name="__main__", alter_sys=True)


def test_plugin_module_reads_every_declaration_of_a_package(tmp_path, monkeypatch):
    """A package keeps every declaration though its __main__ imports one of them."""
    package = tmp_path / "acme_legacy"
    package.mkdir()
    (package / "__init__.py").write_text(
        "from dataclasses import dataclass\n"
        "\n"
        "from aiops_sdk import contributes\n"
        "from aiops_sdk.defs import echoers_v0\n"
        "\n"
        "\n"
        "@dataclass\n"
        "class Config:\n"
        '    """Config is the row config."""\n'
        "\n"
        '    name: str = "legacy"\n'
        "\n"
        "\n"
        "@contributes(echoers_v0.DEFINITION, config=Config)\n"
        "class EchoerA(echoers_v0.Echoer):\n"
        "    def registration_name(self, config):\n"
        "        return config.name\n"
        "\n"
        "    def echo(self, ctx, msg):\n"
        "        return msg\n"
        "\n"
        "\n"
        "@contributes(echoers_v0.DEFINITION, config=Config)\n"
        "class EchoerB(echoers_v0.Echoer):\n"
        "    def registration_name(self, config):\n"
        "        return config.name\n"
        "\n"
        "    def echo(self, ctx, msg):\n"
        "        return msg\n"
    )
    (package / "__main__.py").write_text(
        "from . import EchoerA\n"
        "from aiops_sdk import _decl\n"
        "\n"
        "selected = _decl.plugin_module()\n"
        'assert selected.__name__ == "acme_legacy", selected.__name__\n'
        'assert sorted(c.cls.__name__ for c in _decl.declarations(selected).contributions) == ["EchoerA", "EchoerB"]\n'
    )
    monkeypatch.setattr(sys, "dont_write_bytecode", True)
    monkeypatch.syspath_prepend(str(tmp_path))
    runpy.run_module("acme_legacy", run_name="__main__", alter_sys=True)
