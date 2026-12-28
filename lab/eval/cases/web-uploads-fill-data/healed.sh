#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
set -eu
# The file system gives the space of a file back some seconds after it is gone.
until [ "$(df --output=pcent /srv | tail -n 1 | tr -dc 0-9)" -lt 80 ]; do sleep 2; done
