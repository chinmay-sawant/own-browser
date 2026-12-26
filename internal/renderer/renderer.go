package renderer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/isolation"
)

// RendererFlag is the command-line flag used to launch the browser binary in
// sandboxed renderer child mode.
const RendererFlag = "--renderer"

// Request is a control request sent from the browser process to a renderer child.
type Request struct {
	ID      string          `json:"id"`
	Op      string          `json:"op"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Response is a control response sent from a renderer child to the browser process.
type Response struct {
	ID      string          `json:"id"`
	OK      bool            `json:"ok"`
	Error   string          `json:"error,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// StatusPayload reports runtime identity and sandbox status for a renderer child.
type StatusPayload struct {
	PID       int    `json:"pid"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Sandboxed bool   `json:"sandboxed"`
}

// CommandFactory returns an isolation.CommandFactory that re-executes the
// current browser binary with RendererFlag.
func CommandFactory() isolation.CommandFactory {
	return func(ctx context.Context, _ isolation.SandboxConfig) (*exec.Cmd, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("renderer: resolve executable: %w", err)
		}
		return exec.CommandContext(ctx, exe, RendererFlag), nil
	}
}

// Run executes the sandboxed renderer child control loop over stdin/stdout.
// It fails closed by applying OS sandbox limits before reading any input.
func Run(stdin io.Reader, stdout io.Writer) error {
	if err := isolation.ApplyChildLimits(); err != nil {
		return fmt.Errorf("renderer: apply child sandbox limits: %w", err)
	}

	for {
		raw, err := broker.ReadControl(stdin)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return fmt.Errorf("renderer: read control: %w", err)
		}

		var req Request
		if err := json.Unmarshal(raw, &req); err != nil {
			if writeErr := writeResponse(stdout, Response{
				OK:    false,
				Error: "invalid request",
			}); writeErr != nil {
				return writeErr
			}
			continue
		}

		switch req.Op {
		case "ping":
			payload, err := json.Marshal(StatusPayload{
				PID:       os.Getpid(),
				OS:        runtime.GOOS,
				Arch:      runtime.GOARCH,
				Sandboxed: true,
			})
			if err != nil {
				return fmt.Errorf("renderer: marshal ping payload: %w", err)
			}
			if err := writeResponse(stdout, Response{
				ID:      req.ID,
				OK:      true,
				Payload: payload,
			}); err != nil {
				return err
			}
		case "shutdown":
			if err := writeResponse(stdout, Response{
				ID: req.ID,
				OK: true,
			}); err != nil {
				return err
			}
			return nil
		default:
			if err := writeResponse(stdout, Response{
				ID:    req.ID,
				OK:    false,
				Error: "unknown op",
			}); err != nil {
				return err
			}
		}
	}
}

func writeResponse(w io.Writer, resp Response) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("renderer: marshal response: %w", err)
	}
	if err := broker.WriteControl(w, raw); err != nil {
		return fmt.Errorf("renderer: write control: %w", err)
	}
	return nil
}

// Ping sends a "ping" request to a running managed tab child process and
// returns its reported StatusPayload.
func Ping(mt *isolation.ManagedTab) (StatusPayload, error) {
	if mt == nil {
		return StatusPayload{}, errors.New("renderer: nil managed tab")
	}
	reqBytes, err := json.Marshal(Request{
		ID: "ping",
		Op: "ping",
	})
	if err != nil {
		return StatusPayload{}, fmt.Errorf("renderer: marshal ping request: %w", err)
	}
	if err := mt.SendControl(reqBytes); err != nil {
		return StatusPayload{}, fmt.Errorf("renderer: send ping: %w", err)
	}
	respBytes, err := mt.ReadControl()
	if err != nil {
		return StatusPayload{}, fmt.Errorf("renderer: read ping response: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return StatusPayload{}, fmt.Errorf("renderer: unmarshal ping response: %w", err)
	}
	if !resp.OK {
		return StatusPayload{}, fmt.Errorf("renderer: ping failed: %s", resp.Error)
	}
	var status StatusPayload
	if err := json.Unmarshal(resp.Payload, &status); err != nil {
		return StatusPayload{}, fmt.Errorf("renderer: unmarshal status payload: %w", err)
	}
	return status, nil
}
