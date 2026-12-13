# SPDX-License-Identifier: Apache-2.0
"""The corpus case of decision 27: every key of decision 25 in one file.

The config holds the property that `capabilities.network` names, so step 1 of plugin
check holds the pointer to the schema (ADR-048 decision 4).
"""

from dataclasses import dataclass

from aiops_sdk import contributes
from aiops_sdk.defs import echoers_v0


@dataclass
class Config:
    name: str = "ticket-connector"
    endpoint: str = "https://jira.example.com"


@contributes(echoers_v0.DEFINITION, config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg
