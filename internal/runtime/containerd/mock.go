package runtime

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"sync"
	"time"
)

type mockContainer struct {
	info   *ContainerInfo
	logs   []LogLine
	cancel context.CancelFunc
}

// MockRuntime simulates containerd container lifecycle and streams realistic logs/metrics.
// Used automatically in --simulate mode or when containerd socket is unavailable in dev environments.
type MockRuntime struct {
	mu         sync.RWMutex
	images     map[string]bool
	containers map[string]*mockContainer
	logHandler LogHandler
	nextPID    int32
}

func NewMockRuntime() *MockRuntime {
	return &MockRuntime{
		images:     make(map[string]bool),
		containers: make(map[string]*mockContainer),
		nextPID:    10400,
	}
}

func (m *MockRuntime) Driver() string { return "simulated-containerd" }

func (m *MockRuntime) SetLogHandler(fn LogHandler) {
	m.mu.Lock()
	m.logHandler = fn
	m.mu.Unlock()
}

func (m *MockRuntime) PullImage(ctx context.Context, ref string, onProgress func(string)) (string, error) {
	fullRef := NormalizeImageRef(ref)
	m.mu.RLock()
	exists := m.images[fullRef] || m.images[ref]
	m.mu.RUnlock()
	if exists {
		if onProgress != nil {
			onProgress(fmt.Sprintf("[containerd] image %s already cached in local content store", fullRef))
		}
		return fullRef, nil
	}

	if onProgress != nil {
		onProgress(fmt.Sprintf("[containerd] resolving manifest for %s...", fullRef))
	}
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf("[containerd] unpacking overlayfs snapshot layers for %s...", fullRef))
	}
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	m.mu.Lock()
	m.images[fullRef] = true
	m.images[ref] = true
	m.mu.Unlock()
	return fullRef, nil
}

func (m *MockRuntime) ImportImage(ctx context.Context, tarReader io.Reader, tag string) error {
	if tarReader != nil {
		_, _ = io.Copy(io.Discard, tarReader)
	}
	m.mu.Lock()
	m.images[tag] = true
	m.mu.Unlock()
	return nil
}

func (m *MockRuntime) StartContainer(ctx context.Context, spec ContainerSpec) (*ContainerInfo, error) {
	m.mu.Lock()
	m.nextPID += int32(3 + rand.Intn(17))
	pid := m.nextPID
	containerID := "vxp-" + spec.ReplicaID
	if existing, ok := m.containers[spec.ReplicaID]; ok {
		existing.cancel()
	}

	runCtx, cancel := context.WithCancel(context.Background())
	port := int32(80)
	if len(spec.Ports) > 0 {
		port = spec.Ports[0]
	}

	info := &ContainerInfo{
		ReplicaID:   spec.ReplicaID,
		ServiceID:   spec.ServiceID,
		ContainerID: containerID,
		Image:       spec.Image,
		OverlayIP:   spec.OverlayIP,
		Status:      "running",
		PID:         pid,
		CPUPercent:  float64(2+rand.Intn(14)) + rand.Float64(),
		MemoryMB:    int64(24 + rand.Intn(96)),
		Message:     fmt.Sprintf("running on %s:%d (vxlan netns %s)", spec.OverlayIP, port, spec.NetnsPath),
	}
	mc := &mockContainer{
		info:   info,
		logs:   make([]LogLine, 0, 32),
		cancel: cancel,
	}
	m.containers[spec.ReplicaID] = mc
	m.mu.Unlock()

	m.emit(spec.ReplicaID, spec.ServiceID, "system", fmt.Sprintf("containerd task %s started (pid=%d, image=%s)", containerID, pid, spec.Image))
	m.emit(spec.ReplicaID, spec.ServiceID, "system", fmt.Sprintf("attached VXLAN interface eth0 -> %s (netns=%s)", spec.OverlayIP, spec.NetnsPath))
	m.emit(spec.ReplicaID, spec.ServiceID, "stdout", fmt.Sprintf("[%s] server listening on %s:%d", spec.ServiceName, spec.OverlayIP, port))

	go func() {
		ticker := time.NewTicker(12 * time.Second)
		defer ticker.Stop()
		reqCount := 1
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				m.mu.Lock()
				if cur, ok := m.containers[spec.ReplicaID]; ok {
					cur.info.CPUPercent = float64(1+rand.Intn(18)) + float64(rand.Intn(9))/10.0
					cur.info.MemoryMB = int64(28 + rand.Intn(88))
				}
				m.mu.Unlock()
				reqCount += 1 + rand.Intn(4)
				m.emit(spec.ReplicaID, spec.ServiceID, "stdout",
					fmt.Sprintf("[%s] health=ok overlay_ip=%s handled_requests=%d latency=%dms",
						spec.ServiceName, spec.OverlayIP, reqCount, 2+rand.Intn(14)))
			}
		}
	}()

	cp := *info
	return &cp, nil
}

func (m *MockRuntime) emit(replicaID, serviceID, stream, msg string) {
	line := LogLine{
		Stream:      stream,
		Line:        msg,
		TimestampMs: time.Now().UnixMilli(),
	}
	m.mu.Lock()
	if mc, ok := m.containers[replicaID]; ok {
		mc.logs = append(mc.logs, line)
		if len(mc.logs) > 500 {
			mc.logs = mc.logs[len(mc.logs)-500:]
		}
	}
	handler := m.logHandler
	m.mu.Unlock()
	if handler != nil {
		handler(replicaID, serviceID, line)
	}
}

func (m *MockRuntime) StopContainer(ctx context.Context, replicaID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mc, ok := m.containers[replicaID]; ok {
		mc.cancel()
		delete(m.containers, replicaID)
	}
	return nil
}

func (m *MockRuntime) ListContainers() []*ContainerInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ContainerInfo, 0, len(m.containers))
	for _, mc := range m.containers {
		cp := *mc.info
		out = append(out, &cp)
	}
	return out
}

func (m *MockRuntime) GetLogs(replicaID string, tail int) []LogLine {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mc, ok := m.containers[replicaID]
	if !ok {
		return nil
	}
	logs := mc.logs
	if tail > 0 && len(logs) > tail {
		logs = logs[len(logs)-tail:]
	}
	out := make([]LogLine, len(logs))
	copy(out, logs)
	return out
}

func (m *MockRuntime) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, mc := range m.containers {
		mc.cancel()
		delete(m.containers, id)
	}
	return nil
}
