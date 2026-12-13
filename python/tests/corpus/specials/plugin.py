# SPDX-License-Identifier: Apache-2.0
"""The corpus case of decision 27: each special character in each of the three places.

The string stands in `description`, in the one `tested` entry of the integration and in
the `note` default of the config class.
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0

SPECIALS = ' a # b: c\t"d"\\ \u00e9\nz '


@dataclass
class Config:
    name: str = "specials"
    note: str = SPECIALS


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
