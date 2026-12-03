// Copyright (c) 2025-2026 Netresearch DTT GmbH
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	dockeradapter "github.com/lufox-digital/ofelia/core/adapters/docker"
	"github.com/lufox-digital/ofelia/core/domain"
	"github.com/lufox-digital/ofelia/core/ports"
)

// SDKDockerProvider implements DockerProvider using the official Docker SDK.
type SDKDockerProvider struct {
	client          ports.DockerClient
	logger          *slog.Logger
	metricsRecorder MetricsRecorder
	authProvider    ports.AuthProvider
}

// SDKDockerProviderConfig configures the SDK provider.
type SDKDockerProviderConfig struct {
	// Host is the Docker host address (e.g., "unix:///var/run/docker.sock")
	Host string
	// Logger for operation logging
	Logger *slog.Logger
	// MetricsRecorder for metrics tracking
	MetricsRecorder MetricsRecorder
	// AuthProvider for registry authentication (optional)
	AuthProvider ports.AuthProvider
	// NegotiateTimeout overrides the bound on the initial Docker API version
	// negotiation that runs in NewClientWithConfig. Zero or negative values
	// keep the adapter default (defaultNegotiateTimeout). Exposed primarily
	// so tests can drive the construction-time wedge path quickly.
	NegotiateTimeout time.Duration
}

// NewSDKDockerProvider creates a new SDK-based Docker provider.
func NewSDKDockerProvider(cfg *SDKDockerProviderConfig) (*SDKDockerProvider, error) {
	clientConfig := dockeradapter.DefaultConfig()
	if cfg != nil && cfg.Host != "" {
		clientConfig.Host = cfg.Host
	}
	if cfg != nil && cfg.NegotiateTimeout > 0 {
		clientConfig.NegotiateTimeout = cfg.NegotiateTimeout
	}

	client, err := dockeradapter.NewClientWithConfig(clientConfig)
	if err != nil {
		return nil, fmt.Errorf("creating docker client: %w", err)
	}

	var logger *slog.Logger
	var metricsRecorder MetricsRecorder
	var authProvider ports.AuthProvider
	if cfg != nil {
		logger = cfg.Logger
		metricsRecorder = cfg.MetricsRecorder
		authProvider = cfg.AuthProvider
	}

	return &SDKDockerProvider{
		client:          client,
		logger:          logger,
		metricsRecorder: metricsRecorder,
		authProvider:    authProvider,
	}, nil
}

// NewSDKDockerProviderDefault creates a provider with default settings.
func NewSDKDockerProviderDefault() (*SDKDockerProvider, error) {
	return NewSDKDockerProvider(nil)
}

// NewSDKDockerProviderFromClient creates a provider from an existing client.
func NewSDKDockerProviderFromClient(client ports.DockerClient, logger *slog.Logger, metricsRecorder MetricsRecorder) *SDKDockerProvider {
	return &SDKDockerProvider{
		client:          client,
		logger:          logger,
		metricsRecorder: metricsRecorder,
	}
}

// CreateContainer creates a new container.
func (p *SDKDockerProvider) CreateContainer(ctx context.Context, config *domain.ContainerConfig, name string) (string, error) {
	p.recordOperation("create_container")

	// Set name in config if provided
	if name != "" {
		config.Name = name
	}

	containerID, err := p.client.Containers().Create(ctx, config)
	if err != nil {
		p.recordError("create_container")
		return "", WrapContainerError("create", name, err)
	}

	p.logNotice("Created container %s (%s)", containerID, name)
	return containerID, nil
}

// StartContainer starts a container.
func (p *SDKDockerProvider) StartContainer(ctx context.Context, containerID string) error {
	p.recordOperation("start_container")

	if err := p.client.Containers().Start(ctx, containerID); err != nil {
		p.recordError("start_container")
		return WrapContainerError("start", containerID, err)
	}

	p.logNotice("Started container %s", containerID)
	return nil
}

