# SPDX-License-Identifier: Apache-2.0
"""Runs the plugin, which the entrypoint names as `python -m example_notifier_remote_python`.

The declarations are those of the package that this module belongs to, and serve()
reads them from it (ADR-041 decision 29; G4-D19).
"""

if __name__ == "__main__":
    from aiops_sdk import serve

    serve()
