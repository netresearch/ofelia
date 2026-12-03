// Copyright (c) 2025-2026 Netresearch DTT GmbH
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/lufox-digital/ofelia/core/domain"
)

// ExecServiceAdapter implements ports.ExecService using Docker SDK.
type ExecServiceAdapter struct {
	client *client.Client
}

// Sentinel errors for input validation. Defined as static values so callers
// can use errors.Is for branching and to satisfy err113 lint guidance.
var (
	// ErrNilExecConfig is returned when an ExecConfig pointer is nil.
	ErrNilExecConfig = errors.New("exec: nil ExecConfig")
	// ErrNoExecOutputWriter is returned when Run is invoked in non-TTY mode
	// with both stdout and stderr nil. stdcopy.StdCopy panics in that case
	// the moment it has output to dispatch.
	ErrNoExecOutputWriter = errors.New("exec: non-TTY mode requires at least one of stdout or stderr")
)

// checkClient returns ErrNilDockerClient if the embedded SDK client is nil.
// See docker.ErrNilDockerClient for rationale.
func (s *ExecServiceAdapter) checkClient() error {
	if s.client == nil {
		return ErrNilDockerClient
	}
	return nil
}

// consoleSize maps the domain's optional [height, width] pair onto the SDK's
// ConsoleSize struct. A nil pointer yields the zero struct, which the daemon
// reads as "use the default size" — the same meaning the nil pointer carried
// in the frozen SDK.
//
// The size is dropped unless a TTY was requested. The frozen SDK sent it
// regardless and the daemon ignored it when Tty was false, which is the
// contract ofelia documents ("only honored when tty = true") and ships an
// example for. The split SDK instead rejects that combination client-side in
// getConsoleSize before issuing the request, so forwarding it unconditionally
// would turn a documented, previously working configuration into a permanent
// per-run failure.
func consoleSize(tty bool, size *[2]uint) client.ConsoleSize {
	if !tty || size == nil {
		return client.ConsoleSize{}
	}
	return client.ConsoleSize{Height: size[0], Width: size[1]}
}

// Create prepares an exec instance inside containerID and returns its exec ID.
// It only creates the instance — nothing runs until Start is called with that
// ID, and detaching is likewise decided there, not here.
//
// Returns ErrNilDockerClient when the adapter holds no SDK client,
// ErrNilExecConfig when config is nil, and a domain-mapped error (convertError)
// for Docker API failures. config.ConsoleSize is forwarded only when
// config.Tty is set; see consoleSize.
func (s *ExecServiceAdapter) Create(ctx context.Context, containerID string, config *domain.ExecConfig) (string, error) {
	if err := s.checkClient(); err != nil {
		return "", err
	}
	if config == nil {
		return "", ErrNilExecConfig
	}

	// ExecCreateOptions has no Detach field: detaching is decided at start
	// time (ExecStartOptions.Detach), which Start already passes through.
	execConfig := client.ExecCreateOptions{
		User:         config.User,
		Privileged:   config.Privileged,
		TTY:          config.Tty,
		AttachStdin:  config.AttachStdin,
		AttachStdout: config.AttachStdout,
		AttachStderr: config.AttachStderr,
		Cmd:          config.Cmd,
		Env:          config.Env,
		WorkingDir:   config.WorkingDir,
		ConsoleSize:  consoleSize(config.Tty, config.ConsoleSize),
	}

	resp, err := s.client.ExecCreate(ctx, containerID, execConfig)
	if err != nil {
		return "", convertError(err)
	}

	return resp.ID, nil
}

// Start starts an exec instance.
func (s *ExecServiceAdapter) Start(ctx context.Context, execID string, opts domain.ExecStartOptions) (*domain.HijackedResponse, error) {
	if err := s.checkClient(); err != nil {
		return nil, err
	}
	resp, err := s.client.ExecAttach(ctx, execID, client.ExecAttachOptions{
		TTY: opts.Tty,
	})
	if err != nil {
		return nil, convertError(err)
	}

	return &domain.HijackedResponse{
		Conn:   resp.Conn,
		Reader: resp.Reader,
	}, nil
}

// Inspect returns exec information.
func (s *ExecServiceAdapter) Inspect(ctx context.Context, execID string) (*domain.ExecInspect, error) {
	if err := s.checkClient(); err != nil {
		return nil, err
	}
	resp, err := s.client.ExecInspect(ctx, execID, client.ExecInspectOptions{})
	if err != nil {
		return nil, convertError(err)
	}

	return &domain.ExecInspect{
		ID:          resp.ID,
		ContainerID: resp.ContainerID,
		Running:     resp.Running,
		ExitCode:    resp.ExitCode,
		Pid:         resp.PID,
		// ProcessConfig is not available in official Docker SDK
		ProcessConfig: nil,
	}, nil
}