// StopContainer stops a container. opts.Timeout overrides the daemon's
// default grace period (typically 10s); opts.Signal selects the
// termination signal (defaults to the image's STOPSIGNAL / SIGTERM).
// See domain.StopOptions and #234.
func (p *SDKDockerProvider) StopContainer(ctx context.Context, containerID string, opts domain.StopOptions) error {
	p.recordOperation("stop_container")

	if err := p.client.Containers().Stop(ctx, containerID, opts); err != nil {
		p.recordError("stop_container")
		return WrapContainerError("stop", containerID, err)
	}

	p.logNotice("Stopped container %s", containerID)
	return nil
}

// RemoveContainer removes a container.
func (p *SDKDockerProvider) RemoveContainer(ctx context.Context, containerID string, force bool) error {
	p.recordOperation("remove_container")

	opts := domain.RemoveOptions{
		Force: force,
	}

	if err := p.client.Containers().Remove(ctx, containerID, opts); err != nil {
		p.recordError("remove_container")
		return WrapContainerError("remove", containerID, err)
	}

	p.logNotice("Removed container %s", containerID)
	return nil
}

// InspectContainer inspects a container.
func (p *SDKDockerProvider) InspectContainer(ctx context.Context, containerID string) (*domain.Container, error) {
	p.recordOperation("inspect_container")

	container, err := p.client.Containers().Inspect(ctx, containerID)
	if err != nil {
		p.recordError("inspect_container")
		return nil, WrapContainerError("inspect", containerID, err)
	}

	return container, nil
}

// ListContainers lists containers matching the options.
func (p *SDKDockerProvider) ListContainers(ctx context.Context, opts domain.ListOptions) ([]domain.Container, error) {
	p.recordOperation("list_containers")

	containers, err := p.client.Containers().List(ctx, opts)
	if err != nil {
		p.recordError("list_containers")
		return nil, WrapContainerError("list", "", err)
	}

	return containers, nil
}

// WaitContainer waits for a container to exit.
func (p *SDKDockerProvider) WaitContainer(ctx context.Context, containerID string) (int64, error) {
	p.recordOperation("wait_container")

	respCh, errCh := p.client.Containers().Wait(ctx, containerID)

	for {
		select {
		case <-ctx.Done():
			p.recordError("wait_container")
			return -1, fmt.Errorf("waiting for container: %w", ctx.Err())
		case err, ok := <-errCh:
			if newErrCh, done, exitCode, exitErr := p.handleWaitErrCh(containerID, errCh, err, ok); done {
				return exitCode, exitErr
			} else {
				errCh = newErrCh
			}
		case resp, ok := <-respCh:
			exitCode, err := p.handleWaitRespCh(containerID, errCh, resp, ok)
			return exitCode, err
		}
	}
}

// handleWaitErrCh processes one receive from the error channel of WaitContainer.
// Returns (newErrCh, done, exitCode, err): when done is true the caller should
// return (exitCode, err); when done is false the caller should replace errCh with newErrCh.
func (p *SDKDockerProvider) handleWaitErrCh(containerID string, errCh <-chan error, err error, ok bool) (<-chan error, bool, int64, error) {
	if !ok {
		// errCh closed, continue waiting for response
		return nil, false, 0, nil
	}
	if err != nil {
		p.recordError("wait_container")
		return nil, true, -1, WrapContainerError("wait", containerID, err)
	}
	return errCh, false, 0, nil
}

