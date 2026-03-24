#!/usr/bin/env bash
# install.sh — set up a new Harness agent deployment.
#
# Usage:
#   sudo ./install.sh <agent_name>
#
# What it does:
#   1. Creates the agent user (if needed)
#   2. Builds the directory structure under /opt/ai/bots/<agent_name>/
#   3. Copies template rules files into .harness/rules/
#   4. Installs the systemd service (template unit, instantiated per agent)
#   5. Enables and starts the service
#
# Prerequisites:
#   - The harness binary must be at /usr/local/bin/harness (or set HARNESS_BINARY)
#   - Ollama should be installed and running (optional but expected)
#   - Run as root or with sudo

set -euo pipefail

# ---------------------------------------------------------------------------
# Constants
# ---------------------------------------------------------------------------
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEMPLATES_DIR="${SCRIPT_DIR}/templates"
BINARY="${HARNESS_BINARY:-/usr/local/bin/harness}"
BASE_DIR="/opt/ai/bots"
SERVICE_NAME="harness@.service"
SERVICE_DEST="/etc/systemd/system/${SERVICE_NAME}"

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------
info()  { echo -e "\033[1;34m[info]\033[0m  $*"; }
ok()    { echo -e "\033[1;32m[ok]\033[0m    $*"; }
warn()  { echo -e "\033[1;33m[warn]\033[0m  $*"; }
err()   { echo -e "\033[1;31m[error]\033[0m $*" >&2; }
die()   { err "$@"; exit 1; }

usage() {
    echo "Usage: sudo $0 <agent_name>"
    echo ""
    echo "Creates a new Harness agent deployment at ${BASE_DIR}/<agent_name>"
    exit 1
}

# ---------------------------------------------------------------------------
# Preflight
# ---------------------------------------------------------------------------
preflight() {
    if [[ $EUID -ne 0 ]]; then
        die "This script must be run as root (use sudo)"
    fi

    if [[ $# -lt 1 ]]; then
        usage
    fi

    if ! command -v tmux &>/dev/null; then
        die "tmux is required but not installed. Install it: apt install tmux"
    fi
}

# ---------------------------------------------------------------------------
# Setup
# ---------------------------------------------------------------------------
create_user() {
    local agent="$1"

    if id "${agent}" &>/dev/null; then
        info "User '${agent}' already exists"
    else
        info "Creating user '${agent}'"
        useradd --system --shell /bin/bash --home-dir "${BASE_DIR}/${agent}" --create-home "${agent}"
        ok "User '${agent}' created"
    fi
}

create_directories() {
    local agent="$1"
    local agent_dir="${BASE_DIR}/${agent}"

    info "Creating directory structure at ${agent_dir}"

    mkdir -p "${agent_dir}/.harness/memory"
    mkdir -p "${agent_dir}/.harness/rules"
    mkdir -p "${agent_dir}/logs"
    mkdir -p "${agent_dir}/plans"
    mkdir -p "${agent_dir}/repos"

    ok "Directories created"
}

install_templates() {
    local agent="$1"
    local rules_dir="${BASE_DIR}/${agent}/.harness/rules"

    info "Installing template files"

    for template in "${TEMPLATES_DIR}"/*.md; do
        local filename
        filename="$(basename "${template}")"
        local dest="${rules_dir}/${filename}"

        if [[ -f "${dest}" ]]; then
            warn "${filename} already exists, skipping"
        else
            cp "${template}" "${dest}"
            ok "Installed ${filename}"
        fi
    done
}

install_wrapper() {
    local agent="$1"
    local agent_dir="${BASE_DIR}/${agent}"
    local wrapper_dest="${agent_dir}/deploy"

    info "Installing wrapper script"

    mkdir -p "${wrapper_dest}"
    cp "${SCRIPT_DIR}/harness-wrapper.sh" "${wrapper_dest}/harness-wrapper.sh"
    chmod +x "${wrapper_dest}/harness-wrapper.sh"

    ok "Wrapper installed at ${wrapper_dest}/harness-wrapper.sh"
}

install_service() {
    local agent="$1"

    info "Installing systemd service"

    cp "${SCRIPT_DIR}/harness.service" "${SERVICE_DEST}"
    systemctl daemon-reload
    ok "Service file installed at ${SERVICE_DEST}"
}

set_permissions() {
    local agent="$1"
    local agent_dir="${BASE_DIR}/${agent}"

    info "Setting ownership"
    chown -R "${agent}:${agent}" "${agent_dir}"
    ok "Ownership set to ${agent}:${agent}"
}

create_env_file() {
    local agent="$1"
    local env_file="${BASE_DIR}/${agent}/.harness/env"

    if [[ -f "${env_file}" ]]; then
        info "Environment file already exists, skipping"
        return
    fi

    info "Creating environment file template"
    cat > "${env_file}" <<'ENVEOF'
# Harness agent environment
# Uncomment and set values as needed

# OLLAMA_HOST=http://127.0.0.1:11434
# TELEGRAM_BOT_TOKEN=
# HARNESS_MODEL=qwen3:32b
ENVEOF

    ok "Environment template created at ${env_file}"
}

enable_service() {
    local agent="$1"

    info "Enabling and starting harness@${agent}"
    systemctl enable "harness@${agent}"
    systemctl start "harness@${agent}"
    ok "Service harness@${agent} is active"
}

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
print_summary() {
    local agent="$1"
    local agent_dir="${BASE_DIR}/${agent}"

    echo ""
    echo "========================================"
    echo " Harness agent '${agent}' installed"
    echo "========================================"
    echo ""
    echo " Directory:  ${agent_dir}"
    echo " Service:    harness@${agent}"
    echo " Wrapper:    ${agent_dir}/deploy/harness-wrapper.sh"
    echo " Rules:      ${agent_dir}/.harness/rules/"
    echo " Env file:   ${agent_dir}/.harness/env"
    echo " Logs:       ${agent_dir}/logs/harness.log"
    echo ""
    echo " Commands:"
    echo "   systemctl status harness@${agent}"
    echo "   journalctl -u harness@${agent} -f"
    echo "   tmux attach -t harness"
    echo ""
    echo " Next steps:"
    echo "   1. Edit ${agent_dir}/.harness/env with your config"
    echo "   2. Edit the rules files in ${agent_dir}/.harness/rules/"
    echo "   3. Restart: systemctl restart harness@${agent}"
    echo ""
}

# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------
main() {
    preflight "$@"

    local agent="$1"

    # Validate agent name (alphanumeric, underscores, hyphens)
    if [[ ! "${agent}" =~ ^[a-zA-Z][a-zA-Z0-9_-]*$ ]]; then
        die "Invalid agent name '${agent}'. Use alphanumeric characters, underscores, or hyphens. Must start with a letter."
    fi

    echo ""
    info "Installing Harness agent: ${agent}"
    echo ""

    create_user "${agent}"
    create_directories "${agent}"
    install_templates "${agent}"
    install_wrapper "${agent}"
    create_env_file "${agent}"
    install_service "${agent}"
    set_permissions "${agent}"
    enable_service "${agent}"
    print_summary "${agent}"
}

main "$@"
