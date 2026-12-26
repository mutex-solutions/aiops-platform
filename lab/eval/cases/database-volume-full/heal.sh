#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# The files are removed with the switch, and by the next turn of an archive that was started again.
set -eu
until kubectl -n shop exec shop-db-0 -c archive -- /shop switch keep-all off; do sleep 5; done
