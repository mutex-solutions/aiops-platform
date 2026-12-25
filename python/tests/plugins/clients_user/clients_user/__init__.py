# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin clients_user: one contribution to echoers whose
call names the part to run, through the callback clients of its call context alone."""

import json
import logging

from aiops_sdk import contributes, errors
from aiops_sdk.defs import blob_v0, echoers_v0, kv_v0, metrics_v0, secrets_v0, tenants_v0, tracer_v0


@contributes(
    echoers_v0.DEFINITION,
    needs=(kv_v0.KV, blob_v0.BLOB, secrets_v0.SECRETS, tenants_v0.TENANTS),
    wants=(metrics_v0.METRICS, tracer_v0.TRACER),
)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        logging.getLogger("clients_user").info("registers")
        return "clients"

    def echo(self, ctx, msg):
        return json.dumps(getattr(self, msg)(ctx), default=bytes.hex)

    def data(self, ctx):
        """data reads and writes kv, blob and secrets."""
        out = []
        for client in (ctx.kv, ctx.blob):
            extra = (0,) if client is ctx.kv else ()
            verb = client.set if client is ctx.kv else client.put
            out += [client.get("k"), verb("k", b"a\x00\xff", *extra), client.get("k")]
            out += [verb("empty", b"", *extra), client.get("empty"), client.delete("k"), client.get("k")]
        return out + [ctx.secrets.get("api-token"), ctx.secrets.get("absent")]

    def tenant(self, ctx):
        """tenant reads the record of the tenant, and again with a request that names another."""
        named = tenants_v0.InfoReply(id="globex", plan="other", status="other", cohort="other").SerializeToString()
        again = tenants_v0.InfoReply.FromString(ctx.tenants.call("Info", named, handle=b"globex"))
        return [ctx.tenants.info(), (again.id, again.plan, again.status, again.cohort)]

    def refused(self, ctx):
        """refused returns the reason or the text of each callback that is refused."""

        def outcome(call):
            try:
                return call()
            except errors.RemoteError as exc:
                return exc.reason or str(exc)
            except Exception as exc:
                return str(exc)

        return [
            outcome(lambda: ctx.blob.put("big", bytes(errors.MESSAGE_BYTES))),
            outcome(lambda: ctx.kv.set("", b"", 0)),
            outcome(lambda: ctx.kv.get("\ud800")),
        ]

    def telemetry(self, ctx):
        """telemetry writes one of each metric, two spans, the second inside the first, and two log lines."""
        with ctx.tracer.span("outer", step=1):
            ctx.metrics.counter("aiops_clients_calls_total", zone="b", area="a")
            ctx.metrics.gauge("aiops_clients_depth_count", 2.5)
            try:
                with ctx.tracer.span("inner"):
                    ctx.metrics.histogram("aiops_clients_call_seconds", 0.3)
                    raise ValueError("the inner work failed")
            except ValueError:
                ctx.log.exception("the call %s failed", 7)

    def last(self, ctx):
        """last leaves a span and a line for the unload."""
        with ctx.tracer.span("left"):
            ctx.log.warning("the last line")
