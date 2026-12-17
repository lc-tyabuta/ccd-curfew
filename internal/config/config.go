package config

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type MonitorConfig struct {
	IntervalSeconds float64 `json:"interval_seconds"`
}

type LoggingConfig struct {
	Directory           string `json:"directory,omitempty"`
	Level               string `json:"level"`
	DeprecatedDirectory bool   `json:"-"`
}

func (c *LoggingConfig) UnmarshalJSON(contents []byte) error {
	type wire struct {
		Directory *string `json:"directory"`
		Level     *string `json:"level"`
	}
	var value wire
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.Directory != nil {
		c.Directory = expandHome(*value.Directory)
		c.DeprecatedDirectory = true
	}
	if value.Level != nil {
		c.Level = *value.Level
	}
	return nil
}

const (
	LogLevelInfo    = "info"
	LogLevelVerbose = "verbose"
	MaxFileSize     = 64 << 10
)

var ErrFileTooLarge = errors.New("configuration exceeds 64 KiB")

var afterSecureOpen = func() {}

var (
	writeConfiguration  = func(file *os.File, contents []byte) (int, error) { return file.Write(contents) }
	syncConfiguration   = func(file *os.File) error { return file.Sync() }
	closeConfiguration  = func(file *os.File) error { return file.Close() }
	renameConfiguration = unix.Renameat
	syncConfigDirectory = unix.Fsync
)

// LoadResult binds automation authorization to the exact bytes returned in
// Config. Read-only callers may use Config even when AutomationError is set.
type LoadResult struct {
	Config          Config
	Revision        string
	automationError error
}

func (r LoadResult) AutomationError() error { return r.automationError }

type ClaudeDesktopSSHConfig struct {
	IdleThresholdMinutes int               `json:"idle_threshold_minutes"`
	AutoCleanup          AutoCleanupConfig `json:"auto_cleanup"`
	// LegacyIdleThreshold reports how the load-only idle_threshold_hours key
	// was handled. It is never written back.
	LegacyIdleThreshold LegacyIdleThresholdUse `json:"-"`
}

// LegacyIdleThresholdUse records the handling of the legacy
// idle_threshold_hours key for a startup warning.
type LegacyIdleThresholdUse int

const (
	LegacyIdleThresholdAbsent LegacyIdleThresholdUse = iota
	// LegacyIdleThresholdApplied means idle_threshold_minutes was absent and
	// the legacy hours value was converted to minutes.
	LegacyIdleThresholdApplied
	// LegacyIdleThresholdIgnored means idle_threshold_minutes was present, so
	// the legacy hours value was not used.
	LegacyIdleThresholdIgnored
)

// UnmarshalJSON accepts detached_grace_seconds as load-only compatibility for
// configurations written by the removed manual cleanup workflow. It is ignored
// and is never written back. The removed residual_judgement_hours key is
// rejected with an actionable rename error and is never applied.
//
// idle_threshold_hours is load-only compatibility for configurations written
// before the threshold moved to minutes. It is used, as hours, only when
// idle_threshold_minutes is absent, and it is never written back.
func (c *ClaudeDesktopSSHConfig) UnmarshalJSON(contents []byte) error {
	type wire struct {
		DetachedGraceSeconds   *float64        `json:"detached_grace_seconds"`
		IdleThresholdMinutes   *int            `json:"idle_threshold_minutes"`
		IdleThresholdHours     *int            `json:"idle_threshold_hours"`
		ResidualJudgementHours json.RawMessage `json:"residual_judgement_hours"`
		AutoCleanup            json.RawMessage `json:"auto_cleanup"`
	}
	var value wire
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.ResidualJudgementHours != nil {
		return errors.New("rules.claude_desktop_ssh.residual_judgement_hours was renamed to idle_threshold_minutes; rename the key and give the value in minutes")
	}
	c.LegacyIdleThreshold = LegacyIdleThresholdAbsent
	switch {
	case value.IdleThresholdMinutes != nil:
		c.IdleThresholdMinutes = *value.IdleThresholdMinutes
		if value.IdleThresholdHours != nil {
			c.LegacyIdleThreshold = LegacyIdleThresholdIgnored
		}
	case value.IdleThresholdHours != nil:
		hours := *value.IdleThresholdHours
		// Bound the hours before multiplying so the conversion cannot
		// overflow and an out-of-range legacy value names its own key.
		if hours < MinLegacyIdleThresholdHours || hours > MaxLegacyIdleThresholdHours {
			return fmt.Errorf("rules.claude_desktop_ssh.idle_threshold_hours must be a whole number between %d and %d; prefer idle_threshold_minutes", MinLegacyIdleThresholdHours, MaxLegacyIdleThresholdHours)
		}
		c.IdleThresholdMinutes = hours * 60
		c.LegacyIdleThreshold = LegacyIdleThresholdApplied
	}
	if len(value.AutoCleanup) > 0 {
		decoder = json.NewDecoder(bytes.NewReader(value.AutoCleanup))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&c.AutoCleanup); err != nil {
			return err
		}
	}
	return nil
}

