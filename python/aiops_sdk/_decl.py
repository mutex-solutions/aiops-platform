# SPDX-License-Identifier: Apache-2.0
"""The declarations of a Python plugin (ADR-048 decisions 31 to 36).

A plugin declares what it contributes and what it listens on with the two decorators of
ADR-041 decision 29, ``@contributes`` and ``@listens``, and names its config class with
their ``config`` argument (ADR-048 decision 47). Every decorator takes an object of a
generated module, never a string, so a name that the SDK does not hold fails when the
plugin's module is imported (ADR-048 decision 31):

- ``@contributes(DEFINITION, needs=..., wants=..., config=...)`` takes the registry key
  from the base class that the decorated class derives from, and refuses a class that
  derives from none of them or from two (ADR-048 decision 44);
- ``@listens(HOOK, stage, needs=..., wants=..., config=...)`` refuses a stage that the
  hook does not declare (ADR-048 decision 34).

``declarations(module)`` reads what one module declares, and is what ``aiops-sdk
manifest`` writes and what ``serve()`` serves: the contributions, the listeners, the one
config class, the set of callbacks the plugin calls, and the definitions that each
declaration names.
"""

from __future__ import annotations

import dataclasses
import importlib
import sys
import types
import typing

from ._defs import Contribution as Base, Definition, Hook, Key

#: The name of the attribute that a decorator writes on the class or the function it
#: decorates, so that a module's declarations are read after the import and no registry
#: of the process stands in the way of importing two plugins in one interpreter.
MARK = "__aiops_declaration__"


class DeclarationError(ValueError):
    """DeclarationError is a declaration that the SDK refuses."""


class NotGenerated(DeclarationError):
    """NotGenerated is a name that no generated module holds, or an object that is not one."""


class NotAContribution(DeclarationError):
    """NotAContribution is a class that derives from no base class of one definition, or two."""


class UnknownStage(DeclarationError):
    """UnknownStage is a stage that the hook does not declare (ADR-048 decision 34)."""


class ConfigClash(DeclarationError):
    """ConfigClash is a module whose decorators name two config classes.

    A plugin has at most one config class, and every decorator of a module that names one
    names the same (ADR-048 decision 47).
    """


class PrivateAttribute(DeclarationError):
    """PrivateAttribute is a key whose context attribute is not public (ADR-041 decision 32; G4-D12)."""


class AttributeClash(DeclarationError):
    """AttributeClash is two keys that name one attribute of the call context (G4-D12)."""


class Use(typing.NamedTuple):
    """Use is one callback that a declaration calls: its key, and how it is declared."""

    key: Key
    kind: str  # "need" or "want"; a key declared both ways is a need (ADR-048 decision 33)
    definition: Definition


class Contribution(typing.NamedTuple):
    """Contribution is one class marked ``@contributes``, with what it declares."""

    cls: type
    definition: Definition
    key: Key
    config: type | None
    needs: tuple[Key, ...]
    wants: tuple[Key, ...]


class Listener(typing.NamedTuple):
    """Listener is one function marked ``@listens``, with the hook and the stage it takes."""

    func: typing.Callable[..., object]
    definition: Definition
    hook: Hook
    stage: str
    config: type | None
    needs: tuple[Key, ...]
    wants: tuple[Key, ...]


class Declarations(typing.NamedTuple):
    """Declarations is what one plugin module declares, in the order the manifest writes it."""

    contributions: tuple[Contribution, ...]
    listeners: tuple[Listener, ...]
    config: type | None
    uses: tuple[Use, ...]
    definitions: tuple[Definition, ...]


class _Pending(typing.NamedTuple):
    """_Pending is what a decorator writes on the object it decorates, before it is read."""

    definition: Definition
    key: Key | None
    hook: Hook | None
    stage: str
    config: type | None
    needs: tuple[Key, ...]
    wants: tuple[Key, ...]


def contributes(
    definition: Definition,
    *,
    needs: typing.Iterable[Key] = (),
    wants: typing.Iterable[Key] = (),
    config: type | None = None,
) -> typing.Callable[[type], type]:
    """contributes marks the class a contribution of the definition's registry.

    The registry key is the one that the contribution base class of the decorated class
    carries, which is the class of the definition's generated module, so the decorator
    takes no key of its own (ADR-048 decision 44). ``needs`` and ``wants`` are the
    callbacks that the contribution calls, and ``config`` is the plugin's config class
    (ADR-048 decisions 33, 35 and 47).
    """
    if not isinstance(definition, Definition):
        raise NotGenerated(
            "@contributes takes the definition of a generated module, such as echoers_v0.DEFINITION, "
            f"not {definition!r} (ADR-048 decision 31)"
        )
    keys, wanted = _keys("needs", needs), _keys("wants", wants)
    _check_config(config)

    def decorate(cls: type) -> type:
        base = _contribution_base(cls)
        declared = _definition_of_base(base)
        if declared != definition:
            raise NotAContribution(
                f"{cls.__name__} derives from {base.__name__}, whose definition is {declared}, "
                f"and @contributes names {definition} (ADR-048 decision 44)"
            )
        _mark(cls, _Pending(definition, _contribution_key(base), None, "", config, keys, wanted))
        return cls

    return decorate


