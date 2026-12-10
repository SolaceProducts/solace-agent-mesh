// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SolaceProducts/solace-agent-mesh/internal/container"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const (
	linkedVolumeCheckInterval = 2 * time.Second
	restartStopTimeout        = 5 * time.Second
)

type ContainerSTR struct {
	rt           container.Runtime
	logger       *slog.Logger
	tempFiles    []string
	runOpts      container.RunOptions
	mounts       strMounts
	stopWatching context.CancelFunc
	watching     chan struct{}

	mu          sync.Mutex
	containerID string
	linkedBinds []string
}

type strMounts struct {
	volumeRoot     string
	configPath     string
	toolsDir       string
	hostMountScope string
}

type ContainerSTRConfig struct {
	ImageTag string

	Namespace string

	ToolsDir string

	VolumeRoot string

	BrokerHost string

	BrokerPort int

	WorkerID string

	HostMountScope string
}

func StartContainerSTR(ctx context.Context, cfg ContainerSTRConfig, logger *slog.Logger) (*ContainerSTR, error) {
	rt, err := container.Detect(logger)
	if err != nil {
		return nil, fmt.Errorf("no container runtime found (required for volume-backed tools): %w", err)
	}
	logger.Info("detected container runtime", "type", rt.Type())
	return startContainerSTR(ctx, rt, cfg, logger, linkedVolumeCheckInterval)
}

func startContainerSTR(
	ctx context.Context,
	rt container.Runtime,
	cfg ContainerSTRConfig,
	logger *slog.Logger,
	linkedVolumeInterval time.Duration,
) (*ContainerSTR, error) {
	if cfg.WorkerID == "" {
		cfg.WorkerID = "container-worker"
	}
	if cfg.Namespace == "" {
		cfg.Namespace = "solace-agent-mesh"
	}

	exists, err := rt.ImageExists(ctx, cfg.ImageTag)
	if err != nil {
		return nil, fmt.Errorf("check STR image %q: %w", cfg.ImageTag, err)
	}
	if !exists {
		logger.Info("STR image not found, building", "tag", cfg.ImageTag)
		if buildErr := container.BuildSTRImage(ctx, rt, container.BuildOptions{
			Tag:      cfg.ImageTag,
			Progress: os.Stderr,
		}); buildErr != nil {
			return nil, fmt.Errorf("build STR image %q: %w", cfg.ImageTag, buildErr)
		}
	}

	volumeRoot := cfg.VolumeRoot
	if volumeRoot == "" {
		volumeRoot = defaultVolumeRoot()
	}
	if mkdirErr := os.MkdirAll(volumeRoot, 0o755); mkdirErr != nil {
		return nil, fmt.Errorf("create volume root %s: %w", volumeRoot, mkdirErr)
	}

	network, brokerHost := resolveBrokerConnectivity(rt)

	hostScope := cfg.HostMountScope
	if hostScope == "" {
		hostScope = volume.DefaultHostMountScope()
	}

	strConfig := buildSTRConfig(cfg, brokerHost)
	tmpPath, err := writeSTRConfigFile(strConfig)
	if err != nil {
		return nil, fmt.Errorf("write STR config: %w", err)
	}

	brokerPort := strconv.Itoa(cfg.BrokerPort)
	cmd := []string{"--config", "/mnt/config/str.yaml"}
	if cfg.ToolsDir != "" {
		cmd = append(cmd, "--tools-dir", "/mnt/tools")
	}
	opts := container.RunOptions{
		Image:   cfg.ImageTag,
		Name:    "sam-str-" + cfg.WorkerID,
		Labels:  map[string]string{container.LabelComponent: "str"},
		Network: network,
		Detach:  true,
		Env: []string{
			"SAM_DEV_BROKER_HOST=" + brokerHost,
			"SAM_DEV_BROKER_PORT=" + brokerPort,
			"DEV_BROKER_HOST=" + brokerHost,
			"DEV_BROKER_PORT=" + brokerPort,
		},
		Cmd: cmd,
	}
	mounts := strMounts{
		volumeRoot:     volumeRoot,
		configPath:     tmpPath,
		toolsDir:       cfg.ToolsDir,
		hostMountScope: hostScope,
	}
	linked, err := linkedVolumeBinds(volumeRoot, hostScope)
	if err != nil {
		logger.Warn("cannot list linked volumes, starting STR container without read-write binds", "error", err)
	}
	opts.Binds = mounts.binds(linked)

	logger.Info("starting STR container",
		"image", cfg.ImageTag,
		"network", network,
		"broker", brokerHost+":"+brokerPort,
		"volumeRoot", volumeRoot,
		"hostMountScope", hostScope,
		"linkedVolumes", len(linked))

	containerID, err := rt.Run(ctx, opts)
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("start STR container: %w", err)
	}

	logger.Info("STR container started", "containerID", containerID[:minLen(containerID, 12)])

	cstr := &ContainerSTR{
		rt:          rt,
		logger:      logger,
		tempFiles:   []string{tmpPath},
		runOpts:     opts,
		mounts:      mounts,
		containerID: containerID,
		linkedBinds: linked,
	}
	if hostScope != "" {
		cstr.watchLinkedVolumes(ctx, linkedVolumeInterval)
	}
	return cstr, nil
}

func (c *ContainerSTR) watchLinkedVolumes(ctx context.Context, interval time.Duration) {
	watchCtx, cancel := context.WithCancel(ctx)
	c.stopWatching = cancel
	c.watching = make(chan struct{})
	go func() {
		defer close(c.watching)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				c.restartIfLinkedVolumesChanged(context.WithoutCancel(watchCtx))
			}
		}
	}()
}