type AutoCleanupConfig struct {
	Enabled             bool `json:"enabled"`
	RequireSwap         bool `json:"require_swap"`
	ConfirmationSeconds int  `json:"confirmation_seconds"`
	MaxBatchSize        int  `json:"max_batch_size"`
	MaxSignalsPerHour   int  `json:"max_signals_per_hour"`
}

const (
	MinIdleThresholdMinutes = 5
	MaxIdleThresholdMinutes = 30 * 24 * 60
	// The legacy hours key accepts the whole hours whose minutes fall within
	// the minute range.
	MinLegacyIdleThresholdHours = (MinIdleThresholdMinutes + 59) / 60
	MaxLegacyIdleThresholdHours = MaxIdleThresholdMinutes / 60
	MinConfirmationSeconds      = 5
	MaxConfirmationSeconds      = 600
	// A cleanup limit of zero means no limit.
	MinBatchSizeLimit      = 0
	MaxBatchSizeLimit      = 64
	MinSignalsPerHourLimit = 0
	MaxSignalsPerHourLimit = 1024
)

const MinimumMonitorInterval = 10 * time.Millisecond
const MinimumResidentRefreshInterval = time.Second

type RulesConfig struct {
	ClaudeDesktopSSH ClaudeDesktopSSHConfig `json:"claude_desktop_ssh"`
}

type CleanupConfig struct {
	TermGraceSeconds float64 `json:"term_grace_seconds"`
}

// UnmarshalJSON accepts kill_grace_seconds as load-only compatibility for the
// removed SIGKILL workflow. It is ignored and is never written back.
func (c *CleanupConfig) UnmarshalJSON(contents []byte) error {
	type wire struct {
		TermGraceSeconds *float64 `json:"term_grace_seconds"`
		KillGraceSeconds *float64 `json:"kill_grace_seconds"`
	}
	var value wire
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.TermGraceSeconds != nil {
		c.TermGraceSeconds = *value.TermGraceSeconds
	}
	return nil
}

type Config struct {
	Monitor MonitorConfig `json:"monitor"`
	Logging LoggingConfig `json:"logging"`
	Rules   RulesConfig   `json:"rules"`
	Cleanup CleanupConfig `json:"cleanup"`
}

func Default() Config {
	return Config{
		Monitor: MonitorConfig{IntervalSeconds: 5},
		Logging: LoggingConfig{Level: LogLevelInfo},
		Rules: RulesConfig{ClaudeDesktopSSH: ClaudeDesktopSSHConfig{
			IdleThresholdMinutes: 30 * 60,
			AutoCleanup: AutoCleanupConfig{
				Enabled: true, RequireSwap: false, ConfirmationSeconds: 30,
				MaxBatchSize: 0, MaxSignalsPerHour: 0,
			},
		}},
		Cleanup: CleanupConfig{TermGraceSeconds: 10},
	}
}

func DefaultPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user configuration directory: %w", err)
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("user configuration directory must be absolute")
	}
	return filepath.Join(filepath.Clean(root), "ccd-curfew", "config.json"), nil
}

func expandHome(path string) string {
	if path == "~" || len(path) > 2 && path[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func Load(path string) (Config, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return Config{}, err
		}
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Default(), nil
		}
		return Config{}, err
	}
	file := os.NewFile(uintptr(fd), filepath.Base(path))
	defer file.Close()
	contents, err := readBounded(file)
	if err != nil {
		return Config{}, err
	}
	return decode(path, contents)
}

// LoadWithSecurity loads configuration for daemon use. If the secure open is
// unavailable, a bounded permissive load preserves monitoring compatibility,
// but its bytes carry an automation blocker.
func LoadWithSecurity(path string, uid int) (LoadResult, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return LoadResult{}, err
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return LoadResult{}, err
	}
	path = filepath.Clean(absolute)
	contents, missing, securityErr := readSecure(path, uid)
	if securityErr == nil {
		if missing {
			return LoadResult{Config: Default(), Revision: missingRevision}, nil
		}
		value, err := decode(path, contents)
		return LoadResult{Config: value, Revision: revisionFor(contents)}, err
	}
	value, contents, err := loadWithBytes(path)
	if err != nil {
		return LoadResult{}, err
	}
	revision := missingRevision
	if contents != nil {
		revision = revisionFor(contents)
	}
	return LoadResult{Config: value, Revision: revision, automationError: fmt.Errorf("configuration is unsafe for automatic cleanup: %w", securityErr)}, nil
}

func loadWithBytes(path string) (Config, []byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil, nil
	}
	if err != nil {
		return Config{}, nil, err
	}
	file := os.NewFile(uintptr(fd), filepath.Base(path))
	defer file.Close()
	contents, err := readBounded(file)
	if err != nil {
		return Config{}, nil, err
	}
	value, err := decode(path, contents)
	return value, contents, err
}

func decode(path string, contents []byte) (Config, error) {
	result := Default()
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse %s: trailing JSON data", path)
	}
	if err := result.Validate(); err != nil {
		return Config{}, err
	}
	return result, nil
}

func readBounded(file *os.File) ([]byte, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxFileSize {
		return nil, ErrFileTooLarge
	}
	contents, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(contents) > MaxFileSize {
		return nil, ErrFileTooLarge
	}
	return contents, nil
}

const missingRevision = "missing:v1"

var ErrRevisionConflict = errors.New("configuration changed; reload settings and try again")

