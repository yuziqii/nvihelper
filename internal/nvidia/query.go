package nvidia

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"nvitop-helper/internal/model"
)

const gpuQuery = "index,uuid,name,temperature.gpu,utilization.gpu,memory.used,memory.total"
const processQuery = "gpu_uuid,pid,process_name,used_gpu_memory"

func LoadSnapshot() (model.Snapshot, error) {
	gpus, err := queryGPUs()
	if err != nil {
		return model.Snapshot{}, err
	}

	processes, err := queryProcesses(gpus)
	if err != nil {
		return model.Snapshot{}, err
	}

	return model.Snapshot{GPUs: gpus, Processes: processes}, nil
}

func queryGPUs() ([]model.GPUSummary, error) {
	records, err := runCSVQuery("--query-gpu=" + gpuQuery)
	if err != nil {
		return nil, err
	}

	gpus := make([]model.GPUSummary, 0, len(records))
	for _, record := range records {
		if len(record) < 7 {
			continue
		}

		gpus = append(gpus, model.GPUSummary{
			Index:       strings.TrimSpace(record[0]),
			UUID:        strings.TrimSpace(record[1]),
			Name:        strings.TrimSpace(record[2]),
			Temperature: strings.TrimSpace(record[3]),
			Utilization: strings.TrimSpace(record[4]),
			MemoryUsed:  strings.TrimSpace(record[5]),
			MemoryTotal: strings.TrimSpace(record[6]),
		})
	}

	return gpus, nil
}

func queryProcesses(gpus []model.GPUSummary) ([]model.GPUProcess, error) {
	indexByUUID := make(map[string]string, len(gpus))
	for _, gpu := range gpus {
		indexByUUID[gpu.UUID] = gpu.Index
	}

	records, err := runCSVQuery("--query-compute-apps=" + processQuery)
	if err != nil {
		if strings.Contains(err.Error(), "No running compute processes found") {
			return nil, nil
		}
		return nil, err
	}

	processes := make([]model.GPUProcess, 0, len(records))
	for _, record := range records {
		if len(record) < 4 {
			continue
		}

		pid, err := strconv.Atoi(strings.TrimSpace(record[1]))
		if err != nil {
			continue
		}

		uuid := strings.TrimSpace(record[0])
		processes = append(processes, model.GPUProcess{
			GPUUUID:       uuid,
			GPUIndex:      indexByUUID[uuid],
			PID:           pid,
			ProcessName:   strings.TrimSpace(record[2]),
			UsedGPUMemory: strings.TrimSpace(record[3]),
		})
	}

	return processes, nil
}

func runCSVQuery(queryArg string) ([][]string, error) {
	cmd := exec.Command(
		"nvidia-smi",
		queryArg,
		"--format=csv,noheader,nounits",
	)

	output, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(output))
		if trimmed == "" {
			return nil, fmt.Errorf("run nvidia-smi: %w", err)
		}
		return nil, fmt.Errorf("run nvidia-smi: %s", trimmed)
	}

	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		return nil, nil
	}

	reader := csv.NewReader(bytes.NewBufferString(trimmed))
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("parse nvidia-smi csv: %w", err)
	}

	return records, nil
}