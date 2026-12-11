# SPDX-License-Identifier: Apache-2.0
"""The program of the stamper volatile plugin: serve(), on the count that AIOPS_PYTHON_CALLS names."""

from __future__ import annotations

import os

if __name__ == "__main__":
    from aiops_sdk import serve

    serve(calls=int(os.environ.get("AIOPS_PYTHON_CALLS", "32")))
