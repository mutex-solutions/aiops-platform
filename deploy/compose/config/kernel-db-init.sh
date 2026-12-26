#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# The database init of the site, which the image runs once, on an empty data directory: the
# bootstrap file of the release for the role prefix of the bundle aiops-base, then the
# passwords of its five logins, which prepare.sh wrote for the kernel and for the dashboards
# (ADR-064 decision 23).
set -eu
PGOPTIONS='-c aiops.bootstrap_role_prefix=aiops_' psql -v ON_ERROR_STOP=1 --quiet --no-password \
  -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB" -f "${AIOPS_DB_FILES:-/run/aiops}/bootstrap.sql" -f "${AIOPS_DB_FILES:-/run/aiops}/passwords.sql"
