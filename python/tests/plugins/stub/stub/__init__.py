# SPDX-License-Identifier: Apache-2.0
"""The declarations of the stub plugin.

One contribution to the registry echoers whose call raises, so that the suite of the
definition fails with one line per obligation and the fixture of the Python tests has a
plugin whose step 5 fails (ADR-048 decisions 31 to 36; lane M4).
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "stub"


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        raise NotImplementedError
