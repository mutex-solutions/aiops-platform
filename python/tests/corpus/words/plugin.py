# SPDX-License-Identifier: Apache-2.0
"""The corpus case of decision 27: each string that a reader would type, in a default.

The strings stand in the `tested` entries of the integration, in the description of the
manifest and here, one field each, so the command writes each of them as a quoted string
and the reader gives back the string that the input holds.
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "words"
    env: str = "${env:X}"
    zero_padded: str = "0755"
    hexed: str = "0x1F"
    one_dot_zero: str = "1.0"
    one_e3: str = "1e3"
    date: str = "2001-12-14"
    no: str = "no"
    null: str = "null"
    off: str = "off"
    on: str = "on"
    true: str = "true"
    yes: str = "yes"
    tilde: str = "~"


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
