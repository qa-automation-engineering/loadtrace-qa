#!/usr/bin/env bash
set -euo pipefail

stand=$(dirname "$(realpath "${BASH_SOURCE[0]}")")
compose=(docker compose -f "$stand/compose.yaml")
"${compose[@]}" up -d --wait --wait-timeout 90 postgres healthy >&2
wait_for_owner() {
    local service=$1
    local address
    address=$("${compose[@]}" port "$service" 9966)
    [[ "$address" =~ ^127\.0\.0\.1:[0-9]+$ ]]
    for ((attempt=0; attempt<90; attempt++)); do
        if curl --silent --fail --max-time 2 "http://$address/petclinic/api/owners/1" >/dev/null; then
            printf 'http://%s\n' "$address"
            return
        fi
        sleep 1
    done
    "${compose[@]}" logs --tail 40 "$service" >&2
    return 1
}
healthy=$(wait_for_owner healthy)
if [[ "${PETCLINIC_PILOT:-false}" == true ]]; then
    "${compose[@]}" --profile pilot up -d --no-deps regressed >&2
    regressed=$(wait_for_owner regressed)
fi
if [[ -n "${GITHUB_ENV:-}" ]]; then
    printf 'PETCLINIC_HEALTHY=%s\nPETCLINIC_REGRESSED=%s\n' "$healthy" "${regressed:-}" >> "$GITHUB_ENV"
else
    printf 'export PETCLINIC_HEALTHY=%q\n' "$healthy"
    if [[ -n "${regressed:-}" ]]; then printf 'export PETCLINIC_REGRESSED=%q\n' "$regressed"; fi
fi