def listens(
    hook: Hook,
    stage: str,
    *,
    needs: typing.Iterable[Key] = (),
    wants: typing.Iterable[Key] = (),
    config: type | None = None,
) -> typing.Callable[[typing.Callable[..., object]], typing.Callable[..., object]]:
    """listens marks the function a listener of the hook at one of its stages.

    The stage is one of the names that the hook carries, in chain order; a hook that the
    SDK does not hold as an object of a generated module is refused when the module is
    imported, and so is a stage that the hook does not declare (ADR-048 decisions 31, 34
    and 47).
    """
    if not isinstance(hook, Hook):
        raise NotGenerated(
            "@listens takes the hook of a generated module, such as probe_v0.PROBE_SEEN, "
            f"not {hook!r} (ADR-048 decision 31)"
        )
    if not isinstance(stage, str) or stage not in hook.stages:
        raise UnknownStage(f"the hook {hook.name} carries no stage {stage!r}: it declares {list(hook.stages)}")
    definition = definition_of(hook)
    keys, wanted = _keys("needs", needs), _keys("wants", wants)
    _check_config(config)

    def decorate(func: typing.Callable[..., object]) -> typing.Callable[..., object]:
        _mark(func, _Pending(definition, None, hook, stage, config, keys, wanted))
        return func

    return decorate


def declarations(module: types.ModuleType) -> Declarations:
    """declarations reads the contributions and the listeners of one imported module."""
    pending = []
    seen = set()
    for value in vars(module).values():
        found = vars(value).get(MARK) if hasattr(value, "__dict__") else None
        if not isinstance(found, _Pending) or id(value) in seen:
            continue
        seen.add(id(value))
        pending.append((value, found))
    contributions, listeners = [], []
    for value, found in pending:
        if found.hook is None:
            contributions.append(
                Contribution(value, found.definition, found.key, found.config, found.needs, found.wants)
            )
        else:
            listeners.append(
                Listener(value, found.definition, found.hook, found.stage, found.config, found.needs, found.wants)
            )
    config = _one_config(pending)
    contributions.sort(key=lambda c: (c.key.name, c.key.major, c.cls.__name__))
    listeners.sort(key=lambda l: (l.hook.name, l.hook.stages.index(l.stage), getattr(l.func, "__name__", "")))
    return Declarations(
        contributions=tuple(contributions),
        listeners=tuple(listeners),
        config=config,
        uses=_uses(pending),
        definitions=_definitions(pending),
    )


def contributions(module: types.ModuleType) -> tuple[Contribution, ...]:
    """contributions is the contributions of the module alone."""
    return declarations(module).contributions


def listeners(module: types.ModuleType) -> tuple[Listener, ...]:
    """listeners is the listeners of the module alone."""
    return declarations(module).listeners


def _marked(module: types.ModuleType) -> bool:
    """_marked reports whether a module holds a marked class or function."""
    return any(isinstance(vars(v).get(MARK), _Pending) for v in vars(module).values() if hasattr(v, "__dict__"))


def plugin_module() -> types.ModuleType:
    """plugin_module returns the module that holds the program's declarations.

    The program's ``__main__`` may hold them, as the template writes it, or the package
    may, as an older plugin writes it, every one of them; neither is imported twice (G4-D19).
    """
    main = sys.modules.get("__main__")
    package = getattr(main, "__package__", "") or ""
    if not package:
        raise DeclarationError(
            "the program is no package: a Python plugin is started as `python -m <package>`, "
            "and its declarations stand in the package's module"
        )
    module = importlib.import_module(package)
    if _marked(module) or main is None or not _marked(main):
        return module
    return main


def definition_of(obj: object) -> Definition:
    """definition_of returns the definition of the generated module that holds obj.

    The object is found by identity among the modules the program imported, so a Key or
    a Hook that no generated module holds is refused, as ADR-048 decision 31 has it: a
    definition, a key or a hook is an object of a generated module, never a string.
    """
    if isinstance(obj, Definition):
        return obj
    for module in list(sys.modules.values()):
        if not isinstance(module, types.ModuleType):
            continue
        definition = getattr(module, "DEFINITION", None)
        if not isinstance(definition, Definition):
            continue
        if any(value is obj for value in vars(module).values()):
            return definition
    raise NotGenerated(
        f"{obj!r} is no object of a generated module: a definition, a key or a hook is named "
        "by the object that its module holds (ADR-048 decision 31)"
    )


