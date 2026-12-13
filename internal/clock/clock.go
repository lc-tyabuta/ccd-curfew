package clock

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const BootIDPath = "/proc/sys/kernel/random/boot_id"

// Source supplies boot-relative time for every automatic-delivery deadline.
// Wall time is retained only for presentation and journal timestamps.
type Source interface {
	BootNow() (time.Duration, error)
	WallNow() time.Time
}

type Linux struct{}

func (Linux) BootNow() (time.Duration, error) {
	var value unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &value); err != nil {
		return 0, fmt.Errorf("read CLOCK_BOOTTIME: %w", err)
	}
	return durationFromTimespec(value.Sec, value.Nsec)
}

func durationFromTimespec(seconds, nanoseconds int64) (time.Duration, error) {
	if seconds < 0 || nanoseconds < 0 || nanoseconds >= int64(time.Second) || seconds > (math.MaxInt64-nanoseconds)/int64(time.Second) {
		return 0, errors.New("invalid CLOCK_BOOTTIME value")
	}
	return time.Duration(seconds)*time.Second + time.Duration(nanoseconds), nil
}

func (Linux) WallNow() time.Time { return time.Now() }

func ReadBootID(path string) (string, error) {
	if path == "" {
		path = BootIDPath
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read boot ID: %w", err)
	}
	bootID := strings.TrimSpace(string(contents))
	if !validBootID(bootID) {
		return "", errors.New("invalid boot ID")
	}
	return bootID, nil
}

func validBootID(value string) bool {
	if len(value) != 36 || strings.ContainsAny(value, "\r\n\t ") {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", character) {
			return false
		}
	}
	return true
}

type Fake struct {
	Boot time.Duration
	Wall time.Time
	Err  error
}

func (f *Fake) BootNow() (time.Duration, error) { return f.Boot, f.Err }
func (f *Fake) WallNow() time.Time              { return f.Wall }
