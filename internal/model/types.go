package model

import "time"

type GPUSummary struct {
	Index       string
	UUID        string
	Name        string
	Temperature string
	Utilization string
	MemoryUsed  string
	MemoryTotal string
}

type GPUProcess struct {
	GPUUUID       string
	GPUIndex      string
	PID           int
	ProcessName   string
	Command       string
	User          string
	UsedGPUMemory string
}

type Snapshot struct {
	GPUs       []GPUSummary
	Processes  []GPUProcess
	RefreshedAt time.Time
}