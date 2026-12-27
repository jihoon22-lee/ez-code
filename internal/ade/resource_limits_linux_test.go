package ade

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ez-code/internal/acp"
)

func TestResourceLimiterStatusAndWrapping(t *testing.T) {
	t.Setenv("EZ_CODE_MEMORY_MAX_MB", "1024")
	t.Setenv("EZ_CODE_CPU_QUOTA_PCT", "150")
	t.Setenv("EZ_CODE_TASKS_MAX", "64")
	t.Setenv("EZ_CODE_WORKER_IDLE_SECONDS", "600")

	status := resourceLimiterStatus()
	if status.Mode != "cgroup-v2" && status.Mode != "rlimit-fallback" {
		t.Fatalf("unexpected limiter mode: %+v", status)
	}
	if status.MemoryMaxMB != 1024 || status.CPUQuotaPct != 150 || status.TasksMax != 64 || status.WorkerIdleSec != 600 {
		t.Fatalf("unexpected limiter policy fields: %+v", status)
	}
	if configuredWorkerIdle() != 10*time.Minute {
		t.Fatalf("configuredWorkerIdle = %v, want 10m", configuredWorkerIdle())
	}

	policy := currentResourcePolicy()
	bin, args, extraEnv := wrapWithResourceLimits(policy, "/bin/echo", []string{"hi"})
	if status.Mode == "cgroup-v2" {
		if !strings.Contains(bin, "systemd-run") || !slices.Contains(args, "-p=MemoryMax=1024M") || !slices.Contains(args, "-p=CPUQuota=150%") {
			t.Fatalf("unexpected cgroup-v2 wrap: bin=%q args=%v", bin, args)
		}
	} else {
		if bin != "/bin/echo" || !slices.Contains(extraEnv, "EZ_CODE_RLIMIT_AS_MB=1024") {
			t.Fatalf("unexpected rlimit fallback wrap: bin=%q args=%v env=%v", bin, args, extraEnv)
		}
	}

	// Zero caps leaves invocation completely untouched.
	bin0, args0, env0 := wrapWithResourceLimits(resourceLimitPolicy{}, "/bin/echo", []string{"hi"})
	if bin0 != "/bin/echo" || !slices.Equal(args0, []string{"hi"}) || len(env0) != 0 {
		t.Fatalf("unlimited wrap mutated command: %q %v %v", bin0, args0, env0)
	}
}

func TestACPReapIdleSessionsPreservesActiveAndReleasesStale(t *testing.T) {
	a := &acpAdapter{
		sessions: map[string]*acpSession{
			"idle-old": {
				ID:       "idle-old",
				lastUsed: time.Now().Add(-15 * time.Minute),
				calls:    map[string]acpCall{"c1": {}},
				plan:     []acp.PlanEntry{{Content: "step"}},
				ToolMeta: map[string]acpToolMeta{"c1": {}},
			},
			"active-old": {
				ID:       "active-old",
				Active:   true,
				lastUsed: time.Now().Add(-15 * time.Minute),
				calls:    map[string]acpCall{"c2": {}},
			},
			"idle-fresh": {
				ID:       "idle-fresh",
				lastUsed: time.Now().Add(-2 * time.Minute),
				calls:    map[string]acpCall{"c3": {}},
			},
		},
	}

	reaped := a.reapIdleSessions(10 * time.Minute)
	if reaped != 1 {
		t.Fatalf("reaped = %d, want 1", reaped)
	}
	if a.sessions["idle-old"].calls != nil || a.sessions["idle-old"].plan != nil || a.sessions["idle-old"].ToolMeta != nil {
		t.Fatal("stale idle session caches were not released")
	}
	if len(a.sessions["active-old"].calls) != 1 {
		t.Fatal("active session calls were unexpectedly cleared")
	}
	if len(a.sessions["idle-fresh"].calls) != 1 {
		t.Fatal("fresh idle session calls were unexpectedly cleared")
	}
}
