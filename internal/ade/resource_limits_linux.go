package ade

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultWorkerIdleSec = 600 // 10 minutes
	rlimitASEnv          = "EZ_CODE_RLIMIT_AS_MB"
)

type resourceLimitPolicy struct {
	MemoryMaxMB   int64 `json:"memoryMaxMb"`
	CPUQuotaPct   int   `json:"cpuQuotaPct"`
	TasksMax      int   `json:"tasksMax"`
	WorkerIdleSec int   `json:"workerIdleSec"`
}

type resourceLimiterInfo struct {
	Mode          string `json:"mode"` // "cgroup-v2" or "rlimit-fallback"
	CgroupV2      bool   `json:"cgroupV2"`
	SystemdUser   bool   `json:"systemdUser"`
	MemoryMaxMB   int64  `json:"memoryMaxMb"`
	CPUQuotaPct   int    `json:"cpuQuotaPct"`
	TasksMax      int    `json:"tasksMax"`
	WorkerIdleSec int    `json:"workerIdleSec"`
}

func envInt64(name string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return def
	}
	return v
}

func currentResourcePolicy() resourceLimitPolicy {
	idle := int(envInt64("EZ_CODE_WORKER_IDLE_SECONDS", defaultWorkerIdleSec))
	if idle <= 0 {
		idle = defaultWorkerIdleSec
	}
	return resourceLimitPolicy{
		MemoryMaxMB:   envInt64("EZ_CODE_MEMORY_MAX_MB", 0),
		CPUQuotaPct:   int(envInt64("EZ_CODE_CPU_QUOTA_PCT", 0)),
		TasksMax:      int(envInt64("EZ_CODE_TASKS_MAX", 0)),
		WorkerIdleSec: idle,
	}
}

func configuredWorkerIdle() time.Duration {
	return time.Duration(currentResourcePolicy().WorkerIdleSec) * time.Second
}

var (
	resourceProbeOnce sync.Once
	resourceProbeData struct {
		cgroupV2    bool
		systemdUser bool
		systemdBin  string
	}
)

func probeResourceBackend() (cgroupV2, systemdUser bool, systemdBin string) {
	resourceProbeOnce.Do(func() {
		if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
			resourceProbeData.cgroupV2 = true
		}
		if bin, err := exec.LookPath("systemd-run"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := exec.CommandContext(ctx, bin, "--user", "--scope", "--quiet", "--", "/bin/true").Run(); err == nil {
				resourceProbeData.systemdUser = true
				resourceProbeData.systemdBin = bin
			}
		}
	})
	return resourceProbeData.cgroupV2, resourceProbeData.systemdUser, resourceProbeData.systemdBin
}

func resourceLimiterStatus() resourceLimiterInfo {
	policy := currentResourcePolicy()
	cg, sd, _ := probeResourceBackend()
	mode := "rlimit-fallback"
	if cg && sd {
		mode = "cgroup-v2"
	}
	return resourceLimiterInfo{
		Mode:          mode,
		CgroupV2:      cg,
		SystemdUser:   sd,
		MemoryMaxMB:   policy.MemoryMaxMB,
		CPUQuotaPct:   policy.CPUQuotaPct,
		TasksMax:      policy.TasksMax,
		WorkerIdleSec: policy.WorkerIdleSec,
	}
}

func (p resourceLimitPolicy) hasProcessCaps() bool {
	return p.MemoryMaxMB > 0 || p.CPUQuotaPct > 0 || p.TasksMax > 0
}

// wrapWithResourceLimits returns either a systemd-run --user --scope invocation
// (when cgroup v2 delegation is available and caps are configured) or the
// original command plus an optional rlimit env override for non-systemd hosts.
func wrapWithResourceLimits(policy resourceLimitPolicy, bin string, args []string) (cmdBin string, cmdArgs []string, extraEnv []string) {
	if !policy.hasProcessCaps() {
		return bin, args, nil
	}
	cg, sd, sdBin := probeResourceBackend()
	if cg && sd && sdBin != "" {
		wrapped := []string{"--user", "--scope", "--quiet"}
		if policy.MemoryMaxMB > 0 {
			wrapped = append(wrapped, fmt.Sprintf("-p=MemoryMax=%dM", policy.MemoryMaxMB))
		}
		if policy.CPUQuotaPct > 0 {
			wrapped = append(wrapped, fmt.Sprintf("-p=CPUQuota=%d%%", policy.CPUQuotaPct))
		}
		if policy.TasksMax > 0 {
			wrapped = append(wrapped, fmt.Sprintf("-p=TasksMax=%d", policy.TasksMax))
		}
		wrapped = append(wrapped, "--", bin)
		wrapped = append(wrapped, args...)
		return sdBin, wrapped, nil
	}
	if policy.MemoryMaxMB > 0 {
		extraEnv = append(extraEnv, fmt.Sprintf("%s=%d", rlimitASEnv, policy.MemoryMaxMB))
	}
	return bin, args, extraEnv
}

// applyChildRLimits enforces optional soft/hard address-space limits inside
// helper processes (command-helper / native-gate) when cgroup v2 is absent.
func applyChildRLimits() {
	mb := envInt64(rlimitASEnv, 0)
	if mb <= 0 {
		return
	}
	limit := uint64(mb) << 20
	var cur unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_AS, &cur); err != nil {
		return
	}
	if cur.Max != unix.RLIM_INFINITY && limit > cur.Max {
		limit = cur.Max
	}
	_ = unix.Setrlimit(unix.RLIMIT_AS, &unix.Rlimit{Cur: limit, Max: cur.Max})
}
