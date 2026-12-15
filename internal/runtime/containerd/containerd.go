package runtime

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"syscall"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/defaults"
	"github.com/containerd/containerd/v2/pkg/cio"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/pkg/oci"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

const DefaultNamespace = "vexpaas"

type managedContainer struct {
	info *ContainerInfo
	logs []LogLine
}

// ContainerdRuntime drives a real containerd v2 daemon via its gRPC UNIX socket.
type ContainerdRuntime struct {
	client     *containerd.Client
	namespace  string
	mu         sync.RWMutex
	containers map[string]*managedContainer // replicaID -> managed
	logHandler LogHandler
}

func NewContainerdRuntime(socketPath, namespace string) (*ContainerdRuntime, error) {
	if socketPath == "" {
		socketPath = "/run/containerd/containerd.sock"
	}
	if namespace == "" {
		namespace = DefaultNamespace
	}
	client, err := containerd.New(socketPath, containerd.WithTimeout(5*time.Second))
	if err != nil {
		return nil, fmt.Errorf("connect containerd at %s: %w", socketPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Version(ctx); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("containerd health check failed: %w", err)
	}
	return &ContainerdRuntime{
		client:     client,
		namespace:  namespace,
		containers: make(map[string]*managedContainer),
	}, nil
}

func (r *ContainerdRuntime) Driver() string { return "containerd" }

func (r *ContainerdRuntime) SetLogHandler(fn LogHandler) {
	r.mu.Lock()
	r.logHandler = fn
	r.mu.Unlock()
}

func (r *ContainerdRuntime) nsCtx(ctx context.Context) context.Context {
	return namespaces.WithNamespace(ctx, r.namespace)
}

func (r *ContainerdRuntime) PullImage(ctx context.Context, ref string, onProgress func(string)) (string, error) {
	fullRef := NormalizeImageRef(ref)
	nsCtx := r.nsCtx(ctx)

	// Check if image is already present locally (e.g., imported from Dockerfile build).
	if img, err := r.client.GetImage(nsCtx, fullRef); err == nil {
		if onProgress != nil {
			onProgress(fmt.Sprintf("Image %s found in local containerd store", fullRef))
		}
		return img.Name(), nil
	}
	if img, err := r.client.GetImage(nsCtx, ref); err == nil {
		if onProgress != nil {
			onProgress(fmt.Sprintf("Image %s found in local containerd store", ref))
		}
		return img.Name(), nil
	}

	if onProgress != nil {
		onProgress(fmt.Sprintf("Pulling OCI image %s via containerd...", fullRef))
	}
	img, err := r.client.Pull(nsCtx, fullRef, containerd.WithPullUnpack)
	if err != nil {
		return "", fmt.Errorf("containerd pull %s: %w", fullRef, err)
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf("Pulled and unpacked %s", img.Name()))
	}
	return img.Name(), nil
}

func (r *ContainerdRuntime) ImportImage(ctx context.Context, tarReader io.Reader, tag string) error {
	nsCtx := r.nsCtx(ctx)
	opts := []containerd.ImportOpt{}
	if tag != "" {
		opts = append(opts, containerd.WithImageRefTranslator(func(name string) string {
			return tag
		}))
	}
	imgs, err := r.client.Import(nsCtx, tarReader, opts...)
	if err != nil {
		return fmt.Errorf("containerd import image: %w", err)
	}
	for _, img := range imgs {
		cImg := containerd.NewImage(r.client, img)
		_ = cImg.Unpack(nsCtx, defaults.DefaultSnapshotter)
	}
	return nil
}

