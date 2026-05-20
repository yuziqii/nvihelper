#!/usr/bin/env python3

from __future__ import annotations

import argparse
import ctypes
import getpass
import os
from pathlib import Path
import re
import shlex
import signal
import subprocess
import sys
import time


class KillTestError(RuntimeError):
	pass


class GPUInfo:
	def __init__(self, index: int, name: str, utilization: int, memory_used: int, memory_total: int) -> None:
		self.index = index
		self.name = name
		self.utilization = utilization
		self.memory_used = memory_used
		self.memory_total = memory_total

	def sort_key(self) -> tuple[int, int, int]:
		return (self.utilization, self.memory_used, self.index)

	def summary(self) -> str:
		return f"GPU {self.index} {self.name} util={self.utilization}% mem={self.memory_used}/{self.memory_total} MiB"


class CUDADriver:
	def __init__(self) -> None:
		self.lib = ctypes.CDLL("libcuda.so.1")
		self.cu_init = self._bind(["cuInit"], ctypes.c_int, [ctypes.c_uint])
		self.cu_device_get = self._bind(["cuDeviceGet"], ctypes.c_int, [ctypes.POINTER(ctypes.c_int), ctypes.c_int])
		self.cu_ctx_create = self._bind(["cuCtxCreate_v2", "cuCtxCreate"], ctypes.c_int, [ctypes.POINTER(ctypes.c_void_p), ctypes.c_uint, ctypes.c_int])
		self.cu_ctx_destroy = self._bind(["cuCtxDestroy_v2", "cuCtxDestroy"], ctypes.c_int, [ctypes.c_void_p])
		self.cu_mem_alloc = self._bind(["cuMemAlloc_v2", "cuMemAlloc"], ctypes.c_int, [ctypes.POINTER(ctypes.c_uint64), ctypes.c_size_t])
		self.cu_mem_free = self._bind(["cuMemFree_v2", "cuMemFree"], ctypes.c_int, [ctypes.c_uint64])
		self.cu_memset_d8 = self._bind(["cuMemsetD8_v2", "cuMemsetD8"], ctypes.c_int, [ctypes.c_uint64, ctypes.c_ubyte, ctypes.c_size_t])

	def _bind(self, names: list[str], restype: object, argtypes: list[object]):
		for name in names:
			func = getattr(self.lib, name, None)
			if func is not None:
				func.restype = restype
				func.argtypes = argtypes
				return func
		raise KillTestError(f"missing CUDA symbol: {', '.join(names)}")

	def check(self, code: int, action: str) -> None:
		if code != 0:
			raise KillTestError(f"{action} failed with CUDA error {code}")

	def allocate(self, gpu_index: int, memory_mib: int) -> tuple[ctypes.c_void_p, int]:
		self.check(self.cu_init(0), "cuInit")
		device = ctypes.c_int()
		self.check(self.cu_device_get(ctypes.byref(device), gpu_index), f"cuDeviceGet({gpu_index})")

		context = ctypes.c_void_p()
		self.check(self.cu_ctx_create(ctypes.byref(context), 0, device), "cuCtxCreate")

		allocation_size = memory_mib * 1024 * 1024
		memory = ctypes.c_uint64()
		self.check(self.cu_mem_alloc(ctypes.byref(memory), allocation_size), "cuMemAlloc")
		self.check(self.cu_memset_d8(memory.value, 0, allocation_size), "cuMemsetD8")
		return context, memory.value

	def free(self, context: ctypes.c_void_p | None, memory: int | None) -> None:
		if memory:
			self.cu_mem_free(memory)
		if context:
			self.cu_ctx_destroy(context)


def parse_args() -> argparse.Namespace:
	parser = argparse.ArgumentParser(description="Launch safe GPU test processes for nvihelper kill testing")
	subparsers = parser.add_subparsers(dest="command", required=True)

	launch = subparsers.add_parser("launch", help="Pick idle GPUs and launch test workers")
	launch.add_argument("--user", action="append", dest="users", help="User to launch a worker as; repeat for multiple users")
	launch.add_argument("--gpu", action="append", dest="gpus", type=int, help="Explicit GPU index to use; repeat to match each user")
	launch.add_argument("--memory-mib", type=int, default=256, help="GPU memory to allocate per worker")
	launch.add_argument("--duration", type=int, default=0, help="Seconds to keep the worker alive; 0 means until killed")
	launch.add_argument("--max-util", type=int, default=5, help="Only consider GPUs at or below this utilization")
	launch.add_argument("--max-used-mib", type=int, default=1024, help="Only consider GPUs at or below this used memory")
	launch.add_argument("--dry-run", action="store_true", help="Show planned launches without starting anything")

	worker = subparsers.add_parser("worker", help="Internal worker that creates a CUDA context and sleeps")
	worker.add_argument("--gpu", type=int, required=True)
	worker.add_argument("--memory-mib", type=int, required=True)
	worker.add_argument("--duration", type=int, default=0)
	worker.add_argument("--label", required=True)

	return parser.parse_args()


def query_gpus() -> list[GPUInfo]:
	command = [
		"nvidia-smi",
		"--query-gpu=index,name,utilization.gpu,memory.used,memory.total",
		"--format=csv,noheader,nounits",
	]
	completed = subprocess.run(command, check=True, capture_output=True, text=True)
	entries: list[GPUInfo] = []
	for raw_line in completed.stdout.strip().splitlines():
		parts = [part.strip() for part in raw_line.split(",")]
		if len(parts) != 5:
			continue
		entries.append(GPUInfo(index=int(parts[0]), name=parts[1], utilization=int(parts[2]), memory_used=int(parts[3]), memory_total=int(parts[4])))
	return entries