// handleWaitRespCh processes one receive from the response channel of WaitContainer.
func (p *SDKDockerProvider) handleWaitRespCh(containerID string, errCh <-chan error, resp domain.WaitResponse, ok bool) (int64, error) {
	if !ok {
		// Wait sends a failure on errCh and then closes both channels, so a
		// closed respCh can be ready at the same time as the error that caused
		// it, and select picks either. The error is already buffered when
		// respCh is seen closed; report it instead of the bare closure.
		select {
		case err, errOK := <-errCh:
			if errOK && err != nil {
				p.recordError("wait_container")
				return -1, WrapContainerError("wait", containerID, err)
			}
		default:
		}
		// respCh closed without response, unexpected
		return -1, WrapContainerError("wait", containerID, ErrResponseChannelClosed)
	}
	if resp.Error != nil && resp.Error.Message != "" {
		p.recordError("wait_container")
		return resp.StatusCode, WrapContainerError("wait", containerID, fmt.Errorf("%w: %s", ErrUnexpected, resp.Error.Message))
	}
	return resp.StatusCode, nil
}

// GetContainerLogs retrieves container logs.
func (p *SDKDockerProvider) GetContainerLogs(ctx context.Context, containerID string, opts ContainerLogsOptions) (io.ReadCloser, error) {
	p.recordOperation("get_logs")

	logsOpts := domain.LogOptions{
		ShowStdout: opts.ShowStdout,
		ShowStderr: opts.ShowStderr,
		Tail:       opts.Tail,
		Follow:     opts.Follow,
	}

	if !opts.Since.IsZero() {
		logsOpts.Since = opts.Since.Format(time.RFC3339Nano)
	}

	reader, err := p.client.Containers().Logs(ctx, containerID, logsOpts)
	if err != nil {
		p.recordError("get_logs")
		return nil, WrapContainerError("get_logs", containerID, err)
	}

	return reader, nil
}

// CopyContainerLogs copies container logs into stdout/stderr, letting the
// adapter demultiplex Docker's stream framing for non-TTY containers.
func (p *SDKDockerProvider) CopyContainerLogs(
	ctx context.Context, containerID string, stdout, stderr io.Writer, opts ContainerLogsOptions,
) error {
	p.recordOperation("copy_logs")

	logsOpts := domain.LogOptions{
		ShowStdout: opts.ShowStdout,
		ShowStderr: opts.ShowStderr,
		Tail:       opts.Tail,
		Follow:     opts.Follow,
	}

	if !opts.Since.IsZero() {
		logsOpts.Since = opts.Since.Format(time.RFC3339Nano)
	}

	if err := p.client.Containers().CopyLogs(ctx, containerID, stdout, stderr, logsOpts); err != nil {
		p.recordError("copy_logs")
		return WrapContainerError("copy_logs", containerID, err)
	}
	return nil
}

// CreateExec creates an exec instance.
func (p *SDKDockerProvider) CreateExec(ctx context.Context, containerID string, config *domain.ExecConfig) (string, error) {
	p.recordOperation("create_exec")

	execID, err := p.client.Exec().Create(ctx, containerID, config)
	if err != nil {
		p.recordError("create_exec")
		return "", WrapContainerError("create_exec", containerID, err)
	}

	p.logDebug("Created exec instance %s for container %s", execID, containerID)
	return execID, nil
}

// StartExec starts an exec instance.
func (p *SDKDockerProvider) StartExec(ctx context.Context, execID string, opts domain.ExecStartOptions) (*domain.HijackedResponse, error) {
	p.recordOperation("start_exec")

	resp, err := p.client.Exec().Start(ctx, execID, opts)
	if err != nil {
		p.recordError("start_exec")
		return nil, WrapContainerError("start_exec", execID, err)
	}

	p.logDebug("Started exec instance %s", execID)
	return resp, nil
}

// InspectExec inspects an exec instance.
func (p *SDKDockerProvider) InspectExec(ctx context.Context, execID string) (*domain.ExecInspect, error) {
	p.recordOperation("inspect_exec")

	inspect, err := p.client.Exec().Inspect(ctx, execID)
	if err != nil {
		p.recordError("inspect_exec")
		return nil, WrapContainerError("inspect_exec", execID, err)
	}

	return inspect, nil
}