func revisionFor(contents []byte) string {
	digest := sha256.Sum256(contents)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func Save(path string, value Config) error {
	_, err := save(path, value, "", false)
	return err
}

// SaveIfRevision atomically replaces an authorized configuration only when
// the destination still has the opaque revision presented by its reader.
func SaveIfRevision(path string, value Config, expectedRevision string) (string, error) {
	if expectedRevision == "" {
		return "", errors.New("configuration revision is required")
	}
	return save(path, value, expectedRevision, true)
}

func save(path string, value Config, expectedRevision string, checkRevision bool) (string, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return "", err
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	path = filepath.Clean(absolute)
	if err := value.Validate(); err != nil {
		return "", err
	}
	// logging.directory is load-only compatibility and is never written back.
	value.Logging.Directory = ""
	value.Logging.DeprecatedDirectory = false
	// idle_threshold_hours is load-only compatibility and is never written back.
	value.Rules.ClaudeDesktopSSH.LegacyIdleThreshold = LegacyIdleThresholdAbsent
	contents, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	contents = append(contents, '\n')
	directory := filepath.Dir(path)
	name := filepath.Base(path)
	if name == "." || name == string(filepath.Separator) {
		return "", errors.New("invalid configuration file path")
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	dirfd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", fmt.Errorf("open configuration directory: %w", err)
	}
	defer unix.Close(dirfd)
	if err := verifyDirectory(dirfd, os.Geteuid()); err != nil {
		return "", err
	}
	currentRevision, err := destinationRevision(dirfd, name, os.Geteuid())
	if err != nil {
		return "", err
	}
	if checkRevision && currentRevision != expectedRevision {
		return "", ErrRevisionConflict
	}
	temporaryName, err := randomTemporaryName()
	if err != nil {
		return "", err
	}
	fd, err := unix.Openat(dirfd, temporaryName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("create configuration temporary file: %w", err)
	}
	temporary := os.NewFile(uintptr(fd), temporaryName)
	removeTemporary := true
	defer func() {
		_ = temporary.Close()
		if removeTemporary {
			_ = unix.Unlinkat(dirfd, temporaryName, 0)
		}
	}()
	if err := verifyFile(fd, os.Geteuid()); err != nil {
		return "", err
	}
	if err := writeAll(temporary, contents); err != nil {
		_ = temporary.Close()
		return "", err
	}
	if err := syncConfiguration(temporary); err != nil {
		_ = temporary.Close()
		return "", err
	}
	if err := closeConfiguration(temporary); err != nil {
		return "", err
	}
	if err := renameConfiguration(dirfd, temporaryName, dirfd, name); err != nil {
		return "", fmt.Errorf("replace configuration: %w", err)
	}
	removeTemporary = false
	if err := syncConfigDirectory(dirfd); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOTSUP) {
		return "", fmt.Errorf("sync configuration directory: %w", err)
	}
	return revisionFor(contents), nil
}

func writeAll(file *os.File, contents []byte) error {
	for len(contents) > 0 {
		written, err := writeConfiguration(file, contents)
		if err != nil {
			return err
		}
		if written <= 0 || written > len(contents) {
			return io.ErrShortWrite
		}
		contents = contents[written:]
	}
	return nil
}

func randomTemporaryName() (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("create configuration temporary name: %w", err)
	}
	return ".ccd-curfew-config-" + hex.EncodeToString(random[:]) + ".tmp", nil
}

func destinationRevision(dirfd int, name string, uid int) (string, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return missingRevision, nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect existing configuration: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if err := verifyFile(fd, uid); err != nil {
		return "", err
	}
	contents, err := readBounded(file)
	if err != nil {
		return "", err
	}
	return revisionFor(contents), nil
}

func readSecure(path string, uid int) ([]byte, bool, error) {
	cleaned := filepath.Clean(path)
	directory, name := filepath.Dir(cleaned), filepath.Base(cleaned)
	if name == "." || name == string(filepath.Separator) {
		return nil, false, errors.New("invalid configuration file path")
	}
	dirfd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("open configuration directory securely: %w", err)
	}
	defer unix.Close(dirfd)
	if err := verifyDirectory(dirfd, uid); err != nil {
		return nil, false, err
	}
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("open configuration securely: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if err := verifyFile(fd, uid); err != nil {
		return nil, false, err
	}
	afterSecureOpen()
	contents, err := readBounded(file)
	return contents, false, err
}

func verifyDirectory(fd, uid int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || int(stat.Uid) != uid {
		return errors.New("configuration directory type or owner is unsafe for automatic cleanup")
	}
	if uint32(stat.Mode)&0o022 != 0 {
		return errors.New("configuration directory is writable by group or others; automatic cleanup is disabled")
	}
	return nil
}

func verifyFile(fd, uid int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != uid || stat.Nlink != 1 {
		return errors.New("configuration type, owner, or link count is unsafe for automatic cleanup")
	}
	if uint32(stat.Mode)&0o022 != 0 {
		return errors.New("configuration is writable by group or others; automatic cleanup is disabled")
	}
	return nil
}

