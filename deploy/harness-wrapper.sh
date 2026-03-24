#!/usr/bin/env bash
# harness-wrapper.sh — keeps the harness agent alive inside a tmux session.
#
# This script is intended to be run by systemd. It:
#   1. Creates (or reattaches to) a tmux session
#   2. Runs the harness binary, passing --resume <id> when a previous session exists
#   3. Restarts the binary on crash with exponential backoff (capped at 60s)
#   4. Sources environment from .harness/env if present

set -euo pipefail

# ---------------------------------------------------------------------------
# Configuration — override via environment or systemd drop-in
# ---------------------------------------------------------------------------
SESSION_NAME="${HARNESS_SESSION:-harness}"
BINARY="${HARNESS_BINARY:-/usr/local/bin/harness}"
WORKING_DIR="${HARNESS_WORKING_DIR:-$(pwd)}"
SESSION_FILE="${WORKING_DIR}/.harness/session_id"
ENV_FILE="${WORKING_DIR}/.harness/env"
LOG_DIR="${WORKING_DIR}/logs"
LOG_FILE="${LOG_DIR}/harness.log"

BACKOFF_INITIAL=2
BACKOFF_MAX=60
BACKOFF_MULTIPLIER=2

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------
log() {
    local ts
    ts="$(date '+%Y-%m-%d %H:%M:%S')"
    echo "[${ts}] $*" | tee -a "${LOG_FILE}"
}

ensure_dirs() {
    mkdir -p "${WORKING_DIR}/.harness/memory"
    mkdir -p "${WORKING_DIR}/.harness/rules"
    mkdir -p "${LOG_DIR}"
}

load_env() {
    if [[ -f "${ENV_FILE}" ]]; then
        log "Loading environment from ${ENV_FILE}"
        set -a
        # shellcheck disable=SC1090
        source "${ENV_FILE}"
        set +a
    fi
}

build_command() {
    local cmd="${BINARY}"

    if [[ -f "${SESSION_FILE}" ]]; then
        local sid
        sid="$(cat "${SESSION_FILE}")"
        if [[ -n "${sid}" ]]; then
            cmd="${cmd} --resume ${sid}"
            log "Resuming session: ${sid}"
        fi
    fi

    echo "${cmd}"
}

cleanup_tmux() {
    if tmux has-session -t "${SESSION_NAME}" 2>/dev/null; then
        tmux kill-session -t "${SESSION_NAME}" 2>/dev/null || true
    fi
}

# ---------------------------------------------------------------------------
# Main loop
# ---------------------------------------------------------------------------
main() {
    ensure_dirs
    load_env

    log "Harness wrapper starting"
    log "  binary:      ${BINARY}"
    log "  working_dir: ${WORKING_DIR}"
    log "  session:     ${SESSION_NAME}"

    local backoff="${BACKOFF_INITIAL}"

    # Clean up any stale tmux session from a previous run
    cleanup_tmux

    trap 'log "Caught signal, shutting down"; cleanup_tmux; exit 0' SIGTERM SIGINT SIGHUP

    while true; do
        local cmd
        cmd="$(build_command)"

        log "Starting tmux session '${SESSION_NAME}'"

        # Create a new detached tmux session running the harness binary.
        # If the session somehow already exists, send the command to it instead.
        tmux new-session -d -s "${SESSION_NAME}" -c "${WORKING_DIR}" "${cmd}" 2>/dev/null || \
            tmux send-keys -t "${SESSION_NAME}" "${cmd}" Enter

        # Wait for the tmux session to end (i.e. the binary exited)
        while tmux has-session -t "${SESSION_NAME}" 2>/dev/null; do
            sleep 5
        done

        log "Session ended (binary exited or crashed)"

        # Check if a new-session flag was dropped (intentional restart without resume)
        local new_session_flag="${WORKING_DIR}/.harness/new_session"
        if [[ -f "${new_session_flag}" ]]; then
            log "New-session flag detected, clearing session ID"
            rm -f "${SESSION_FILE}" "${new_session_flag}"
            backoff="${BACKOFF_INITIAL}"
        fi

        log "Restarting in ${backoff}s..."
        sleep "${backoff}"

        # Exponential backoff, capped
        backoff=$((backoff * BACKOFF_MULTIPLIER))
        if (( backoff > BACKOFF_MAX )); then
            backoff="${BACKOFF_MAX}"
        fi
    done
}

main "$@"
