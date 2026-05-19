# nvitop-helper

Small Linux-only NVIDIA GPU terminal helper focused on one missing workflow from nvitop: selecting an active GPU process and sending `SIGTERM` directly from the UI.

## Scope

- Show current GPU status from `nvidia-smi`
- Show only active GPU compute processes
- Move selection with the arrow keys
- Press `Delete` to confirm and send `SIGTERM`
- Refresh automatically every 2 seconds

## Requirements

- Linux
- NVIDIA driver with `nvidia-smi` available in `PATH`
- Go 1.22+ to build

## Build

```bash
go build ./...
```

## Run

```bash
go run .
```

## Keys

- `Up` / `Down`: move selection
- `Delete`: open kill confirmation
- `Enter`: confirm kill
- `Esc`: cancel confirmation
- `r`: refresh now
- `q`: quit

## Notes

- The current MVP uses `nvidia-smi --query-compute-apps`, so it only shows active compute workloads.
- Sending `SIGTERM` will fail for processes you do not own unless the program is run with sufficient privileges.