def choose_gpus(all_gpus: list[GPUInfo], requested: list[int] | None, count: int, max_util: int, max_used_mib: int) -> list[GPUInfo]:
	by_index = {gpu.index: gpu for gpu in all_gpus}
	if requested:
		selected: list[GPUInfo] = []
		for gpu_index in requested:
			gpu = by_index.get(gpu_index)
			if gpu is None:
				raise KillTestError(f"GPU {gpu_index} does not exist")
			if gpu.utilization > max_util or gpu.memory_used > max_used_mib:
				raise KillTestError(f"GPU {gpu_index} is not idle enough: {gpu.summary()}")
			selected.append(gpu)
		if len(selected) != count:
			raise KillTestError(f"requested {len(selected)} GPUs for {count} worker(s); the counts must match")
		return selected

	candidates = [gpu for gpu in all_gpus if gpu.utilization <= max_util and gpu.memory_used <= max_used_mib]
	candidates.sort(key=GPUInfo.sort_key)
	if len(candidates) < count:
		summaries = "\n".join(gpu.summary() for gpu in all_gpus)
		raise KillTestError(
			f"not enough idle GPUs for {count} worker(s) with util<={max_util}% and mem<={max_used_mib} MiB\n{summaries}"
		)
	return candidates[:count]


def sanitize_label(label: str) -> str:
	return re.sub(r"[^A-Za-z0-9_.-]+", "-", label)


def build_worker_command(gpu: int, memory_mib: int, duration: int, label: str) -> list[str]:
	command = [sys.executable, str(Path(__file__).resolve()), "worker", "--gpu", str(gpu), "--memory-mib", str(memory_mib), "--label", label]
	if duration > 0:
		command.extend(["--duration", str(duration)])
	return command


def launch_worker(user_name: str, gpu: GPUInfo, memory_mib: int, duration: int, dry_run: bool) -> None:
	timestamp = int(time.time())
	label = sanitize_label(f"kill-test-{user_name}-gpu{gpu.index}-{timestamp}")
	log_path = Path(f"/tmp/{label}.log")
	pid_path = Path(f"/tmp/{label}.pid")
	worker_command = build_worker_command(gpu.index, memory_mib, duration, label)
	worker_shell = " ".join(shlex.quote(part) for part in worker_command)
	background = (
		f"rm -f {shlex.quote(str(pid_path))}; "
		f"nohup env -u CUDA_VISIBLE_DEVICES CUDA_DEVICE_ORDER=PCI_BUS_ID {worker_shell} "
		f"> {shlex.quote(str(log_path))} 2>&1 < /dev/null & echo $! > {shlex.quote(str(pid_path))}"
	)

	current_user = getpass.getuser()
	if user_name == current_user:
		launch_command = ["sh", "-lc", background]
	else:
		launch_command = ["sudo", "-u", user_name, "--", "sh", "-lc", background]

	print(f"plan: user={user_name} gpu={gpu.index} mem={memory_mib}MiB log={log_path}")
	if dry_run:
		print("command:", " ".join(shlex.quote(part) for part in launch_command))
		return

	subprocess.run(launch_command, check=True)
	pid = pid_path.read_text(encoding="utf-8").strip() if pid_path.exists() else "unknown"
	print(f"launched {label}: user={user_name} gpu={gpu.index} pid={pid} log={log_path}")


def handle_launch(args: argparse.Namespace) -> int:
	users = args.users or [getpass.getuser()]
	all_gpus = query_gpus()
	requested_gpus = args.gpus or []
	selected_gpus = choose_gpus(all_gpus, requested_gpus, len(users), args.max_util, args.max_used_mib)

	print("safe GPUs selected:")
	for gpu in selected_gpus:
		print("  ", gpu.summary())

	for user_name, gpu in zip(users, selected_gpus, strict=True):
		launch_worker(user_name, gpu, args.memory_mib, args.duration, args.dry_run)

	if args.dry_run:
		print("dry-run only; nothing launched")
	else:
		print("test workers launched; use nvihelper to verify kill behavior")
	return 0


def handle_worker(args: argparse.Namespace) -> int:
	stop = False

	def request_stop(signum, _frame):
		nonlocal stop
		stop = True

	signal.signal(signal.SIGTERM, request_stop)
	signal.signal(signal.SIGINT, request_stop)

	driver = CUDADriver()
	context = None
	memory = None
	try:
		context, memory = driver.allocate(args.gpu, args.memory_mib)
		print(
			f"{args.label}: pid={os.getpid()} user={getpass.getuser()} gpu={args.gpu} allocated={args.memory_mib}MiB",
			flush=True,
		)
		deadline = time.monotonic() + args.duration if args.duration > 0 else None
		while not stop:
			if deadline is not None and time.monotonic() >= deadline:
				break
			time.sleep(1)
		return 0
	finally:
		driver.free(context, memory)


def main() -> int:
	args = parse_args()
	try:
		if args.command == "launch":
			return handle_launch(args)
		if args.command == "worker":
			return handle_worker(args)
		raise KillTestError(f"unknown command: {args.command}")
	except (KillTestError, subprocess.CalledProcessError, OSError) as error:
		print(f"gpu_kill_test.py: {error}", file=sys.stderr)
		return 1


if __name__ == "__main__":
	raise SystemExit(main())