package builder

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// BuildRequest specifies a Dockerfile build job (from Git repo or inline Dockerfile).
type BuildRequest struct {
	DeploymentID     string
	ServiceName      string
	ImageTag         string
	GitURL           string
	GitBranch        string
	DockerfilePath   string
	ContextDir       string
	InlineDockerfile string
	ContextFiles     map[string]string
	BuildArgs        map[string]string
}

// BuildResult returns the built image tag and optional OCI tarball path for containerd import.
type BuildResult struct {
	ImageTag   string
	OCITarPath string
	Duration   time.Duration
}

// Builder executes Dockerfile builds using BuildKit, nerdctl, Docker, or a simulated builder.
type Builder struct {
	driver  string // "buildkit", "nerdctl", "docker", "simulated"
	workDir string
}

func New(preferredDriver, workDir string) *Builder {
	if workDir == "" {
		workDir = filepath.Join(os.TempDir(), "vexpaas-builds")
	}
	_ = os.MkdirAll(workDir, 0o755)

	driver := preferredDriver
	if driver == "" || driver == "auto" {
		driver = detectDriver()
	}
	return &Builder{
		driver:  driver,
		workDir: workDir,
	}
}

func (b *Builder) Driver() string { return b.driver }

func detectDriver() string {
	if _, err := exec.LookPath("buildctl"); err == nil {
		if err := exec.Command("buildctl", "debug", "workers").Run(); err == nil {
			return "buildkit"
		}
	}
	if _, err := exec.LookPath("nerdctl"); err == nil {
		if err := exec.Command("nerdctl", "info").Run(); err == nil {
			return "nerdctl"
		}
	}
	if _, err := exec.LookPath("docker"); err == nil {
		if err := exec.Command("docker", "info").Run(); err == nil {
			return "docker"
		}
	}
	return "simulated"
}

func (b *Builder) Build(ctx context.Context, req BuildRequest, onLog func(string)) (*BuildResult, error) {
	start := time.Now()
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}

	buildDir := filepath.Join(b.workDir, fmt.Sprintf("build-%s-%d", req.DeploymentID, time.Now().Unix()))
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return nil, fmt.Errorf("create build workspace: %w", err)
	}
	defer os.RemoveAll(buildDir)

	logf("[builder:%s] preparing build workspace for %s -> %s", b.driver, req.ServiceName, req.ImageTag)

	contextDir := buildDir
	dockerfileRel := req.DockerfilePath
	if dockerfileRel == "" {
		dockerfileRel = "Dockerfile"
	}

	if req.GitURL != "" {
		logf("[git] cloning %s (branch: %s)...", req.GitURL, valueOr(req.GitBranch, "HEAD"))
		args := []string{"clone", "--depth", "1"}
		if req.GitBranch != "" {
			args = append(args, "--branch", req.GitBranch)
		}
		args = append(args, req.GitURL, buildDir)
		if err := runStreamingCmd(ctx, "", "git", args, logf); err != nil {
			if b.driver != "simulated" {
				return nil, fmt.Errorf("git clone failed: %w", err)
			}
			logf("[git] warning: git clone failed in simulated mode (%v), synthesizing fallback Dockerfile", err)
			_ = os.WriteFile(filepath.Join(buildDir, "Dockerfile"), []byte(fmt.Sprintf(
				"FROM alpine:3.20\nWORKDIR /app\nLABEL org.vexpaas.source=%q\nEXPOSE 8080\nCMD [\"/bin/sh\", \"-c\", \"echo serving %s\"]\n",
				req.GitURL, req.ServiceName,
			)), 0o644)
		}
		if req.ContextDir != "" && req.ContextDir != "." {
			contextDir = filepath.Join(buildDir, req.ContextDir)
		}
	} else {
		dfContent := strings.TrimSpace(req.InlineDockerfile)
		if dfContent == "" {
			return nil, fmt.Errorf("neither git_url nor inline_dockerfile provided")
		}
		if err := os.WriteFile(filepath.Join(buildDir, dockerfileRel), []byte(dfContent+"\n"), 0o644); err != nil {
			return nil, fmt.Errorf("write inline Dockerfile: %w", err)
		}
		for relPath, content := range req.ContextFiles {
			clean := filepath.Clean(relPath)
			if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
				continue
			}
			full := filepath.Join(buildDir, clean)
			_ = os.MkdirAll(filepath.Dir(full), 0o755)
			_ = os.WriteFile(full, []byte(content), 0o644)
		}
		logf("[builder] wrote inline %s and %d context file(s)", dockerfileRel, len(req.ContextFiles))
	}

	dockerfileFull := filepath.Join(contextDir, dockerfileRel)
	if _, err := os.Stat(dockerfileFull); err != nil {
		dockerfileFull = filepath.Join(buildDir, dockerfileRel)
	}

	ociTar := filepath.Join(b.workDir, fmt.Sprintf("%s-%d.oci.tar", sanitizeName(req.ServiceName), time.Now().UnixNano()))

	switch b.driver {
	case "buildkit":
		err := b.buildWithBuildKit(ctx, contextDir, dockerfileFull, req, ociTar, logf)
		if err != nil {
			return nil, err
		}
	case "nerdctl":
		err := b.buildWithNerdctl(ctx, contextDir, dockerfileFull, req, logf)
		if err != nil {
			return nil, err
		}
		ociTar = "" // nerdctl builds directly into containerd's vexpaas namespace
	case "docker":
		err := b.buildWithDocker(ctx, contextDir, dockerfileFull, req, ociTar, logf)
		if err != nil {
			return nil, err
		}
	default:
		err := b.buildSimulated(ctx, dockerfileFull, req, ociTar, logf)
		if err != nil {
			return nil, err
		}
	}

	dur := time.Since(start)
	logf("[builder:%s] build completed in %s -> image %s", b.driver, dur.Round(time.Millisecond), req.ImageTag)
	return &BuildResult{
		ImageTag:   req.ImageTag,
		OCITarPath: ociTar,
		Duration:   dur,
	}, nil
}

