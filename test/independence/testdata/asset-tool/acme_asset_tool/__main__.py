# SPDX-License-Identifier: Apache-2.0
"""Runs the plugin, which the entrypoint names as `python -m acme_asset_tool`."""

if __name__ == "__main__":
    from aiops_sdk import serve

    serve()
