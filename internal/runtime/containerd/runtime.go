package runtime

import (
	"context"
	"io"
	"strings"
)

// ContainerSpec describes a container to launch via containerd.
type ContainerSpec struct {
	ReplicaID     string
	ServiceID     string
	ServiceName   string
	Image         string
	OverlayIP     string
	NetnsPath     string
	Env           map[string]string
	Command       []string
	MemoryLimitMB int64
	CPULimit      float64
	Ports         []int32
}

// ContainerInfo captures live state of a managed container.
type ContainerInfo struct {
	ReplicaID   string
	ServiceID   string
	ContainerID string
	Image       string
	OverlayIP   string
	Status      string // "pulling", "starting", "running", "stopped", "failed"
	PID         int32
	CPUPercent  float64
	MemoryMB    int64
	Message     string
}

// LogLine represents a single line of container output.
type LogLine struct {
	Stream      string // "stdout", "stderr", "system"
	Line        string
	TimestampMs int64
}

// LogHandler receives live container log lines as they arrive.
type LogHandler func(replicaID, serviceID string, line LogLine)

// Runtime abstracts containerd execution (real containerd v2 socket vs simulated dev mode).
type Runtime interface {
	Driver() string
	SetLogHandler(fn LogHandler)
	PullImage(ctx context.Context, ref string, onProgress func(string)) (string, error)
	ImportImage(ctx context.Context, tarReader io.Reader, tag string) error
	StartContainer(ctx context.Context, spec ContainerSpec) (*ContainerInfo, error)
	StopContainer(ctx context.Context, replicaID string) error
	ListContainers() []*ContainerInfo
	GetLogs(replicaID string, tail int) []LogLine
	Close() error
}

// NormalizeImageRef expands shorthand Docker image references (e.g. "nginx:alpine")
// into fully-qualified OCI references required by containerd.
func NormalizeImageRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	parts := strings.Split(ref, "/")
	if len(parts) == 1 {
		ref = "docker.io/library/" + ref
	} else if len(parts) == 2 && !strings.Contains(parts[0], ".") && !strings.Contains(parts[0], ":") && parts[0] != "localhost" {
		ref = "docker.io/" + ref
	}
	// Add :latest if no tag or digest specified
	lastSlash := strings.LastIndex(ref, "/")
	tail := ref[lastSlash+1:]
	if !strings.Contains(tail, ":") && !strings.Contains(tail, "@") {
		ref += ":latest"
	}
	return ref
}