func (b *Builder) buildWithBuildKit(ctx context.Context, ctxDir, dfFull string, req BuildRequest, ociTar string, logf func(string, ...any)) error {
	args := []string{
		"build",
		"--frontend", "dockerfile.v0",
		"--local", "context=" + ctxDir,
		"--local", "dockerfile=" + filepath.Dir(dfFull),
		"--opt", "filename=" + filepath.Base(dfFull),
		"--output", fmt.Sprintf("type=oci,dest=%s,name=%s", ociTar, req.ImageTag),
	}
	for k, v := range req.BuildArgs {
		args = append(args, "--opt", fmt.Sprintf("build-arg:%s=%s", k, v))
	}
	return runStreamingCmd(ctx, ctxDir, "buildctl", args, logf)
}

func (b *Builder) buildWithNerdctl(ctx context.Context, ctxDir, dfFull string, req BuildRequest, logf func(string, ...any)) error {
	args := []string{"--namespace", "vexpaas", "build", "-t", req.ImageTag, "-f", dfFull}
	for k, v := range req.BuildArgs {
		args = append(args, "--build-arg", fmt.Sprintf("%s=%s", k, v))
	}
	args = append(args, ctxDir)
	return runStreamingCmd(ctx, ctxDir, "nerdctl", args, logf)
}

func (b *Builder) buildWithDocker(ctx context.Context, ctxDir, dfFull string, req BuildRequest, ociTar string, logf func(string, ...any)) error {
	args := []string{"build", "-t", req.ImageTag, "-f", dfFull}
	for k, v := range req.BuildArgs {
		args = append(args, "--build-arg", fmt.Sprintf("%s=%s", k, v))
	}
	args = append(args, ctxDir)
	if err := runStreamingCmd(ctx, ctxDir, "docker", args, logf); err != nil {
		return err
	}
	logf("[docker] exporting OCI tarball for containerd import...")
	return runStreamingCmd(ctx, ctxDir, "docker", []string{"save", "-o", ociTar, req.ImageTag}, logf)
}

func (b *Builder) buildSimulated(ctx context.Context, dfFull string, req BuildRequest, ociTar string, logf func(string, ...any)) error {
	data, err := os.ReadFile(dfFull)
	if err != nil {
		return fmt.Errorf("read Dockerfile: %w", err)
	}

	rawLines := strings.Split(string(data), "\n")
	var steps []string
	for _, l := range rawLines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		steps = append(steps, trimmed)
	}
	if len(steps) == 0 {
		return fmt.Errorf("Dockerfile has no build instructions")
	}

	logf("#1 [internal] load build definition from %s", filepath.Base(dfFull))
	for i, step := range steps {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(180 * time.Millisecond):
		}
		sum := sha256.Sum256([]byte(req.ImageTag + ":" + step))
		digest := hex.EncodeToString(sum[:6])
		logf("#%d [%d/%d] %s", i+2, i+1, len(steps), step)
		logf("#%d sha256:%s DONE 0.18s", i+2, digest)
	}

	// Write a minimal valid OCI-layout tar archive so the import pipeline is exercised end-to-end.
	if err := writeMinimalOCITar(ociTar, req.ImageTag, steps); err != nil {
		return fmt.Errorf("write OCI tar: %w", err)
	}
	logf("#%d exporting to oci image tarball -> %s", len(steps)+2, filepath.Base(ociTar))
	return nil
}

func writeMinimalOCITar(tarPath, imageTag string, steps []string) error {
	f, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()

	tw := tar.NewWriter(f)
	defer tw.Close()

	ociLayout := []byte(`{"imageLayoutVersion":"1.0.0"}`)
	if err := addTarBytes(tw, "oci-layout", ociLayout); err != nil {
		return err
	}
	meta, _ := json.MarshalIndent(map[string]any{
		"tag":       imageTag,
		"created":   time.Now().UTC().Format(time.RFC3339),
		"steps":     steps,
		"generator": "vexpaas-builder",
	}, "", "  ")
	return addTarBytes(tw, "vexpaas-build-meta.json", meta)
}

func addTarBytes(tw *tar.Writer, name string, data []byte) error {
	hdr := &tar.Header{
		Name: name,
		Mode: 0o644,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func runStreamingCmd(ctx context.Context, dir, bin string, args []string, logf func(string, ...any)) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			logf("%s", scanner.Text())
		}
	}()
	err := cmd.Wait()
	_ = pw.Close()
	return err
}

func sanitizeName(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, ":", "-")
	return s
}

func valueOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
