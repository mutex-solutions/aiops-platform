# SPDX-License-Identifier: Apache-2.0
"""The declarations of example/stamper-remote: the remote Python stamper of the S2b test
release, which stamps a body with the name of its config and the CRC-32 of the body
(ADR-060 decision 37; ADR-048 decisions 31 and 47; G4-D23).

It is what examples/stamper is in Go: the same stamp, served over the remote protocol by
`python -m example_stamper_remote`.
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
        """registration_name returns the name that the stamper registers under."""
        return config.name

    def stamp(self, ctx, body):
        """Stamp returns the name and the CRC-32 of the body, as examples/stamper does.

        One line, not empty, and the same each time for the same body (ADR-060 decision 37;
        G4-D23).
        """
        return f"{ctx.config.name}:{zlib.crc32(body.encode('utf-8')) & 0xFFFFFFFF:08x}"

