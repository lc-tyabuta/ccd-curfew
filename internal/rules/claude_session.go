package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"golang.org/x/sys/unix"
)

const maximumClaudeSessionFileSize = 64 << 10

type claudeSessionFile struct {
	PID             *int64  `json:"pid"`
	ProcStart       *string `json:"procStart"`
	Status          *string `json:"status"`
	StatusUpdatedAt *int64  `json:"statusUpdatedAt"`
}

func validateSessionDirectoryStat(stat unix.Stat_t, uid int) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFDIR && int(stat.Uid) == uid && stat.Mode&0o077 == 0
}

func validateSessionFileStat(stat unix.Stat_t, uid int) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && int(stat.Uid) == uid && stat.Nlink == 1 &&
		stat.Mode&0o002 == 0 && stat.Size >= 0 && stat.Size <= maximumClaudeSessionFileSize
}

func (r *ClaudeDesktopSSHRule) openSessionDirectory(uid int) (int, bool) {
	directoryFlags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	homeFD, err := unix.Open(r.canonicalHome, directoryFlags, 0)
	if err != nil {
		return -1, false
	}
	defer unix.Close(homeFD)
	dotClaudeFD, err := unix.Openat(homeFD, ".claude", directoryFlags, 0)
	if err != nil {
		return -1, false
	}
	defer unix.Close(dotClaudeFD)
	sessionsFD, err := unix.Openat(dotClaudeFD, "sessions", directoryFlags, 0)
	if err != nil {
		return -1, false
	}
	var stat unix.Stat_t
	if err := unix.Fstat(sessionsFD, &stat); err != nil || !validateSessionDirectoryStat(stat, uid) {
		_ = unix.Close(sessionsFD)
		return -1, false
	}
	return sessionsFD, true
}

func readClaudeSessionFile(sessionsFD int, process model.ProcessInfo) model.SessionActivity {
	fileFD, err := unix.Openat(sessionsFD, strconv.Itoa(process.PID())+".json",
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return model.SessionActivity{}
	}
	file := os.NewFile(uintptr(fileFD), "")
	if file == nil {
		_ = unix.Close(fileFD)
		return model.SessionActivity{}
	}
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fileFD, &stat); err != nil || !validateSessionFileStat(stat, process.UID()) {
		return model.SessionActivity{}
	}
	contents, err := io.ReadAll(io.LimitReader(file, maximumClaudeSessionFileSize+1))
	if err != nil || len(contents) > maximumClaudeSessionFileSize {
		return model.SessionActivity{}
	}
	return parseClaudeSessionFile(contents, process)
}

func parseClaudeSessionFile(contents []byte, process model.ProcessInfo) model.SessionActivity {
	var session claudeSessionFile
	decoder := json.NewDecoder(bytes.NewReader(contents))
	if err := decoder.Decode(&session); err != nil {
		return model.SessionActivity{}
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return model.SessionActivity{}
	}
	if session.PID == nil || *session.PID != int64(process.PID()) || session.ProcStart == nil ||
		*session.ProcStart != strconv.FormatUint(process.Identity.StartTicks, 10) || session.Status == nil ||
		session.StatusUpdatedAt == nil || *session.StatusUpdatedAt <= 0 {
		return model.SessionActivity{}
	}
	status := model.SessionStatus(*session.Status)
	switch status {
	case model.SessionStatusIdle, model.SessionStatusBusy, model.SessionStatusWaiting:
	default:
		return model.SessionActivity{}
	}
	return model.SessionActivity{Status: status, StatusSince: time.UnixMilli(*session.StatusUpdatedAt)}
}

// ObserveSessionActivity reads fresh evidence for one exact identity.
func (r *ClaudeDesktopSSHRule) ObserveSessionActivity(process model.ProcessInfo) model.SessionActivity {
	if r.sessionReader != nil {
		return r.sessionReader(process)
	}
	sessionsFD, ok := r.openSessionDirectory(process.UID())
	if !ok {
		return model.SessionActivity{}
	}
	defer unix.Close(sessionsFD)
	return readClaudeSessionFile(sessionsFD, process)
}

// EnrichSnapshot attaches evidence to every process that matches the rule.
func (r *ClaudeDesktopSSHRule) EnrichSnapshot(snapshot *model.ProcessSnapshot) {
	if snapshot == nil {
		return
	}
	if r.sessionReader != nil {
		for index := range snapshot.Processes {
			process := &snapshot.Processes[index]
			if r.Matches(*process) {
				process.Session = r.sessionReader(*process)
				if process.Session.Status == model.SessionStatusIdle && !sessionTimestampWithinLifetime(*process, *snapshot) {
					process.Session = model.SessionActivity{}
				}
			}
		}
		return
	}
	firstMatch := -1
	for index := range snapshot.Processes {
		if r.Matches(snapshot.Processes[index]) {
			firstMatch = index
			break
		}
	}
	if firstMatch < 0 {
		return
	}
	directoryUID := snapshot.Processes[firstMatch].UID()
	sessionsFD, ok := r.openSessionDirectory(directoryUID)
	if !ok {
		for index := range snapshot.Processes {
			if r.Matches(snapshot.Processes[index]) {
				snapshot.Processes[index].Session = model.SessionActivity{}
			}
		}
		return
	}
	defer unix.Close(sessionsFD)
	for index := range snapshot.Processes {
		process := &snapshot.Processes[index]
		if !r.Matches(*process) {
			continue
		}
		process.Session = model.SessionActivity{}
		if process.UID() == directoryUID {
			process.Session = readClaudeSessionFile(sessionsFD, *process)
			if process.Session.Status == model.SessionStatusIdle && !sessionTimestampWithinLifetime(*process, *snapshot) {
				process.Session = model.SessionActivity{}
			}
		}
	}
}
