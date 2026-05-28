# nvihelper

Lightweight NVIDIA GPU monitor and process manager in the terminal.  
View GPU status, select active processes, and send `SIGTERM` with a single keystroke — no mouse needed.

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
go build -o nvihelper .
```

## Run

```bash
go run .
```

Or run the built binary directly:

```bash
./nvihelper
```

## Keys

- `Up` / `Down`: move selection
- `Delete`: open kill confirmation
- `Enter`: confirm kill
- `Esc`: cancel confirmation
- `r`: refresh now
- `q`: quit

## Kill Test Helper

Use the helper below to launch safe, synthetic GPU processes for kill testing. It only picks GPUs that are currently idle enough by default, so it avoids busy cards unless you explicitly override the GPU choice.

Dry-run first to see which GPUs would be used:

```bash
python3 tools/gpu_kill_test.py launch --dry-run --user yuziqi --user lc
```

Launch one test process for `yuziqi` and one for `lc` on separate idle GPUs:

```bash
python3 tools/gpu_kill_test.py launch --user yuziqi --user lc --memory-mib 256
```

Launch a short-lived test process only for the current user:

```bash
python3 tools/gpu_kill_test.py launch --memory-mib 256 --duration 120
```

Notes:

- The launcher checks `nvidia-smi` and only uses GPUs with utilization `<= 5%` and used memory `<= 1024 MiB` by default.
- If you ask it to launch a worker for another user such as `lc`, it uses `sudo -u lc` and may prompt for your password.
- Each worker creates a real CUDA context and allocates GPU memory, so it will show up in `nvihelper` as a killable GPU process.
- Worker logs and pid files are written under `/tmp/` with names like `kill-test-<user>-gpu<idx>-<timestamp>`.

## Notes

- The current MVP uses `nvidia-smi --query-compute-apps`, so it only shows active compute workloads.
- Sending `SIGTERM` will fail for processes you do not own unless the program is run with sufficient privileges.