def _mark(obj: object, pending: _Pending) -> None:
    """_mark writes the declaration on the class or the function the decorator decorates."""
    try:
        setattr(obj, MARK, pending)
    except (AttributeError, TypeError) as e:
        raise DeclarationError(f"@contributes and @listens decorate a class or a function, not {obj!r}") from e


def _contribution_base(cls: type) -> type:
    """_contribution_base returns the one contribution base class of cls, or refuses it."""
    if not isinstance(cls, type):
        raise NotAContribution(f"@contributes decorates a class, not {cls!r}")
    bases = [b for b in cls.__mro__[1:] if isinstance(b, type) and issubclass(b, Base) and b is not Base and isinstance(vars(b).get("key"), Key)]
    if len(bases) != 1:
        raise NotAContribution(
            f"{cls.__name__} derives from {len(bases)} contribution base classes, and @contributes takes the "
            "key from the one base class of the decorated class (ADR-048 decision 44)"
        )
    return bases[0]


def _contribution_key(base: type) -> Key:
    """_contribution_key returns the key that the base class carries."""
    key = vars(base).get("key")
    if not isinstance(key, Key):
        raise NotAContribution(f"{base.__name__} carries no key, and no registration can be written for it")
    return key


def _definition_of_base(base: type) -> Definition:
    """_definition_of_base returns the definition of the module that declares base."""
    module = sys.modules.get(getattr(base, "__module__", ""))
    definition = getattr(module, "DEFINITION", None) if module is not None else None
    if not isinstance(definition, Definition):
        raise NotGenerated(f"{base.__name__} is no class of a generated module, and its definition cannot be read")
    return definition


def _keys(name: str, value: typing.Iterable[Key]) -> tuple[Key, ...]:
    """_keys reads one list of key objects, each of a generated module, with a public attribute."""
    out = []
    for key in value:
        if not isinstance(key, Key):
            raise NotGenerated(f"{name} holds {key!r}, and a declaration names a key by the object of its module")
        definition_of(key)
        _check_attribute(key)
        out.append(key)
    return tuple(out)


def _check_attribute(key: Key) -> None:
    """_check_attribute refuses a key whose context attribute is private or a dunder (G4-D12)."""
    if not isinstance(key.attribute, str) or key.attribute.startswith("_"):
        raise PrivateAttribute(
            f"the key {key.name}@{key.major} names the context attribute {key.attribute!r}, "
            "and the call context gives a callback key a public attribute (G4-D12)"
        )


def _check_config(config: type | None) -> None:
    """_check_config refuses a config that is not a dataclass (ADR-048 decision 35)."""
    if config is not None and not (isinstance(config, type) and dataclasses.is_dataclass(config)):
        raise DeclarationError(f"config names {config!r}, and the config class of a plugin is a dataclass")


def _one_config(pending: list[tuple[object, _Pending]]) -> type | None:
    """_one_config returns the one config class of the module, refusing a second."""
    configs = {id(found.config): found.config for _, found in pending if found.config is not None}
    if len(configs) > 1:
        names = sorted(c.__name__ for c in configs.values())
        raise ConfigClash(
            f"the decorators of the module name {len(names)} config classes, {', '.join(names)}, and every one "
            "that names a class names the same (ADR-048 decision 47)"
        )
    return next(iter(configs.values()), None)


def _uses(pending: list[tuple[object, _Pending]]) -> tuple[Use, ...]:
    """_uses is the union of the needs and the wants of a module, a need winning."""
    kinds: dict[Key, str] = {}
    for _, found in pending:
        for key in found.wants:
            kinds.setdefault(key, "want")
    for _, found in pending:
        for key in found.needs:
            kinds[key] = "need"
    uses = tuple(Use(key, kind, definition_of(key)) for key, kind in sorted(kinds.items(), key=lambda kv: (kv[0].name, kv[0].major)))
    _one_attribute(uses)
    return uses


def _one_attribute(uses: tuple[Use, ...]) -> None:
    """_one_attribute refuses two keys that name one attribute of the call context (G4-D12)."""
    named: dict[str, Key] = {}
    for use in uses:
        other = named.setdefault(use.key.attribute, use.key)
        if other != use.key:
            raise AttributeClash(
                f"the keys {other.name} and {use.key.name} both name the call-context attribute "
                f"{use.key.attribute}, and a call carries one callback of an attribute (G4-D12)"
            )


def _definitions(pending: list[tuple[object, _Pending]]) -> tuple[Definition, ...]:
    """_definitions is every definition that a declaration of the module names, once each."""
    found: dict[tuple[str, int, int], Definition] = {}
    for _, declaration in pending:
        found[(declaration.definition.name, declaration.definition.major, declaration.definition.minor)] = (
            declaration.definition
        )
    for use in _uses(pending):
        found[(use.definition.name, use.definition.major, use.definition.minor)] = use.definition
    return tuple(found[key] for key in sorted(found))
