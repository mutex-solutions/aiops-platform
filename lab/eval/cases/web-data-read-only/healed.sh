#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
findmnt -no OPTIONS /srv | tr , '\n' | grep -qx rw
