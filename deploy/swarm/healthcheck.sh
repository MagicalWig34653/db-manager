#!/bin/sh
# Readiness check of the app service: the binary asks its own readiness endpoint.
# The alpine image has no bash, so this runs with /bin/sh.
exec db-manager healthcheck
