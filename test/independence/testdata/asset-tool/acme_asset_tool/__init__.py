# SPDX-License-Identifier: Apache-2.0
"""The declarations of acme/asset-tool: one tool that says where a host stands and who looks after it.

The list of the hosts is the config of the row, so the tool reaches nothing over the network.
"""

import json
from dataclasses import dataclass, field

from aiops_sdk import contributes
from aiops_sdk.defs import tools_v0

NAME = "asset-lookup"
PARAMS = {
    "type": "object",
    "additionalProperties": False,
    "required": ["host"],
    "properties": {"host": {"type": "string", "description": "The name of the host, as the alert has it."}},
}


@dataclass
class Config:
    """Config is the row config."""

    #: The pillars whose runs get the tool.
    pillars: list[str] = field(default_factory=lambda: ["incident"])
    #: The hosts, each a line of its name, a colon and what is known of it.
    hosts: list[str] = field(default_factory=list)


@contributes(tools_v0.DEFINITION, config=Config)
class Assets(tools_v0.Tool):
    """Assets answers from the config that is live."""

    def registration_name(self, config):
        return NAME

    def registration_spec(self, config):
        return tools_v0.RegisterSpec(
            tool=tools_v0.ToolSpec(
                name=NAME,
                description="Says where a host stands and which team looks after it.",
                params=json.dumps(PARAMS),
                effects="read",
            ),
            options=tools_v0.Options(pillars=config.pillars),
        )

    def describe(self, ctx):
        """The tool has no prerequisite, so no tenant lacks one."""
        return False

    def invoke(self, ctx, id, name, args, subject):
        host = json.loads(args)["host"]
        for line in ctx.config.hosts:
            known, _, what = line.partition(":")
            if known.strip() == host:
                return tools_v0.InvokeResult(status="ok", body=f"{host}: {what.strip()}")
        return tools_v0.InvokeResult(status="ok", body=f"The list has no host {host}.")
