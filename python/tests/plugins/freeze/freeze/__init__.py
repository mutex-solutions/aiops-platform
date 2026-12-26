# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin freeze: a listener on each of the two gates of a write
(ADR-066 decision 7), and no contribution. A listener takes the call context and then what the gate
asks, and its answer is a verdict.
"""

import datetime

from aiops_sdk import listens
from aiops_sdk.defs import approval_v0, changes_v0


@listens(approval_v0.APPROVAL_GATES, "window")
def no_approval_on_a_sunday(ctx, digest, action_class, targets, requester, at_unix_nanos):
    if len(digest) != 32 or not all(t.partition(":")[2] for t in targets) or "#" not in requester:
        raise ValueError("the gate asked something else")
    at = datetime.datetime.fromtimestamp(at_unix_nanos / 1e9, datetime.timezone.utc)
    return "deny" if at.weekday() == 6 else "allow"


@listens(changes_v0.CHANGE_PRE_DISPATCH, "policy")
def two_for_a_delete(ctx, digest, action_class, targets, requester):
    if action_class == "silent":
        return None  # which is no verdict, so the gate denies
    if action_class == "broken":
        raise RuntimeError("the policy engine does not answer")
    return "raise" if action_class.startswith("delete-") else "allow"
