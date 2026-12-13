# SPDX-License-Identifier: Apache-2.0
"""The volatile stamper of the cross tests of serve() (ADR-034 S2b case 2; G4-D22).

One contribution of the stampers registry whose config class marks `note` volatile, so
that serve() has a hand-off (G4-D36), and whose reply holds the note, the suffix and the
number of the activations of the process, so that a case shows one activation across a
committed change (ADR-034 case 2 and the Python half of case 9).
"""

from __future__ import annotations

import time
from dataclasses import dataclass

from aiops_sdk import Volatile, contributes
from aiops_sdk.defs import stampers_v0

#: The number of activations that the process has built, written into each reply.
ACTIVATIONS = 0


@dataclass
class Config:
    name: str = "stamper-volatile"
    note: Volatile[str] = "a"
    suffix: str = ""


@contributes(stampers_v0.DEFINITION, config=Config)
class Stamper(stampers_v0.Stamper):
    def __init__(self):
        global ACTIVATIONS
        ACTIVATIONS += 1
        self.activations = ACTIVATIONS

    def registration_name(self, config):
        return config.name

    def stamp(self, ctx, body):
        if body == "slow":
            time.sleep(1.0)
        return f"{ctx.config.note} {ctx.config.suffix} {self.activations} {body}"
