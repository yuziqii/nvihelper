package proc

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"nvitop-helper/internal/model"
)

func EnrichProcesses(processes []model.GPUProcess) []model.GPUProcess {
	enriched := make([]model.GPUProcess, 0, len(processes))
	for _, process := range processes {
		process.Command = readCommand(process.PID, process.ProcessName)
		process.User = readUser(process.PID)
		enriched = append(enriched, process)
	}

	return enriched
}

func readCommand(pid int, fallback string) string {
	path := filepath.Join("/proc", fmt.Sprintf("%d", pid), "cmdline")
	data, err := os.ReadFile(path)
	if err == nil {
		parts := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			return strings.Join(parts, " ")
		}
	}

	commPath := filepath.Join("/proc", fmt.Sprintf("%d", pid), "comm")
	comm, err := os.ReadFile(commPath)
	if err == nil {
		text := strings.TrimSpace(string(comm))
		if text != "" {
			return text
		}
	}

	return fallback
}

func readUser(pid int) string {
	path := filepath.Join("/proc", fmt.Sprintf("%d", pid), "status")
	data, err := os.ReadFile(path)
	if err != nil {
		return "-"
	}

	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			break
		}

		account, err := user.LookupId(fields[1])
		if err == nil && account.Username != "" {
			return account.Username
		}

		return fields[1]
	}

	return "-"
}