// RunExec executes a command and waits for completion.
func (p *SDKDockerProvider) RunExec(
	ctx context.Context, containerID string, config *domain.ExecConfig, stdout, stderr io.Writer,
) (int, error) {
	p.recordOperation("run_exec")

	exitCode, err := p.client.Exec().Run(ctx, containerID, config, stdout, stderr)
	if err != nil {
		p.recordError("run_exec")
		return -1, WrapContainerError("run_exec", containerID, err)
	}

	return exitCode, nil
}

// PullImage pulls an image.
func (p *SDKDockerProvider) PullImage(ctx context.Context, image string) error {
	p.recordOperation("pull_image")

	ref := domain.ParseRepositoryTag(image)
	opts := domain.PullOptions{
		Repository: ref.Repository,
		Tag:        ref.Tag,
	}

	// Get registry auth if provider configured
	if p.authProvider != nil {
		registry := dockeradapter.ExtractRegistry(image)
		if auth, err := p.authProvider.GetEncodedAuth(registry); err == nil && auth != "" {
			opts.RegistryAuth = auth
			p.logDebug("Using registry auth for %s", registry)
		}
	}

	if err := p.client.Images().PullAndWait(ctx, opts); err != nil {
		p.recordError("pull_image")
		return WrapImageError("pull", image, err)
	}

	p.logNotice("Pulled image %s", image)
	return nil
}

// HasImageLocally checks if an image exists locally.
func (p *SDKDockerProvider) HasImageLocally(ctx context.Context, image string) (bool, error) {
	p.recordOperation("check_image")

	exists, err := p.client.Images().Exists(ctx, image)
	if err != nil {
		p.recordError("check_image")
		return false, WrapImageError("check", image, err)
	}

	return exists, nil
}

// EnsureImage ensures an image is available, pulling if necessary.
func (p *SDKDockerProvider) EnsureImage(ctx context.Context, image string, forcePull bool) error {
	var pullError error

	if forcePull {
		if pullError = p.PullImage(ctx, image); pullError == nil {
			return nil
		}
	}

	hasImage, checkErr := p.HasImageLocally(ctx, image)
	if checkErr == nil && hasImage {
		p.logNotice("Found image %s locally", image)
		return nil
	}

	if !forcePull {
		if pullError = p.PullImage(ctx, image); pullError == nil {
			return nil
		}
	}

	if pullError != nil {
		return pullError
	}
	return checkErr
}

// ConnectNetwork connects a container to a network.
func (p *SDKDockerProvider) ConnectNetwork(ctx context.Context, networkID, containerID string) error {
	p.recordOperation("connect_network")

	if err := p.client.Networks().Connect(ctx, networkID, containerID, nil); err != nil {
		p.recordError("connect_network")
		return WrapContainerError("connect_network", containerID, err)
	}

	p.logNotice("Connected container %s to network %s", containerID, networkID)
	return nil
}

// FindNetworkByName finds networks by name.
func (p *SDKDockerProvider) FindNetworkByName(ctx context.Context, networkName string) ([]domain.Network, error) {
	p.recordOperation("list_networks")

	opts := domain.NetworkListOptions{
		Filters: map[string][]string{
			"name": {networkName},
		},
	}

	networks, err := p.client.Networks().List(ctx, opts)
	if err != nil {
		p.recordError("list_networks")
		return nil, fmt.Errorf("listing networks: %w", err)
	}

	return networks, nil
}

// SubscribeEvents subscribes to Docker events.
func (p *SDKDockerProvider) SubscribeEvents(ctx context.Context, filter domain.EventFilter) (<-chan domain.Event, <-chan error) {
	return p.client.Events().Subscribe(ctx, filter)
}

// Info returns Docker system info.
func (p *SDKDockerProvider) Info(ctx context.Context) (*domain.SystemInfo, error) {
	p.recordOperation("info")

	info, err := p.client.System().Info(ctx)
	if err != nil {
		p.recordError("info")
		return nil, fmt.Errorf("getting docker info: %w", err)
	}

	return info, nil
}

