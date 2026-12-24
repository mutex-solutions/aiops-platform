# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin secrets_user: a contribution to echoers that makes no
callback, and one listener, which plugin check runs once, at step 4. So the callbacks of a
run are those of one call: the secret api-token, and a key of kv that holds its value, which
no report may show."""

from aiops_sdk import contributes, listens
from aiops_sdk.defs import echoers_v0, kv_v0, secrets_v0
from defs import probe_v0


@contributes(echoers_v0.DEFINITION)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return "secrets-user"

    def echo(self, ctx, msg):
        return msg


@listens(probe_v0.PROBE_SEEN, "early", needs=(kv_v0.KV, secrets_v0.SECRETS), wants=(probe_v0.PROBE,))
def seen(ctx, msg):
    token = ctx.secrets.get("api-token")
    if token is None:
        raise RuntimeError("no secret api-token")
    ctx.kv.set("session-" + token.decode(), b"", 0)
    return msg
