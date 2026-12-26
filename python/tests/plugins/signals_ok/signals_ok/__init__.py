# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin signals_ok: a contribution to signals that reads what
examples/signal-ingest-remote reads in Go, so that one set of payloads holds both to the suite.
"""

import json
from dataclasses import dataclass
from datetime import UTC, datetime

from aiops_sdk import contributes
from aiops_sdk.defs import signals_v0

STATES = {"alarm.raised": "firing", "alarm.cleared": "resolved"}


@dataclass
class Config:
    name: str = "signals-ok"


def instant(text):
    """instant is a time of the sender as the wire has it, "" for none."""
    return datetime.fromisoformat(text).astimezone(UTC).isoformat() if text else ""


@contributes(signals_v0.DEFINITION, config=Config)
class Alarms(signals_v0.Ingest):
    def registration_name(self, config):
        return config.name

    def registration_spec(self, config):
        rules = [signals_v0.Rule(to="service", from_=["app"]), signals_v0.Rule(to="severity", from_=["grade"])]
        return signals_v0.RegisterSpec(
            routes=[signals_v0.Route(family="sample-alarms", auth=signals_v0.Auth(kind="bearer"), busy=503, default_label_map=rules)]
        )

    def parse(self, ctx, raw):
        try:
            payload = json.loads(raw.body)
            alarm = payload["alarm"]
            raised = instant(alarm["raised"])
            signal = signals_v0.Signal(
                kind="alert", state=STATES[payload["event"]], source_id=alarm["id"], idempotency_key=f"{alarm['id']}@{raised}",
                labels={**alarm.get("fields", {}), "grade": alarm["grade"]}, annotations={"summary": alarm["title"]},
                starts_at=raised, ends_at=instant(alarm.get("cleared")),
            )
            return signals_v0.Parsed(signals=[signal], truncated=payload["suppressed"])
        except (KeyError, TypeError, ValueError, AttributeError):
            raise signals_v0.PayloadError("the payload is no alarm") from None