// execInspectAfterCancelTimeout bounds the inspection Run performs after ctx
// was canceled, on a fresh context: the canceled one would fail every call.
const execInspectAfterCancelTimeout = 10 * time.Second

// Run executes a command in a container and waits for it to complete.
//
// When ctx is canceled after the exec was created and before its result was
// read, Run stops reading its output and inspects the exec on a fresh bounded
// context. The Docker Engine API cannot stop an exec'd process, so Run reports
// what it finds: the exit code when the process has exited meanwhile,
// domain.ErrExecStillRunning when it is still running, and
// domain.ErrExecOutcomeUnknown when the inspection fails. Both errors name the
// exec ID. A cancellation before the exec was created returns the context
// error: no process was started.
func (s *ExecServiceAdapter) Run(
	ctx context.Context, containerID string, config *domain.ExecConfig, stdout, stderr io.Writer,
) (int, error) {
	if err := s.checkClient(); err != nil {
		return -1, err
	}
	if config == nil {
		return -1, ErrNilExecConfig
	}
	// Non-TTY mode demultiplexes via stdcopy.StdCopy, which panics if both
	// writers are nil and there is any output to dispatch. Guard the input
	// to keep the contract symmetric with TTY mode (which already tolerates
	// a nil stdout by skipping the copy).
	if !config.Tty && stdout == nil && stderr == nil {
		return -1, ErrNoExecOutputWriter
	}

	// Create exec instance
	execID, err := s.Create(ctx, containerID, config)
	if err != nil {
		return -1, err
	}

	// Start exec and attach
	hijacked, err := s.Start(ctx, execID, domain.ExecStartOptions{
		Detach: false,
		Tty:    config.Tty,
	})
	if err != nil {
		// The start request may have reached the daemon, which starts the
		// process, before the cancellation ended the call.
		if ctx.Err() != nil {
			return s.inspectAfterCancel(ctx, execID)
		}
		return -1, err
	}
	defer hijacked.Close()
	// The attached stream is not bound to ctx: close it on cancellation so
	// the copy below returns instead of waiting for the process to end.
	stopClose := context.AfterFunc(ctx, func() { _ = hijacked.Close() })
	defer stopClose()

	err = copyExecOutput(config.Tty, hijacked.Reader, stdout, stderr)
	if ctx.Err() != nil {
		return s.inspectAfterCancel(ctx, execID)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return -1, fmt.Errorf("copying exec output: %w", err)
	}

	// Get exit code
	inspect, err := s.Inspect(ctx, execID)
	if err != nil {
		if ctx.Err() != nil {
			return s.inspectAfterCancel(ctx, execID)
		}
		return -1, err
	}

	return inspect.ExitCode, nil
}

// copyExecOutput copies an attached exec stream to stdout and stderr. In TTY
// mode both are combined into stdout; otherwise the stream is demultiplexed.
func copyExecOutput(tty bool, r io.Reader, stdout, stderr io.Writer) error {
	var err error
	if tty {
		if stdout == nil {
			return nil
		}
		_, err = io.Copy(stdout, r)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, r)
	}
	if err != nil {
		return fmt.Errorf("reading exec stream: %w", err)
	}
	return nil
}

// inspectAfterCancel reports the state of an exec whose caller stopped
// waiting. It uses a fresh context because the caller's is already canceled;
// the canceled one is accepted, as in RunJob.cleanupOnDeadline, and not used
// as the parent, which would fail the inspection at once.
//
//nolint:contextcheck // intentional fresh ctx; parent already canceled
func (s *ExecServiceAdapter) inspectAfterCancel(_ context.Context, execID string) (int, error) {
	inspectCtx, cancel := context.WithTimeout(context.Background(), execInspectAfterCancelTimeout)
	defer cancel()
	inspect, err := s.Inspect(inspectCtx, execID)
	if err != nil {
		return -1, fmt.Errorf("%w: exec %s: %w", domain.ErrExecOutcomeUnknown, execID, err)
	}
	if inspect.Running {
		return -1, fmt.Errorf("%w: exec %s (pid %d)", domain.ErrExecStillRunning, execID, inspect.Pid)
	}
	return inspect.ExitCode, nil
}
