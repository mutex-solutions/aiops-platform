# SPDX-License-Identifier: Apache-2.0
"""The remote Python test consumer of the callbacks of S3 and S5 (ADR-064 decision 39), which does
what test/remotewire/internal/callbacks does in Go.

It is an echoer. Each call makes one operation, the one of the row config, in which a
message that is a JSON object replaces the fields that it has. A message whose "to" names
another echoer does nothing.
"""

import dataclasses
import json

from aiops_sdk import contributes, errors
from aiops_sdk.defs import audit_v0, blob_v0, echoers_v0, kv_v0, metrics_v0, secrets_v0, tenants_v0, tracer_v0

NAME = "callbacks-user"


@dataclasses.dataclass
class Config:
    op: str = ""
    key: str = ""
    value: str = ""
    fail: bool = False


def found(value):
    """found is the text of value, or what a get of nothing answers."""
    return "not found" if value is None else value.decode()


@contributes(
    echoers_v0.DEFINITION,
    needs=(audit_v0.AUDIT, kv_v0.KV, blob_v0.BLOB, secrets_v0.SECRETS),
    wants=(metrics_v0.METRICS, tracer_v0.TRACER),
    config=Config,
)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return NAME

    def echo(self, ctx, msg):
        asked = json.loads(msg) if msg.startswith("{") else {}
        if asked.pop("to", NAME) != NAME:
            return ""
        fields = {f.name: asked.get(f.name, getattr(ctx.config, f.name)) for f in dataclasses.fields(Config)}
        r = Config(**fields)
        out = self.do(ctx, r)
        if r.fail:
            raise RuntimeError("the call fails after its operation")
        return out or ""

    def do(self, ctx, r):
        """do makes the operation of r and returns its answer, None for none."""
        key, value = r.key, r.value.encode()
        match r.op:
            case "":
                return None
            case "kv.set":
                return ctx.kv.set(key, value, 0)
            case "kv.get":
                return found(ctx.kv.get(key))
            case "kv.delete":
                return ctx.kv.delete(key)
            case "blob.put":
                return ctx.blob.put(key, value)
            case "blob.get":
                return found(ctx.blob.get(key))
            case "blob.delete":
                return ctx.blob.delete(key)
            case "secrets.get":
                return found(ctx.secrets.get(key))
            case "audit.append":
                return ctx.audit.append("somebody", key, r.value, {"by": NAME})
            case "secrets.put":
                return self.put_secret(ctx, r)
            case "tenants.info":  # the manifest does not use it
                try:
                    tenants_v0.Client(ctx.secrets._activation, str(tenants_v0.DEFINITION), ctx.secrets._deadline, ctx.secrets._cancelled).info()
                except errors.RemoteError as exc:
                    return str(exc)
                raise RuntimeError("the kernel answered a callback that uses does not list")
            case "telemetry":
                with ctx.tracer.span("aiops_callbacks_call", key=key):
                    ctx.metrics.counter("aiops_callbacks_calls_total", key=key)
                    ctx.log.info("callbacks telemetry %s", key)
                return None
        raise ValueError(f"no operation {r.op!r}")

    def put_secret(self, ctx, r):
        """put_secret tries to write a secret both ways, with the client, which has no such
        method, and with a callback that the wire form does not have."""
        if hasattr(ctx.secrets, "put"):
            raise RuntimeError("the client of secrets has a put")
        try:
            ctx.secrets.call("Put", secrets_v0.GetReply(value=r.value.encode(), found=True).SerializeToString())
        except errors.RemoteError as exc:
            return f"client: no such method; kernel: {exc}"
        raise RuntimeError("the kernel took a Put of a secret")
