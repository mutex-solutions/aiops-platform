# SPDX-License-Identifier: Apache-2.0
"""The corpus case of decision 27: a default of each scalar type.

A bool, an int, a float and a str default are written as `default`, and no other default
is: the two fields of a list and of a mapping take none (ADR-048 decision 35).
"""

from dataclasses import dataclass, field

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "defaults"
    flag: bool = True
    count: int = 7
    ratio: float = 0.5
    text: str = "plain"
    items: list[str] = field(default_factory=list)
    table: dict[str, int] = field(default_factory=dict)


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
