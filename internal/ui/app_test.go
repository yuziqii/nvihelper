package ui

import (
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"nvihelper/internal/model"
)

func TestRenderSectionsRespectNarrowWidth(t *testing.T) {
	application := &app{
		width:  60,
		height: 20,
		selected: 1,
		statusLine: "Refreshed 13:29:42 • 8 GPU process(es)",
		state: model.Snapshot{
			RefreshedAt: time.Now(),
			GPUs: []model.GPUSummary{
				{Index: "0", Name: "NVIDIA A100-SXM4-80GB", Temperature: "43", Utilization: "49", MemoryUsed: "6355", MemoryTotal: "81920"},
				{Index: "1", Name: "NVIDIA A100-SXM4-80GB", Temperature: "39", Utilization: "24", MemoryUsed: "4623", MemoryTotal: "81920"},
			},
			Processes: []model.GPUProcess{
				{GPUIndex: "0", PID: 2449732, User: "wyc", UsedGPUMemory: "6346", ProcessName: "python", Command: "python /home/wyc/MatrixWorld/data.py"},
				{GPUIndex: "1", PID: 2449733, User: "wyc", UsedGPUMemory: "4614", ProcessName: "python", Command: "python /home/wyc/MatrixWorld/data.py"},
			},
		},
	}

	sections := []string{
		application.renderHeader(),
		application.renderGPUs(),
		application.renderProcesses(10),
		application.renderFooter(),
	}

	for _, section := range sections {
		for _, line := range strings.Split(section, "\n") {
			if got := visibleWidth(line); got > application.width {
				t.Fatalf("line width %d exceeds terminal width %d: %q", got, application.width, stripANSI(line))
			}
		}
	}
}

func TestRenderSectionsRespectVeryNarrowWidth(t *testing.T) {
	application := &app{
		width:  40,
		height: 16,
		selected: 0,
		statusLine: "Refreshed 13:29:42 • 8 GPU process(es)",
		state: model.Snapshot{
			GPUs: []model.GPUSummary{{Index: "0", Name: "NVIDIA A100-SXM4-80GB", Temperature: "43", Utilization: "49", MemoryUsed: "6355", MemoryTotal: "81920"}},
			Processes: []model.GPUProcess{{GPUIndex: "0", PID: 2449732, UsedGPUMemory: "6346", ProcessName: "python", Command: "python /home/wyc/MatrixWorld/data.py"}},
		},
	}

	sections := []string{
		application.renderHeader(),
		application.renderGPUs(),
		application.renderProcesses(8),
		application.renderFooter(),
	}

	for _, section := range sections {
		for _, line := range strings.Split(section, "\n") {
			if got := visibleWidth(line); got > application.width {
				t.Fatalf("line width %d exceeds terminal width %d: %q", got, application.width, stripANSI(line))
			}
		}
		if strings.Contains(section, "┌") && !strings.Contains(section, "└") {
			t.Fatalf("panel missing closing border: %q", stripANSI(section))
		}
	}
}

func TestRenderPanelKeepsBordersAligned(t *testing.T) {
	panel := renderPanel("GPU STATUS", []string{"row one", "row two"}, 60)
	for _, line := range strings.Split(panel, "\n") {
		if got := visibleWidth(line); got != 60 {
			t.Fatalf("panel line width = %d, want 60: %q", got, stripANSI(line))
		}
	}
}

func TestSelectedProcessRowStaysInsidePanel(t *testing.T) {
	application := &app{
		width:    60,
		height:   20,
		selected: 0,
		state: model.Snapshot{
			Processes: []model.GPUProcess{{
				GPUIndex:      "0",
				PID:           2449732,
				User:          "wyc",
				UsedGPUMemory: "6346",
				ProcessName:   "python",
				Command:       "python /home/wyc/MatrixWorld/data/run_mast3r.py --ids seg_0001",
			}},
		},
	}

	panel := application.renderProcesses(8)
	for _, line := range strings.Split(panel, "\n") {
		if got := visibleWidth(line); got != 60 {
			t.Fatalf("process panel line width = %d, want 60: %q", got, stripANSI(line))
		}
	}
}

func TestSelectedProcessHighlightsMatchingGPU(t *testing.T) {
	application := &app{
		width:    80,
		height:   20,
		selected: 1,
		state: model.Snapshot{
			GPUs: []model.GPUSummary{
				{Index: "0", Name: "NVIDIA A100-SXM4-80GB", Temperature: "43", Utilization: "49", MemoryUsed: "6355", MemoryTotal: "81920"},
				{Index: "1", Name: "NVIDIA A100-SXM4-80GB", Temperature: "39", Utilization: "24", MemoryUsed: "4623", MemoryTotal: "81920"},
			},
			Processes: []model.GPUProcess{
				{GPUIndex: "0", PID: 2449732, UsedGPUMemory: "6346", ProcessName: "python", Command: "python a.py"},
				{GPUIndex: "1", PID: 2449733, UsedGPUMemory: "4614", ProcessName: "python", Command: "python b.py"},
			},
		},
	}

	panel := application.renderGPUs()
	lines := strings.Split(panel, "\n")
	var gpu0Line string
	var gpu1Line string
	for _, line := range lines {
		plain := stripANSI(line)
		if strings.Contains(plain, "GPU 0") {
			gpu0Line = line
		}
		if strings.Contains(plain, "GPU 1") {
			gpu1Line = line
		}
	}

	if !strings.Contains(stripANSI(gpu1Line), "▶GPU 1") {
		t.Fatalf("selected GPU row not highlighted: %q", stripANSI(gpu1Line))
	}
	if strings.Contains(stripANSI(gpu0Line), "▶GPU 0") {
		t.Fatalf("unexpected highlight on non-selected GPU row: %q", stripANSI(gpu0Line))
	}
}

func TestTerminateProcessFallsBackToSudo(t *testing.T) {
	oldSignalKill := signalKill
	oldRequestElevatedKill := requestElevatedKill
	defer func() {
		signalKill = oldSignalKill
		requestElevatedKill = oldRequestElevatedKill
	}()

	signalKill = func(pid int, sig syscall.Signal) error {
		return syscall.EPERM
	}
	sudoCalled := false
	requestElevatedKill = func(a *app, process model.GPUProcess) error {
		sudoCalled = true
		return nil
	}

	message := (&app{}).terminateProcess(model.GPUProcess{PID: 1234, User: "other"})
	if !sudoCalled {
		t.Fatal("expected sudo fallback to be attempted")
	}
	if !strings.Contains(message, "via sudo") {
		t.Fatalf("expected sudo success message, got %q", message)
	}
}

func TestTerminateProcessSuggestsRunningWithSudo(t *testing.T) {
	oldSignalKill := signalKill
	oldRequestElevatedKill := requestElevatedKill
	defer func() {
		signalKill = oldSignalKill
		requestElevatedKill = oldRequestElevatedKill
	}()

	signalKill = func(pid int, sig syscall.Signal) error {
		return syscall.EPERM
	}
	requestElevatedKill = func(a *app, process model.GPUProcess) error {
		return errors.New("sudo password required")
	}

	message := (&app{}).terminateProcess(model.GPUProcess{PID: 1234, User: "alice"})
	if !strings.Contains(message, "enter your sudo password") {
		t.Fatalf("expected sudo guidance, got %q", message)
	}
}