# SPDX-License-Identifier: Apache-2.0
"""The generated module of each contrib and callback definition and major (ADR-048 decision
31; G4-D7).

A plugin imports the module of the definition that it contributes to, as
aiops_sdk.defs.echoers_v0, and declares its class over the base class that the module holds.
It names the key of a callback, as kv_v0.KV, in `needs` or `wants` of its declaration, and
reaches the client that the module holds as the attribute of the call context, `ctx.kv`.
"""
