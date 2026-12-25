# SPDX-License-Identifier: Apache-2.0
"""The declarations of example/notifier-remote-python, a notifier that runs in a process of its
own (ADR-066 decisions 7 and 12). It is what examples/notifier-remote is in Go: it writes each
message as one JSON line to its standard output, where the container runtime of the site keeps it,
and in the quiet hours of its config it has every notice but the most severe wait.

What both see is scrubbed: the kernel sends no text that aiops/pii-pseudonym did not go over.
"""

import hashlib
import sys
import threading
import time
from dataclasses import dataclass, field

from google.protobuf.json_format import MessageToJson

from aiops_sdk import contributes, listens
from aiops_sdk.defs import notifiers_v0

#: How many messages the notifier knows, so that one that is sent again is written once. The
#: dispatcher remembers them too, over a restart.
REMEMBER = 4096


@dataclass
class Config:
    """Config is the row config."""

    #: The name that the notifier registers under: a target of the site.
    name: str = "notifier-remote-python"
    #: The classes that it takes: incident, approval, digest. It delivers to no single person, so a
    #: page to it is refused.
    receives: list[str] = field(default_factory=lambda: ["incident", "approval", "digest"])
    #: The hours of the day, in UTC, between which a notice below P1 waits. The same hour twice is
    #: no quiet time.
    quiet_from: int = 0
    quiet_to: int = 0


@contributes(notifiers_v0.DEFINITION, config=Config)
class Channel(notifiers_v0.Notifier):
    """Channel writes each message as one JSON line."""

    def __init__(self):
        self.lock = threading.Lock()
        self.sent: dict[str, None] = {}

    def registration_name(self, config):
        """registration_name is the target that the row config names."""
        return config.name

    def registration_spec(self, config):
        """registration_spec says what the target takes, and that it has no thread, no edit, no
        button and no way to one person."""
        return notifiers_v0.RegisterSpec(receives=config.receives, capabilities=notifiers_v0.Capabilities())

    def send(self, ctx, notification):
        """send writes the message and returns its id, a digest of all that it holds. One instance
        is for one tenant, which no call names, so the key of a message is its id only with the
        content beside it."""
        line = MessageToJson(notification, preserving_proto_field_name=True, indent=None)
        ident = hashlib.sha256(notification.SerializeToString(deterministic=True)).hexdigest()[:32]
        with self.lock:
            if ident not in self.sent:
                sys.stdout.write(line + "\n")
                sys.stdout.flush()
                self.sent[ident] = None
                if len(self.sent) > REMEMBER:
                    del self.sent[next(iter(self.sent))]
        return ident


@listens(notifiers_v0.NOTIFY_PRE_SEND, "window", config=Config)
def quiet_hours(ctx, target, severity, incident_key):
    """quiet_hours has a notice below P1 wait while it is quiet. It can hold a notice back and
    never send one sooner."""
    if severity != "P1" and quiet(time.gmtime().tm_hour, ctx.config.quiet_from, ctx.config.quiet_to):
        return "delay"
    return "allow"


def quiet(hour, start, end):
    """quiet reports whether hour is in the hours from start up to end, over midnight where end is less."""
    if start <= end:
        return start <= hour < end
    return hour >= start or hour < end
