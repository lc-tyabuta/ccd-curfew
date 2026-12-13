// Package state owns the bounded, private crash-recovery state used to enforce
// at-most-once automatic SIGTERM delivery. It is deliberately not an event log.
package state

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

const (
	SchemaVersion      = 1
	MaxFileSize        = 1 << 20
	MaxRecords         = 4096
	MaxTerminalHistory = 256
	StateFilename      = "runtime-state.json"
)

type RecordStatus string

const (
	StatusIntentCommitted RecordStatus = "intent_committed"
	StatusSIGTERMSent     RecordStatus = "sigterm_sent"
	StatusConfirmedExited RecordStatus = "confirmed_exited"
	StatusAttention       RecordStatus = "attention_required"
	StatusUncertain       RecordStatus = "uncertain_delivery"
)

type IdentityKey struct {
	BootID     string `json:"boot_id"`
	PID        int    `json:"pid"`
	UID        int    `json:"uid"`
	StartTicks uint64 `json:"start_ticks"`
	RuleID     string `json:"rule_id"`
}

type Record struct {
	Identity      IdentityKey  `json:"identity"`
	Status        RecordStatus `json:"status"`
	UpdatedBootNS int64        `json:"updated_boot_ns"`
	UpdatedAt     time.Time    `json:"updated_at"`
	Reason        string       `json:"reason,omitempty"`
	SwapKiBBefore int64        `json:"swap_kib_before,omitempty"`
}

type Data struct {
	SchemaVersion int      `json:"schema_version"`
	BootID        string   `json:"boot_id"`
	Paused        bool     `json:"paused"`
	Records       []Record `json:"records"`
	SignalBootNS  []int64  `json:"signal_boot_ns"`
}

func NewData(bootID string) Data {
	return Data{SchemaVersion: SchemaVersion, BootID: bootID, Records: []Record{}, SignalBootNS: []int64{}}
}

// Clone returns an independent copy while preserving whether each slice is nil.
func (d Data) Clone() Data {
	d.Records = slices.Clone(d.Records)
	d.SignalBootNS = slices.Clone(d.SignalBootNS)
	return d
}

// Equal compares the persisted meaning of two documents. Empty and nil slices
// are equivalent, while ordering remains part of the durable representation.
func (d Data) Equal(other Data) bool {
	if d.SchemaVersion != other.SchemaVersion || d.BootID != other.BootID || d.Paused != other.Paused ||
		len(d.Records) != len(other.Records) || len(d.SignalBootNS) != len(other.SignalBootNS) {
		return false
	}
	for index := range d.Records {
		left, right := d.Records[index], other.Records[index]
		if left.Identity != right.Identity || left.Status != right.Status || left.UpdatedBootNS != right.UpdatedBootNS ||
			!left.UpdatedAt.Equal(right.UpdatedAt) || left.Reason != right.Reason || left.SwapKiBBefore != right.SwapKiBBefore {
			return false
		}
	}
	for index := range d.SignalBootNS {
		if d.SignalBootNS[index] != other.SignalBootNS[index] {
			return false
		}
	}
	return true
}

// Store keeps an open descriptor for the verified private directory only for
// the duration of each operation. Temporary fds are closed on every path.
type Store struct {
	Directory string
	UID       int
}

func DefaultDirectory() (string, error) {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("XDG_STATE_HOME must be absolute")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("create state home: %w", err)
	}
	return filepath.Join(filepath.Clean(root), "ccd-curfew"), nil
}

func New(directory string, uid int) *Store { return &Store{Directory: directory, UID: uid} }