func (c Config) Validate() error {
	checks := []struct {
		name  string
		value float64
	}{
		{"monitor.interval_seconds", c.Monitor.IntervalSeconds},
		{"cleanup.term_grace_seconds", c.Cleanup.TermGraceSeconds},
	}
	for _, check := range checks {
		minimum := time.Nanosecond
		if check.name == "monitor.interval_seconds" {
			minimum = MinimumMonitorInterval
		}
		if _, err := DurationFromSeconds(check.name, check.value, minimum); err != nil {
			return err
		}
	}
	minutes := c.Rules.ClaudeDesktopSSH.IdleThresholdMinutes
	if minutes < MinIdleThresholdMinutes || minutes > MaxIdleThresholdMinutes {
		return fmt.Errorf("rules.claude_desktop_ssh.idle_threshold_minutes must be a whole number between %d and %d", MinIdleThresholdMinutes, MaxIdleThresholdMinutes)
	}
	auto := c.Rules.ClaudeDesktopSSH.AutoCleanup
	if auto.ConfirmationSeconds < MinConfirmationSeconds || auto.ConfirmationSeconds > MaxConfirmationSeconds {
		return fmt.Errorf("rules.claude_desktop_ssh.auto_cleanup.confirmation_seconds must be a whole number between %d and %d", MinConfirmationSeconds, MaxConfirmationSeconds)
	}
	if auto.MaxBatchSize < MinBatchSizeLimit || auto.MaxBatchSize > MaxBatchSizeLimit {
		return fmt.Errorf("rules.claude_desktop_ssh.auto_cleanup.max_batch_size must be between %d and %d (0 means no limit)", MinBatchSizeLimit, MaxBatchSizeLimit)
	}
	if auto.MaxSignalsPerHour < MinSignalsPerHourLimit || auto.MaxSignalsPerHour > MaxSignalsPerHourLimit {
		return fmt.Errorf("rules.claude_desktop_ssh.auto_cleanup.max_signals_per_hour must be between %d and %d (0 means no limit)", MinSignalsPerHourLimit, MaxSignalsPerHourLimit)
	}
	if !strings.EqualFold(c.Logging.Level, LogLevelInfo) && !strings.EqualFold(c.Logging.Level, LogLevelVerbose) {
		return fmt.Errorf("logging.level must be %q or %q", LogLevelInfo, LogLevelVerbose)
	}
	return nil
}

// DurationFromSeconds performs the checked floating-point conversion shared by
// configuration, CLI overrides, tickers, and timers.
func DurationFromSeconds(name string, seconds float64, minimum time.Duration) (time.Duration, error) {
	maximumSeconds := float64(math.MaxInt64) / float64(time.Second)
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds > maximumSeconds {
		return 0, fmt.Errorf("%s must be positive and safely representable as a duration", name)
	}
	nanoseconds := seconds * float64(time.Second)
	if nanoseconds < 1 || nanoseconds > float64(math.MaxInt64) {
		return 0, fmt.Errorf("%s must be positive and safely representable as a duration", name)
	}
	duration := time.Duration(nanoseconds)
	if duration <= 0 || duration < minimum {
		return 0, fmt.Errorf("%s must be at least %s", name, minimum)
	}
	return duration, nil
}

// FormatIdleThreshold presents a threshold in minutes as days, hours, and
// minutes, omitting zero parts, for example "1 day 6 hours" for 1800.
func FormatIdleThreshold(minutes int) string {
	if minutes <= 0 {
		return "0 minutes"
	}
	parts := make([]string, 0, 3)
	for _, unit := range []struct {
		size     int
		singular string
		plural   string
	}{{24 * 60, "day", "days"}, {60, "hour", "hours"}, {1, "minute", "minutes"}} {
		count := minutes / unit.size
		minutes %= unit.size
		switch {
		case count == 1:
			parts = append(parts, "1 "+unit.singular)
		case count > 1:
			parts = append(parts, fmt.Sprintf("%d %s", count, unit.plural))
		}
	}
	return strings.Join(parts, " ")
}