// Ping pings the Docker daemon.
func (p *SDKDockerProvider) Ping(ctx context.Context) error {
	p.recordOperation("ping")

	_, err := p.client.System().Ping(ctx)
	if err != nil {
		p.recordError("ping")
		return fmt.Errorf("pinging docker: %w", err)
	}

	return nil
}

// Close closes the Docker client.
func (p *SDKDockerProvider) Close() error {
	if err := p.client.Close(); err != nil {
		return fmt.Errorf("closing docker client: %w", err)
	}
	return nil
}

// Service operations (Swarm)

// CreateService creates a new Swarm service.
func (p *SDKDockerProvider) CreateService(ctx context.Context, spec domain.ServiceSpec, opts domain.ServiceCreateOptions) (string, error) {
	p.recordOperation("create_service")

	serviceID, err := p.client.Services().Create(ctx, spec, opts)
	if err != nil {
		p.recordError("create_service")
		return "", WrapContainerError("create_service", spec.Name, err)
	}

	p.logNotice("Created service %s (%s)", serviceID, spec.Name)
	return serviceID, nil
}

// InspectService returns detailed information about a service.
func (p *SDKDockerProvider) InspectService(ctx context.Context, serviceID string) (*domain.Service, error) {
	p.recordOperation("inspect_service")

	service, err := p.client.Services().Inspect(ctx, serviceID)
	if err != nil {
		p.recordError("inspect_service")
		return nil, WrapContainerError("inspect_service", serviceID, err)
	}

	return service, nil
}

// ListTasks lists tasks matching the filter options.
func (p *SDKDockerProvider) ListTasks(ctx context.Context, opts domain.TaskListOptions) ([]domain.Task, error) {
	p.recordOperation("list_tasks")

	tasks, err := p.client.Services().ListTasks(ctx, opts)
	if err != nil {
		p.recordError("list_tasks")
		return nil, fmt.Errorf("listing tasks: %w", err)
	}

	return tasks, nil
}

// RemoveService removes a service.
func (p *SDKDockerProvider) RemoveService(ctx context.Context, serviceID string) error {
	p.recordOperation("remove_service")

	if err := p.client.Services().Remove(ctx, serviceID); err != nil {
		p.recordError("remove_service")
		return WrapContainerError("remove_service", serviceID, err)
	}

	p.logNotice("Removed service %s", serviceID)
	return nil
}

// WaitForServiceTasks waits for all tasks of a service to reach a terminal state.
func (p *SDKDockerProvider) WaitForServiceTasks(ctx context.Context, serviceID string, timeout time.Duration) ([]domain.Task, error) {
	p.recordOperation("wait_service_tasks")

	tasks, err := p.client.Services().WaitForServiceTasks(ctx, serviceID, timeout)
	if err != nil {
		p.recordError("wait_service_tasks")
		return nil, WrapContainerError("wait_service_tasks", serviceID, err)
	}

	return tasks, nil
}

// Helper methods for logging and metrics

func (p *SDKDockerProvider) recordOperation(name string) {
	if p.metricsRecorder != nil {
		p.metricsRecorder.RecordDockerOperation(name)
	}
}

func (p *SDKDockerProvider) recordError(name string) {
	if p.metricsRecorder != nil {
		p.metricsRecorder.RecordDockerError(name)
	}
}

func (p *SDKDockerProvider) logNotice(format string, args ...any) {
	if p.logger != nil {
		p.logger.Info(fmt.Sprintf(format, args...))
	}
}

func (p *SDKDockerProvider) logDebug(format string, args ...any) {
	if p.logger != nil {
		p.logger.Debug(fmt.Sprintf(format, args...))
	}
}

// Ensure SDKDockerProvider implements DockerProvider
var _ DockerProvider = (*SDKDockerProvider)(nil)
