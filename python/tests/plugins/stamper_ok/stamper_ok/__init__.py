# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin stamper_ok.

One contribution to the registry stampers, whose config names the registration
(ADR-048 decisions 31 to 36).
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import stampers_v0


@dataclass
class Config:
    name: str = "stamper-ok"
    suffix: str = ""


@contributes(stampers_v0.DEFINITION, config=Config)
class Stamper(stampers_v0.Stamper):
    def registration_name(self, config):
        return config.name

    def stamp(self, ctx, body):
        return f"{body}{ctx.config.suffix}"
