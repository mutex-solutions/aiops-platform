# SPDX-License-Identifier: Apache-2.0
"""The stamper of the S2b exit: the row name and the CRC-32 of the UTF-8 body.

P2 writes this file over the __main__ module of the skeleton, which holds the
declarations and the program (ADR-061 decision 51).
"""

import zlib
from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import stampers_v0


@dataclass
class Config:
    """Config is the row config: the name the stamper registers under."""

    name: str = "stamper-remote"


@contributes(stampers_v0.DEFINITION, config=Config)
class Stamper(stampers_v0.Stamper):
    """Stamper stamps bodies during the activation of the plugin that registered it."""

    def registration_name(self, config):
        """Return the name that the stamper registers under."""
        return config.name

    def stamp(self, ctx, body):
        """Produce one stable line for each body."""
        return f"{ctx.config.name}:{zlib.crc32(body.encode('utf-8')) & 0xFFFFFFFF:08x}"


if __name__ == "__main__":
    from aiops_sdk import serve

    serve()