func (r *ContainerdRuntime) StartContainer(ctx context.Context, spec ContainerSpec) (*ContainerInfo, error) {
	nsCtx := r.nsCtx(ctx)
	containerID := "vxp-" + spec.ReplicaID

	// Resolve or pull image
	imageRef := spec.Image
	img, err := r.client.GetImage(nsCtx, imageRef)
	if err != nil {
		fullRef := NormalizeImageRef(imageRef)
		img, err = r.client.GetImage(nsCtx, fullRef)
		if err != nil {
			img, err = r.client.Pull(nsCtx, fullRef, containerd.WithPullUnpack)
			if err != nil {
				return nil, fmt.Errorf("pull image %s: %w", fullRef, err)
			}
		}
	}

	// Clean up any stale container with the same ID
	if old, err := r.client.LoadContainer(nsCtx, containerID); err == nil {
		if t, err := old.Task(nsCtx, nil); err == nil {
			_ = t.Kill(nsCtx, syscall.SIGKILL)
			_, _ = t.Delete(nsCtx, containerd.WithProcessKill)
		}
		_ = old.Delete(nsCtx, containerd.WithSnapshotCleanup)
	}

	// Build OCI Spec options
	envList := make([]string, 0, len(spec.Env)+2)
	for k, v := range spec.Env {
		envList = append(envList, fmt.Sprintf("%s=%s", k, v))
	}
	envList = append(envList, "VEXPAAS_OVERLAY_IP="+spec.OverlayIP)
	envList = append(envList, "VEXPAAS_SERVICE="+spec.ServiceName)

	specOpts := []oci.SpecOpts{
		oci.WithImageConfig(img),
		oci.WithEnv(envList),
		oci.WithHostname(spec.ServiceName + "-" + spec.ReplicaID[:minInt(6, len(spec.ReplicaID))]),
	}
	if len(spec.Command) > 0 {
		specOpts = append(specOpts, oci.WithProcessArgs(spec.Command...))
	}
	if spec.MemoryLimitMB > 0 {
		specOpts = append(specOpts, oci.WithMemoryLimit(uint64(spec.MemoryLimitMB)*1024*1024))
	}
	if spec.CPULimit > 0 {
		period := uint64(100000)
		quota := int64(spec.CPULimit * float64(period))
		specOpts = append(specOpts, oci.WithCPUCFS(quota, period))
	}
	// Attach container to the VXLAN-bridged Linux network namespace!
	if spec.NetnsPath != "" {
		specOpts = append(specOpts, oci.WithLinuxNamespace(specs.LinuxNamespace{
			Type: specs.NetworkNamespace,
			Path: spec.NetnsPath,
		}))
	}

	container, err := r.client.NewContainer(
		nsCtx,
		containerID,
		containerd.WithImage(img),
		containerd.WithNewSnapshot(containerID+"-snap", img),
		containerd.WithNewSpec(specOpts...),
	)
	if err != nil {
		return nil, fmt.Errorf("containerd NewContainer: %w", err)
	}

	// Wire stdout/stderr pipes into our log ring buffer + gRPC log stream handler.
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()

	task, err := container.NewTask(nsCtx, cio.NewCreator(cio.WithStreams(nil, stdoutW, stderrW)))
	if err != nil {
		_ = container.Delete(nsCtx, containerd.WithSnapshotCleanup)
		return nil, fmt.Errorf("containerd NewTask: %w", err)
	}

	info := &ContainerInfo{
		ReplicaID:   spec.ReplicaID,
		ServiceID:   spec.ServiceID,
		ContainerID: containerID,
		Image:       img.Name(),
		OverlayIP:   spec.OverlayIP,
		Status:      "running",
		PID:         int32(task.Pid()),
		Message:     "running on containerd",
	}

	r.mu.Lock()
	r.containers[spec.ReplicaID] = &managedContainer{info: info, logs: make([]LogLine, 0, 64)}
	r.mu.Unlock()

	go r.captureStream(spec.ReplicaID, spec.ServiceID, "stdout", stdoutR)
	go r.captureStream(spec.ReplicaID, spec.ServiceID, "stderr", stderrR)

	exitCh, err := task.Wait(nsCtx)
	if err != nil {
		_, _ = task.Delete(nsCtx, containerd.WithProcessKill)
		_ = container.Delete(nsCtx, containerd.WithSnapshotCleanup)
		return nil, fmt.Errorf("containerd task.Wait: %w", err)
	}

	if err := task.Start(nsCtx); err != nil {
		_, _ = task.Delete(nsCtx, containerd.WithProcessKill)
		_ = container.Delete(nsCtx, containerd.WithSnapshotCleanup)
		return nil, fmt.Errorf("containerd task.Start: %w", err)
	}

	// Monitor container exit asynchronously
	go func() {
		status := <-exitCh
		code, _, waitErr := status.Result()
		_ = stdoutW.Close()
		_ = stderrW.Close()

		r.mu.Lock()
		if mc, ok := r.containers[spec.ReplicaID]; ok {
			if code == 0 && waitErr == nil {
				mc.info.Status = "stopped"
				mc.info.Message = "exited with code 0"
			} else {
				mc.info.Status = "failed"
				mc.info.Message = fmt.Sprintf("exited with code %d (%v)", code, waitErr)
			}
		}
		r.mu.Unlock()
	}()

	cp := *info
	return &cp, nil
}

func (r *ContainerdRuntime) captureStream(replicaID, serviceID, stream string, reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for scanner.Scan() {
		line := LogLine{
			Stream:      stream,
			Line:        strings.TrimRight(scanner.Text(), "\r\n"),
			TimestampMs: time.Now().UnixMilli(),
		}
		r.mu.Lock()
		if mc, ok := r.containers[replicaID]; ok {
			mc.logs = append(mc.logs, line)
			if len(mc.logs) > 500 {
				mc.logs = mc.logs[len(mc.logs)-500:]
			}
		}
		handler := r.logHandler
		r.mu.Unlock()
		if handler != nil {
			handler(replicaID, serviceID, line)
		}
	}
}

func (r *ContainerdRuntime) StopContainer(ctx context.Context, replicaID string) error {
	nsCtx := r.nsCtx(ctx)
	containerID := "vxp-" + replicaID

	container, err := r.client.LoadContainer(nsCtx, containerID)
	if err == nil {
		if task, err := container.Task(nsCtx, nil); err == nil {
			_ = task.Kill(nsCtx, syscall.SIGTERM)
			time.Sleep(300 * time.Millisecond)
			_ = task.Kill(nsCtx, syscall.SIGKILL)
			_, _ = task.Delete(nsCtx, containerd.WithProcessKill)
		}
		_ = container.Delete(nsCtx, containerd.WithSnapshotCleanup)
	}

	r.mu.Lock()
	delete(r.containers, replicaID)
	r.mu.Unlock()
	return nil
}

func (r *ContainerdRuntime) ListContainers() []*ContainerInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ContainerInfo, 0, len(r.containers))
	for _, mc := range r.containers {
		cp := *mc.info
		out = append(out, &cp)
	}
	return out
}

func (r *ContainerdRuntime) GetLogs(replicaID string, tail int) []LogLine {
	r.mu.RLock()
	defer r.mu.RUnlock()
	mc, ok := r.containers[replicaID]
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

func (r *ContainerdRuntime) Close() error {
	return r.client.Close()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
