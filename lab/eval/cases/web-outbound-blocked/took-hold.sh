#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
nft list table inet site_out | grep -q drop
