# SPDX-License-Identifier: Apache-2.0
"""The Python SDK of the platform.

A plugin imports this package, declares its contributions with the decorators, and runs
``serve()``. The manifest writer, the fixture and the generated module of each definition
and major land with the tests that need them.
"""

from ._decl import contributes, listens
from ._schema import Tenant, Volatile
from .serve import serve

__all__ = ["Tenant", "Volatile", "contributes", "listens", "serve"]
