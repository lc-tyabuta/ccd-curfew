package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	ProtocolVersion  = 8
	MaxRequestBytes  = 64 << 10
	MaxResponseBytes = 4 << 20
)

type Command string

const (
	CommandStatus      Command = "status"
	CommandSnapshot    Command = "snapshot"
	CommandPause       Command = "pause"
	CommandResume      Command = "resume"
	CommandHistory     Command = "history"
	CommandSetSettings Command = "set_settings"
)

type SettingsValues struct {
	IdleThresholdMinutes int  `json:"idle_threshold_minutes"`
	Enabled              bool `json:"enabled"`
	RequireSwap          bool `json:"require_swap"`
	ConfirmationSeconds  int  `json:"confirmation_seconds"`
	MaxBatchSize         int  `json:"max_batch_size"`
	MaxSignalsPerHour    int  `json:"max_signals_per_hour"`
}

func (s *SettingsValues) UnmarshalJSON(contents []byte) error {
	type wire struct {
		IdleThresholdMinutes *int  `json:"idle_threshold_minutes"`
		Enabled              *bool `json:"enabled"`
		RequireSwap          *bool `json:"require_swap"`
		ConfirmationSeconds  *int  `json:"confirmation_seconds"`
		MaxBatchSize         *int  `json:"max_batch_size"`
		MaxSignalsPerHour    *int  `json:"max_signals_per_hour"`
	}
	var value wire
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("settings contain trailing JSON")
	}
	if value.IdleThresholdMinutes == nil || value.Enabled == nil || value.RequireSwap == nil || value.ConfirmationSeconds == nil ||
		value.MaxBatchSize == nil || value.MaxSignalsPerHour == nil {
		return errors.New("settings require idle_threshold_minutes, enabled, require_swap, confirmation_seconds, max_batch_size, and max_signals_per_hour")
	}
	*s = SettingsValues{
		IdleThresholdMinutes: *value.IdleThresholdMinutes,
		Enabled:              *value.Enabled,
		RequireSwap:          *value.RequireSwap,
		ConfirmationSeconds:  *value.ConfirmationSeconds,
		MaxBatchSize:         *value.MaxBatchSize,
		MaxSignalsPerHour:    *value.MaxSignalsPerHour,
	}
	return nil
}

type SettingsStatus struct {
	ConfigPath              string         `json:"config_path"`
	Revision                string         `json:"revision"`
	Saved                   SettingsValues `json:"saved"`
	Effective               SettingsValues `json:"effective"`
	IdleThresholdOverridden bool           `json:"idle_threshold_overridden"`
}

type Request struct {
	Version  int             `json:"version"`
	Command  Command         `json:"command"`
	Settings *SettingsValues `json:"settings,omitempty"`
	Revision string          `json:"revision,omitempty"`
}

type Response struct {
	Version int     `json:"version"`
	OK      bool    `json:"ok"`
	Error   string  `json:"error,omitempty"`
	Status  *Status `json:"status,omitempty"`
}

// runtimeSocketName is the daemon socket's name inside the private runtime
// directory.
const runtimeSocketName = "ccd-curfew.sock"

func RuntimeSocketPath() (string, error) {
	root := os.Getenv("XDG_RUNTIME_DIR")
	if root == "" || !filepath.IsAbs(root) {
		return "", errors.New("XDG_RUNTIME_DIR must be set to an absolute private directory")
	}
	return filepath.Join(filepath.Clean(root), "ccd-curfew", runtimeSocketName), nil
}

func Call(command Command) (Response, error) {
	return call(Request{Version: ProtocolVersion, Command: command})
}

func SetSettings(settings SettingsValues, revision string) (Response, error) {
	return call(Request{Version: ProtocolVersion, Command: CommandSetSettings, Settings: &settings, Revision: revision})
}

func call(requestValue Request) (Response, error) {
	path, err := RuntimeSocketPath()
	if err != nil {
		return Response{}, err
	}
	connection, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return Response{}, fmt.Errorf("connect to CCD Curfew daemon: %w", err)
	}
	return exchange(connection, requestValue, os.Geteuid())
}

func exchange(connection net.Conn, requestValue Request, expectedUID int) (Response, error) {
	defer connection.Close()
	if unixConnection, ok := connection.(*net.UnixConn); ok {
		uid, err := peerUID(unixConnection)
		if err != nil || uid != expectedUID {
			return Response{}, errors.New("daemon peer credentials do not match the selected endpoint")
		}
	}
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	request, err := json.Marshal(requestValue)
	if err != nil {
		return Response{}, err
	}
	request = append(request, '\n')
	if _, err := connection.Write(request); err != nil {
		return Response{}, err
	}
	if unixConnection, ok := connection.(*net.UnixConn); ok {
		if err := unixConnection.CloseWrite(); err != nil {
			return Response{}, err
		}
	}
	contents, err := io.ReadAll(io.LimitReader(connection, MaxResponseBytes+1))
	if err != nil {
		return Response{}, err
	}
	if len(contents) > MaxResponseBytes {
		return Response{}, errors.New("daemon response exceeds 4 MiB")
	}
	var response Response
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return Response{}, fmt.Errorf("decode daemon response: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Response{}, errors.New("daemon response contains trailing JSON")
	}
	if response.Version != ProtocolVersion {
		return Response{}, &ProtocolVersionError{Version: response.Version}
	}
	return response, nil
}

// ProtocolVersionError reports a response from a daemon that speaks a
// different protocol version. The daemon is running, typically from the
// version installed before an upgrade.
type ProtocolVersionError struct {
	Version int
}

func (e *ProtocolVersionError) Error() string {
	return fmt.Sprintf("unsupported daemon protocol version %d", e.Version)
}
