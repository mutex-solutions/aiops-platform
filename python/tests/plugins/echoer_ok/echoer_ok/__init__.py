# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin echoer_ok.

One contribution to the registry echoers, whose config names the registration, and no
callback: the smallest plugin that the Python job serves and checks (ADR-048 decisions 31
to 36).
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "echoer-ok"
    prefix: str = ""


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return f"{ctx.config.prefix}{msg}"