func (c *ContainerSTR) restartIfLinkedVolumesChanged(ctx context.Context) {
	linked, err := linkedVolumeBinds(c.mounts.volumeRoot, c.mounts.hostMountScope)
	if err != nil {
		c.logger.Warn("cannot list linked volumes, keeping the STR container until the next linked volume check", "error", err)
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Equal(linked, c.linkedBinds) {
		return
	}
	c.logger.Info("linked volumes changed, restarting STR container to bind them read-write",
		"linkedVolumes", len(linked))
	if c.containerID != "" {
		c.stopAndRemove(ctx, c.containerID, restartStopTimeout)
		c.containerID = ""
	}
	opts := c.runOpts
	opts.Binds = c.mounts.binds(linked)
	containerID, err := c.rt.Run(ctx, opts)
	if err != nil {
		c.logger.Warn("restart STR container failed, retrying on the next linked volume check", "error", err)
		return
	}
	c.containerID = containerID
	c.linkedBinds = linked
	c.logger.Info("STR container restarted", "containerID", containerID[:minLen(containerID, 12)])
}

func (c *ContainerSTR) Stop(timeout time.Duration) {
	if c.stopWatching != nil {
		c.stopWatching()
		<-c.watching
	}

	c.mu.Lock()
	containerID := c.containerID
	c.containerID = ""
	c.mu.Unlock()
	if containerID != "" {
		c.stopAndRemove(context.Background(), containerID, timeout)
	}

	for _, f := range c.tempFiles {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			c.logger.Debug("failed to remove temp file", "file", f, "error", err)
		}
	}
}

func (c *ContainerSTR) stopAndRemove(ctx context.Context, containerID string, timeout time.Duration) {
	c.logger.Debug("stopping STR container", "containerID", containerID[:minLen(containerID, 12)])
	if err := c.rt.Stop(ctx, containerID, timeout); err != nil {
		c.logger.Warn("error stopping STR container", "error", err)
	}
	if err := c.rt.Remove(ctx, containerID); err != nil {
		c.logger.Warn("error removing STR container", "error", err)
	}
}

func resolveBrokerConnectivity(rt container.Runtime) (network, brokerHost string) {
	if goruntime.GOOS != "darwin" {
		return "host", "127.0.0.1"
	}

	if rt.Type() == container.RuntimePodman {
		return "host", "127.0.0.1"
	}

	return "", "host.docker.internal"
}

func buildSTRConfig(cfg ContainerSTRConfig, brokerHost string) map[string]any {
	sandboxCfg := map[string]any{
		"mode": "bwrap",
	}

	appConfig := map[string]any{
		"worker_id":   cfg.WorkerID,
		"namespace":   cfg.Namespace,
		"volume_root": "/volumes",
		"sandbox":     sandboxCfg,
	}

	return map[string]any{
		"app_config": appConfig,
	}
}

func (m strMounts) binds(linkedBinds []string) []string {
	binds := []string{
		m.volumeRoot + ":/volumes",
		m.configPath + ":/mnt/config/str.yaml:ro",
	}
	if m.toolsDir != "" {
		binds = append(binds, m.toolsDir+":/mnt/tools:ro")
	}
	scopeIsLinked := slices.ContainsFunc(linkedBinds, func(b string) bool {
		return strings.HasSuffix(b, ":"+volume.ContainerMountPoint)
	})
	if m.hostMountScope != "" && !scopeIsLinked {
		binds = append(binds, m.hostMountScope+":"+volume.ContainerMountPoint+":ro")
	}
	return append(binds, linkedBinds...)
}

func linkedVolumeBinds(volumeRoot, hostMountScope string) ([]string, error) {
	if hostMountScope == "" {
		return nil, nil
	}
	hostPaths, err := volume.LinkedVolumeHostPaths(volumeRoot)
	if err != nil {
		return nil, err
	}
	resolvedScope, err := filepath.EvalSymlinks(hostMountScope)
	if err != nil {
		return nil, fmt.Errorf("resolve host mount scope %s: %w", hostMountScope, err)
	}
	var binds []string
	for _, hostPath := range hostPaths {
		if strings.Contains(hostPath, ":") || !isPlainDirectory(hostPath) {
			continue
		}
		containerPath, ok := containerPathInsideScope(hostMountScope, resolvedScope, hostPath)
		if !ok {
			continue
		}
		binds = append(binds, hostPath+":"+containerPath)
	}
	return binds, nil
}

func containerPathInsideScope(scope, resolvedScope, hostPath string) (string, bool) {
	resolvedPath, err := filepath.EvalSymlinks(hostPath)
	if err != nil {
		return "", false
	}
	containerPath, err := volume.MapHostToContainer(resolvedScope, resolvedPath)
	if err != nil {
		return "", false
	}
	if resolvedPath == filepath.Clean(hostPath) {
		return containerPath, true
	}
	lexicalPath, err := volume.MapHostToContainer(scope, hostPath)
	return containerPath, err == nil && lexicalPath == containerPath
}

func isPlainDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func writeSTRConfigFile(cfg map[string]any) (string, error) {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal STR config: %w", err)
	}

	tmpFile, err := os.CreateTemp("", "sam-str-config-*.yaml")
	if err != nil {
		return "", fmt.Errorf("create temp STR config: %w", err)
	}

	if _, writeErr := tmpFile.Write(data); writeErr != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return "", fmt.Errorf("write temp STR config: %w", writeErr)
	}
	_ = tmpFile.Close()

	return tmpFile.Name(), nil
}

func minLen(s string, n int) int {
	if len(s) < n {
		return len(s)
	}
	return n
}
