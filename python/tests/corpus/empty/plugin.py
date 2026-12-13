# SPDX-License-Identifier: Apache-2.0
"""The corpus case of decision 27: an empty optional string reads as absent.

The description, the name of the publisher and the url of the support are empty strings,
and the manifest as read leaves each of them out (ADR-048 decision 3).
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "empty"
    note: str = ""


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
