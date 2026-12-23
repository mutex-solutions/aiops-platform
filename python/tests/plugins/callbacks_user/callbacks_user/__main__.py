# SPDX-License-Identifier: Apache-2.0
"""Runs the plugin, which the entrypoint names as `python -m callbacks_user`.

The module is imported without starting the plugin, since the command reads the
declarations of the package alone (ADR-048 decision 26; ADR-041 decision 29).
"""

if __name__ == "__main__":
    from aiops_sdk import serve

    serve()