func (s *Store) Load(currentBootID string, bootNow time.Duration) (Data, error) {
	dirfd, err := s.openDirectory(true)
	if err != nil {
		return Data{}, err
	}
	defer unix.Close(dirfd)
	fd, err := unix.Openat(dirfd, StateFilename, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return NewData(currentBootID), nil
	}
	if err != nil {
		return Data{}, fmt.Errorf("open runtime state: %w", err)
	}
	file := os.NewFile(uintptr(fd), StateFilename)
	defer file.Close()
	if err := verifyFile(fd, s.UID); err != nil {
		return Data{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return Data{}, err
	}
	if info.Size() > MaxFileSize {
		return Data{}, errors.New("runtime state exceeds 1 MiB")
	}
	contents, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil {
		return Data{}, err
	}
	if len(contents) > MaxFileSize {
		return Data{}, errors.New("runtime state exceeds 1 MiB")
	}
	data, err := decodeData(contents, currentBootID, bootNow)
	if err != nil {
		return Data{}, err
	}
	// An intent with no persisted syscall result is uncertain after restart.
	for index := range data.Records {
		if data.Records[index].Status == StatusIntentCommitted {
			data.Records[index].Status = StatusUncertain
			data.Records[index].Reason = "daemon_restarted_after_intent"
		}
	}
	return data, nil
}

func decodeData(contents []byte, currentBootID string, bootNow time.Duration) (Data, error) {
	var data Data
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&data); err != nil {
		return Data{}, fmt.Errorf("decode runtime state: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Data{}, errors.New("runtime state contains trailing JSON")
	}
	if err := data.validateDocument(); err != nil {
		return Data{}, err
	}
	if data.BootID != currentBootID {
		current := NewData(currentBootID)
		current.Paused = data.Paused
		return current, nil
	}
	if err := data.validateBootTimes(bootNow); err != nil {
		return Data{}, err
	}
	return data, nil
}

func (s *Store) verifyExistingState(dirfd int) error {
	fd, err := unix.Openat(dirfd, StateFilename, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect existing runtime state: %w", err)
	}
	defer unix.Close(fd)
	return verifyFile(fd, s.UID)
}

func (s *Store) Save(data Data) error {
	if err := data.validateDocument(); err != nil {
		return err
	}
	contents, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(contents) > MaxFileSize {
		return errors.New("runtime state exceeds 1 MiB")
	}
	contents = append(contents, '\n')
	dirfd, err := s.openDirectory(true)
	if err != nil {
		return err
	}
	defer unix.Close(dirfd)
	if err := s.verifyExistingState(dirfd); err != nil {
		return err
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("create state temporary name: %w", err)
	}
	temporary := ".runtime-state-" + hex.EncodeToString(random[:]) + ".tmp"
	fd, err := unix.Openat(dirfd, temporary, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create runtime state temporary file: %w", err)
	}
	file := os.NewFile(uintptr(fd), temporary)
	remove := true
	defer func() {
		_ = file.Close()
		if remove {
			_ = unix.Unlinkat(dirfd, temporary, 0)
		}
	}()
	if err := verifyFile(fd, s.UID); err != nil {
		return err
	}
	if _, err := file.Write(contents); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := unix.Renameat(dirfd, temporary, dirfd, StateFilename); err != nil {
		return fmt.Errorf("replace runtime state: %w", err)
	}
	remove = false
	if err := unix.Fsync(dirfd); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOTSUP) {
		return fmt.Errorf("sync runtime state directory: %w", err)
	}
	return nil
}

func (s *Store) openDirectory(create bool) (int, error) {
	if !filepath.IsAbs(s.Directory) {
		return -1, errors.New("runtime state directory must be absolute")
	}
	if create {
		parent := filepath.Dir(s.Directory)
		parentfd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return -1, fmt.Errorf("open state parent: %w", err)
		}
		defer unix.Close(parentfd)
		if err := verifyDirectoryFD(parentfd, s.UID, false); err != nil {
			return -1, err
		}
		base := filepath.Base(s.Directory)
		if base == "." || base == string(filepath.Separator) {
			return -1, errors.New("invalid runtime state directory")
		}
		if err := unix.Mkdirat(parentfd, base, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, err
		}
		fd, err := unix.Openat(parentfd, base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return -1, fmt.Errorf("open runtime state directory: %w", err)
		}
		if err := verifyDirectoryFD(fd, s.UID, true); err != nil {
			unix.Close(fd)
			return -1, err
		}
		return fd, nil
	}
	fd, err := unix.Open(s.Directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, fmt.Errorf("open runtime state directory: %w", err)
	}
	if err := verifyDirectoryFD(fd, s.UID, true); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func verifyDirectoryFD(fd, uid int, private bool) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || int(stat.Uid) != uid {
		return errors.New("runtime state directory type or owner is unsafe")
	}
	permissions := uint32(stat.Mode) & 0o777
	if permissions&0o022 != 0 || private && permissions != 0o700 {
		return fmt.Errorf("runtime state directory permissions are unsafe: %04o", permissions)
	}
	return nil
}

func verifyFile(fd, uid int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != uid || stat.Nlink != 1 {
		return errors.New("runtime state file type, owner, or link count is unsafe")
	}
	if uint32(stat.Mode)&0o777 != 0o600 {
		return errors.New("runtime state file permissions are unsafe")
	}
	return nil
}

func (d Data) Validate(currentBootID string, bootNow time.Duration) error {
	if err := d.validateDocument(); err != nil {
		return err
	}
	if d.BootID != currentBootID {
		return errors.New("runtime state boot ID is inconsistent")
	}
	return d.validateBootTimes(bootNow)
}

