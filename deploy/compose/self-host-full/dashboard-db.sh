#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The database of the dashboard server, which the image of kernel-db makes once, on an empty data
# directory: one database and one login on the same server (08-profiles-roadmap-adrs.md section 4.1).
set -eu
password=$(cat "${AIOPS_DB_FILES:-/run/aiops}/dashboard-password")
psql -v ON_ERROR_STOP=1 --quiet --no-password -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB" <<EOF
CREATE ROLE dashboard LOGIN PASSWORD '$password';
CREATE DATABASE dashboard OWNER dashboard;
REVOKE CONNECT ON DATABASE dashboard FROM PUBLIC;
EOF
