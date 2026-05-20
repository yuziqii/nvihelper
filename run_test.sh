#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
TEST_SCRIPT="${SCRIPT_DIR}/tools/gpu_kill_test.py"

if [ ! -f "$TEST_SCRIPT" ]; then
    echo "Error: ${TEST_SCRIPT} not found"
    exit 1
fi

usage() {
    cat <<EOF
Usage: $(basename "$0") [options]

Launch safe GPU test workers for nvihelper kill testing.

Options:
  -u, --user USER    Launch a worker as USER (default: current user).
                     Can be specified multiple times for multiple workers.
  -g, --gpu INDEX    Explicit GPU index (default: auto-pick idle GPUs).
  -m, --memory MiB   GPU memory to allocate per worker (default: 256).
  -d, --duration SEC Keep alive for SEC seconds (default: forever until killed).
  -D, --dry-run      Show planned launches without starting anything.
  -h, --help         Show this help message.

Examples:
  $(basename "$0")                                    # one worker as current user
  $(basename "$0") -u lc                              # one worker as user 'lc'
  $(basename "$0") -u "$USER" -u lc                   # two workers: current user + lc
  $(basename "$0") -g 0                               # force GPU 0
  $(basename "$0") -u "$USER" -g 0 -u lc -g 1         # userA on GPU0, userB on GPU1
  $(basename "$0") -D -u "$USER" -u lc                # dry-run first
EOF
    exit 0
}

# Parse arguments
USERS=()
GPUS=()
MEMORY_MIB=256
DURATION=0
DRY_RUN=false

while [[ $# -gt 0 ]]; do
    case "$1" in
        -u|--user)
            USERS+=("$2")
            shift 2
            ;;
        -g|--gpu)
            GPUS+=("$2")
            shift 2
            ;;
        -m|--memory)
            MEMORY_MIB="$2"
            shift 2
            ;;
        -d|--duration)
            DURATION="$2"
            shift 2
            ;;
        -D|--dry-run)
            DRY_RUN=true
            shift
            ;;
        -h|--help)
            usage
            ;;
        *)
            echo "Unknown option: $1"
            usage
            ;;
    esac
done

# Build command
CMD=("python3" "$TEST_SCRIPT" "launch")

if [ ${#USERS[@]} -gt 0 ]; then
    for u in "${USERS[@]}"; do
        CMD+=("--user" "$u")
    done
fi

if [ ${#GPUS[@]} -gt 0 ]; then
    for g in "${GPUS[@]}"; do
        CMD+=("--gpu" "$g")
    done
fi

CMD+=("--memory-mib" "$MEMORY_MIB")

if [ "$DURATION" -gt 0 ]; then
    CMD+=("--duration" "$DURATION")
fi

if [ "$DRY_RUN" = true ]; then
    CMD+=("--dry-run")
fi

# Execute
echo "Running: ${CMD[*]}"
echo
exec "${CMD[@]}"
