# SPDX-License-Identifier: Apache-2.0
"""The misbehaving echoer of the Go cross tests of serve() (G4-D22).

One contribution of the echoers registry, or AIOPS_MISBEHAVE_CLASSES of them, whose call
fails, answers slowly or answers outside its contract by the mode of AIOPS_MISBEHAVE, so
that the cross tests read the table of G4-D17, the count of decision 31, the routing of
two contributions of one definition and the refusal of the 257th registration.
"""

from __future__ import annotations

import os
import time
from dataclasses import dataclass

from aiops_sdk import Volatile, contributes
from aiops_sdk.defs import echoers_v0
from aiops_sdk.errors import Cancelled, DeadlineExceeded

#: The number of contributions of one activation that the module declares.
CLASSES = int(os.environ.get("AIOPS_MISBEHAVE_CLASSES", "1"))


@dataclass
class Config:
    #: The name that each registration is given, with the class name after it.
    name: str = "echo"
    #: A volatile note, so that serve() has a hand-off for the commit of ADR-034 case 9.
    note: Volatile[str] = "a"


class Fatal(BaseException):
    """A BaseException that is not an Exception: a panic of the plugin's code."""


class BadStr(Exception):
    """An exception whose text raises, read as a panic of the error's text."""

    def __str__(self):
        raise RuntimeError("no text")


def mode() -> str:
    return os.environ.get("AIOPS_MISBEHAVE", "ok")


class Echoer(echoers_v0.Echoer):
    """One contribution whose call answers, fails or panics by the mode of the process."""

    def __init__(self):
        self.label = type(self).__name__

    def registration_name(self, config):
        self.label = f"{config.name}-{type(self).__name__}"
        return self.label

    def config_updated(self, config):
        if mode() == "volatile_fail":
            raise RuntimeError("no hand-off here")

    def echo(self, ctx, msg):
        what = mode()
        if what == "ok" or what == "volatile_fail":
            return f"{self.label} {msg}"
        if what == "raise":
            raise RuntimeError("the plugin failed")
        if what == "cancel":
            raise Cancelled()
        if what == "deadline":
            raise DeadlineExceeded()
        if what == "base":
            raise Fatal("stop")
        if what == "badstr":
            raise BadStr()
        if what == "surrogate":
            return "a\ud800b"
        if what == "badresult":
            return 7
        if what == "huge":
            return "x" * (errors_bound() + 1)
        if what == "slow":
            time.sleep(1.0)
            return f"{self.label} {msg}"
        raise RuntimeError(f"no mode named {what}")


def errors_bound() -> int:
    from aiops_sdk import errors

    return errors.MESSAGE_BYTES


for _n in range(CLASSES):
    globals()[f"Echoer{_n + 1}"] = contributes(echoers_v0.DEFINITION, config=Config)(type(f"Echoer{_n + 1}", (Echoer,), {}))