func (d Data) validateDocument() error {
	if d.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported runtime state schema %d", d.SchemaVersion)
	}
	if d.BootID == "" {
		return errors.New("runtime state boot ID is missing")
	}
	if len(d.Records) > MaxRecords || len(d.SignalBootNS) > MaxRecords {
		return errors.New("runtime state record bound exceeded")
	}
	seen := make(map[IdentityKey]struct{}, len(d.Records))
	for _, record := range d.Records {
		if record.Identity.BootID != d.BootID || record.Identity.PID <= 0 || record.Identity.UID < 0 || record.Identity.RuleID == "" {
			return errors.New("runtime state contains an invalid identity")
		}
		if _, duplicate := seen[record.Identity]; duplicate {
			return errors.New("runtime state contains a duplicate identity")
		}
		seen[record.Identity] = struct{}{}
		if !validStatus(record.Status) || record.UpdatedBootNS < 0 {
			return errors.New("runtime state contains an invalid record")
		}
	}
	previous := int64(-1)
	for _, timestamp := range d.SignalBootNS {
		if timestamp < 0 || timestamp < previous {
			return errors.New("runtime state contains invalid signal timestamps")
		}
		previous = timestamp
	}
	return nil
}

func (d Data) validateBootTimes(bootNow time.Duration) error {
	if bootNow < 0 || int64(bootNow) < 0 {
		return errors.New("invalid current boot-relative time")
	}
	for _, record := range d.Records {
		if record.UpdatedBootNS > int64(bootNow) {
			return errors.New("runtime state contains an invalid record")
		}
	}
	for _, timestamp := range d.SignalBootNS {
		if timestamp > int64(bootNow) {
			return errors.New("runtime state contains invalid signal timestamps")
		}
	}
	return nil
}

func validStatus(status RecordStatus) bool {
	switch status {
	case StatusIntentCommitted, StatusSIGTERMSent, StatusConfirmedExited, StatusAttention, StatusUncertain:
		return true
	default:
		return false
	}
}

func (d *Data) Upsert(record Record) {
	for index := range d.Records {
		if d.Records[index].Identity == record.Identity {
			d.Records[index] = record
			return
		}
	}
	d.Records = append(d.Records, record)
	sort.Slice(d.Records, func(i, j int) bool {
		if d.Records[i].Identity.PID != d.Records[j].Identity.PID {
			return d.Records[i].Identity.PID < d.Records[j].Identity.PID
		}
		return d.Records[i].Identity.StartTicks < d.Records[j].Identity.StartTicks
	})
}

func (d Data) HasAttempt(key IdentityKey) bool {
	for _, record := range d.Records {
		if record.Identity == key {
			return true
		}
	}
	return false
}

func (d *Data) Prune(nowBoot time.Duration, nowWall time.Time, live map[IdentityKey]struct{}) error {
	hourAgo := int64(nowBoot - time.Hour)
	if nowBoot < time.Hour {
		hourAgo = 0
	}
	timestamps := d.SignalBootNS[:0]
	for _, value := range d.SignalBootNS {
		if value >= hourAgo {
			timestamps = append(timestamps, value)
		}
	}
	d.SignalBootNS = timestamps
	cutoff := nowWall.Add(-7 * 24 * time.Hour)
	kept := make([]Record, 0, len(d.Records))
	terminal := make([]Record, 0, min(len(d.Records), MaxTerminalHistory))
	for _, record := range d.Records {
		_, isLive := live[record.Identity]
		if isLive || record.Status == StatusIntentCommitted || record.Status == StatusSIGTERMSent || record.Status == StatusUncertain {
			kept = append(kept, record)
			continue
		}
		if record.UpdatedAt.Before(cutoff) {
			continue
		}
		terminal = append(terminal, record)
	}
	sort.Slice(terminal, func(i, j int) bool {
		return terminal[i].UpdatedAt.After(terminal[j].UpdatedAt)
	})
	kept = append(kept, terminal[:min(len(terminal), MaxTerminalHistory)]...)
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Identity.PID != kept[j].Identity.PID {
			return kept[i].Identity.PID < kept[j].Identity.PID
		}
		return kept[i].Identity.StartTicks < kept[j].Identity.StartTicks
	})
	if len(kept) > MaxRecords {
		return errors.New("runtime state capacity reached")
	}
	d.Records = kept
	if len(d.SignalBootNS) > MaxRecords {
		return errors.New("runtime state capacity reached")
	}
	return nil
}
