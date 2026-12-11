# SPDX-License-Identifier: Apache-2.0
"""Runs the fixture, which its entrypoint names as `python -m acme_pyprobe`."""

if __name__ == "__main__":
    from aiops_sdk import serve

    serve()
