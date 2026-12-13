package procfs

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	clockpkg "github.com/lc-tyabuta/ccd-curfew/internal/clock"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"golang.org/x/sys/unix"
)

const (
	// Linux fixes USER_HZ at 100 for the procfs start-time ABI on every
	// architecture supported by this project.
	linuxClockTicks     = 100
	MaxSameUIDProcesses = 16384
)

type Reader struct {
	Root             string
	bootEpoch        time.Time
	Clock            clockpkg.Source
	maxProcesses     int
	openProcess      func(int, string) (int, error)
	readProcessFile  func(int, string) ([]byte, error)
	readProcessLink  func(int, string) (string, error)
	closeProcess     func(int) error
	afterProcessOpen func(int)
	// DetailedExecutable is set by the daemon's product rule. Unmatched
	// same-UID processes retain identity/topology but skip memory, fd, cwd,
	// cgroup, and I/O enrichment on resident scans.
	DetailedExecutable func(string) bool
}

// ProcessTopology is the safety-relevant portion of a same-UID process. It is
// collected independently of executable and memory information so a zombie or
// otherwise partially readable process cannot disappear from descendant
// checks.
type ProcessTopology struct {
	PID   int
	PPID  int
	UID   int
	State string
}

type ScanFailureStage string

const (
	ScanFailureOwner    ScanFailureStage = "owner"
	ScanFailureTopology ScanFailureStage = "topology"
	ScanFailureIdentity ScanFailureStage = "identity"
)

// ScanFailure records a PID whose safety-relevant state could not be fully
// observed. Err is retained for diagnostics but is never written to the event
// log by the cleanup workflow.
type ScanFailure struct {
	PID   int
	Stage ScanFailureStage
	Err   error
}

// Observation is a strict same-UID procfs observation for cleanup decisions.
// Snapshot contains processes with full identities, while Topology also
// contains processes whose optional/full identity data could not be read.
type Observation struct {
	Snapshot model.ProcessSnapshot
	Topology []ProcessTopology
	Failures []ScanFailure
}

func (o Observation) Complete() bool { return len(o.Failures) == 0 }

// TopologyFailureCount reports failures that prevent complete same-UID owner
// or PID/PPID topology observation. Executable identity failures are excluded:
// they keep an unreadable process out of matching without weakening topology.
func (o Observation) TopologyFailureCount() int {
	count := 0
	for _, failure := range o.Failures {
		if failure.Stage == ScanFailureOwner || failure.Stage == ScanFailureTopology {
			count++
		}
	}
	return count
}

// TopologyComplete reports whether same-UID ownership and PID/PPID topology
// were fully observed. Executable identity failures do not affect descendant
// checks because topology is collected before executable details.
func (o Observation) TopologyComplete() bool {
	return o.TopologyFailureCount() == 0
}

// CompleteFor reports whether topology and the identities of the supplied
// cleanup targets were fully observed. Identity failures for other same-UID
// processes do not make an exact target's state unknown.
func (o Observation) CompleteFor(targets []model.ProcessIdentity) bool {
	if !o.TopologyComplete() {
		return false
	}
	targetPIDs := make(map[int]struct{}, len(targets))
	for _, target := range targets {
		targetPIDs[target.PID] = struct{}{}
	}
	for _, failure := range o.Failures {
		if failure.Stage == ScanFailureIdentity {
			if _, target := targetPIDs[failure.PID]; target {
				return false
			}
		}
	}
	return true
}

// DescendantPIDs returns all observed descendants of targetPID. It deliberately
// uses the independently collected topology rather than full ProcessInfo rows.
func (o Observation) DescendantPIDs(targetPID int) []int {
	byParent := make(map[int][]int)
	for _, process := range o.Topology {
		byParent[process.PPID] = append(byParent[process.PPID], process.PID)
	}
	stack := append([]int(nil), byParent[targetPID]...)
	result := make([]int, 0, len(stack))
	seen := make(map[int]struct{})
	for len(stack) > 0 {
		last := len(stack) - 1
		pid := stack[last]
		stack = stack[:last]
		if _, exists := seen[pid]; exists {
			continue
		}
		seen[pid] = struct{}{}
		result = append(result, pid)
		stack = append(stack, byParent[pid]...)
	}
	sort.Ints(result)
	return result
}

func New(root string) *Reader {
	if root == "" {
		root = "/proc"
	}
	reader := &Reader{
		Root: root, Clock: clockpkg.Linux{},
		maxProcesses: MaxSameUIDProcesses,
	}
	reader.bootEpoch = reader.readBootTime()
	return reader
}

func (r *Reader) readBootTime() time.Time {
	file, err := os.Open(filepath.Join(r.Root, "stat"))
	if err == nil {
		defer file.Close()
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) == 2 && fields[0] == "btime" {
				seconds, parseErr := strconv.ParseInt(fields[1], 10, 64)
				if parseErr == nil {
					return time.Unix(seconds, 0)
				}
			}
		}
	}
	uptimeBytes, err := os.ReadFile(filepath.Join(r.Root, "uptime"))
	if err == nil {
		fields := strings.Fields(string(uptimeBytes))
		if len(fields) > 0 {
			seconds, parseErr := strconv.ParseFloat(fields[0], 64)
			if parseErr == nil {
				return time.Now().Add(-time.Duration(seconds * float64(time.Second)))
			}
		}
	}
	return time.Now()
}

func parseStat(contents string) (string, []string, error) {
	left := strings.Index(contents, "(")
	right := strings.LastIndex(contents, ")")
	if left < 0 || right <= left {
		return "", nil, errors.New("invalid proc stat")
	}
	command := contents[left+1 : right]
	fields := strings.Fields(contents[right+1:])
	if len(fields) < 22 {
		return "", nil, errors.New("incomplete proc stat")
	}
	return command, fields, nil
}

func parseIntField(fields []string, index int) (int64, error) {
	if index < 0 || index >= len(fields) {
		return 0, errors.New("field out of range")
	}
	return strconv.ParseInt(fields[index], 10, 64)
}

func parseKiB(contents []byte) map[string]int64 {
	result := map[string]int64{}
	scanner := bufio.NewScanner(bytes.NewReader(contents))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		if number, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			result[key] = number
		}
	}
	return result
}

type processUIDs [4]int

func parseUIDs(contents []byte) (processUIDs, error) {
	scanner := bufio.NewScanner(bytes.NewReader(contents))
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "Uid:") {
			fields := strings.Fields(scanner.Text())
			if len(fields) != 5 {
				break
			}
			var result processUIDs
			for index := range result {
				value, parseErr := strconv.ParseUint(fields[index+1], 10, 32)
				if parseErr != nil {
					return processUIDs{}, parseErr
				}
				result[index] = int(value)
			}
			return result, nil
		}
	}
	return processUIDs{}, errors.New("Uid must contain exactly four numeric fields")
}

func (u processUIDs) all(uid int) bool {
	return u[0] == uid && u[1] == uid && u[2] == uid && u[3] == uid
}

func (u processUIDs) any(uid int) bool {
	return u[0] == uid || u[1] == uid || u[2] == uid || u[3] == uid
}

func readLines(contents []byte) []string {
	lines := strings.Split(strings.TrimSpace(string(contents)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

type processCore struct {
	dirfd   int
	status  []byte
	pid     int
	uid     int
	command string
	fields  []string
	ppid    int
}

func (r *Reader) readProcessCore(dirfd, pid, uid int, status []byte) (processCore, error) {
	statBytes, err := r.readFileAt(dirfd, "stat")
	if err != nil {
		return processCore{}, err
	}
	command, fields, err := parseStat(string(statBytes))
	if err != nil {
		return processCore{}, err
	}
	ppid, err := parseIntField(fields, 1)
	if err != nil {
		return processCore{}, err
	}
	return processCore{
		dirfd: dirfd, status: status, pid: pid, uid: uid,
		command: command, fields: fields, ppid: int(ppid),
	}, nil
}

func (r *Reader) processBaseFromCore(core processCore) (*model.ProcessInfo, error) {
	fields := core.fields
	pgid, err := parseIntField(fields, 2)
	if err != nil {
		return nil, err
	}
	sid, err := parseIntField(fields, 3)
	if err != nil {
		return nil, err
	}
	tty, err := parseIntField(fields, 4)
	if err != nil {
		return nil, err
	}
	startTicks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return nil, err
	}
	startBoot, err := ticksToDuration(startTicks)
	if err != nil {
		return nil, fmt.Errorf("convert start ticks for pid %d: %w", core.pid, err)
	}
	rssPages, err := parseIntField(fields, 21)
	if err != nil {
		return nil, err
	}
	executable, err := r.readLinkAt(core.dirfd, "exe")
	if err != nil {
		return nil, fmt.Errorf("read executable for pid %d: %w", core.pid, err)
	}
	if executable == "" {
		return nil, fmt.Errorf("read executable for pid %d: empty target", core.pid)
	}
	process := &model.ProcessInfo{
		Identity: model.ProcessIdentity{PID: core.pid, UID: core.uid, StartTicks: startTicks, Executable: executable},
		PPID:     core.ppid, PGID: int(pgid), SID: int(sid), Command: core.command, State: fields[0], TTYNumber: tty,
		StartTime:   r.bootEpoch.Add(startBoot),
		StartBootNS: int64(startBoot),
		RSSKiB:      rssPages * int64(os.Getpagesize()) / 1024,
	}
	return process, nil
}

func ticksToDuration(ticks uint64) (time.Duration, error) {
	seconds := ticks / linuxClockTicks
	remainder := ticks % linuxClockTicks
	if seconds > uint64(math.MaxInt64/int64(time.Second)) {
		return 0, errors.New("process start time exceeds boot-relative duration range")
	}
	nanoseconds := seconds*uint64(time.Second) + remainder*uint64(time.Second)/linuxClockTicks
	if nanoseconds > math.MaxInt64 {
		return 0, errors.New("process start time exceeds boot-relative duration range")
	}
	return time.Duration(nanoseconds), nil
}

func (r *Reader) processFromCore(core processCore, resident bool) (*model.ProcessInfo, error) {
	process, err := r.processBaseFromCore(core)
	if err != nil {
		return nil, err
	}
	if r.DetailedExecutable != nil && !r.DetailedExecutable(process.Executable()) {
		return process, nil
	}
	if resident {
		return r.enrichResidentProcess(core, process), nil
	}
	return r.enrichProcess(core, process), nil
}

func statusMemory(contents []byte) (rssKiB, swapKiB int64, hasSwap bool) {
	scanner := bufio.NewScanner(bytes.NewReader(contents))
	for scanner.Scan() {
		line := scanner.Bytes()
		var destination *int64
		switch {
		case bytes.HasPrefix(line, []byte("VmRSS:")):
			destination = &rssKiB
		case bytes.HasPrefix(line, []byte("VmSwap:")):
			destination = &swapKiB
		default:
			continue
		}
		_, value, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			continue
		}
		fields := bytes.Fields(value)
		if len(fields) == 0 {
			continue
		}
		number, err := strconv.ParseInt(string(fields[0]), 10, 64)
		if err != nil || number < 0 {
			continue
		}
		*destination = number
		if bytes.HasPrefix(line, []byte("VmSwap:")) {
			hasSwap = true
		}
	}
	return rssKiB, swapKiB, hasSwap
}

// enrichResidentProcess collects current RSS and VmSwap from status for
// presentation and eligibility while skipping smaps_rollup, cgroup, and I/O
// reads. PSS is left unavailable because smaps_rollup walks every resident page.
func (r *Reader) enrichResidentProcess(core processCore, process *model.ProcessInfo) *model.ProcessInfo {
	rssKiB, swapKiB, hasSwap := statusMemory(core.status)
	if rssKiB == 0 {
		rssKiB = process.RSSKiB
	}
	return &model.ProcessInfo{
		Identity: process.Identity,
		PPID:     process.PPID, PGID: process.PGID, SID: process.SID, Command: process.Command, State: process.State, TTYNumber: process.TTYNumber,
		StartTime: process.StartTime, StartBootNS: process.StartBootNS,
		RSSKiB:  rssKiB,
		SwapKiB: swapKiB, HasSwap: hasSwap,
		WorkingDir:   r.optionalLink(core.dirfd, "cwd"),
		StdinTarget:  r.optionalLink(core.dirfd, "fd/0"),
		StdoutTarget: r.optionalLink(core.dirfd, "fd/1"),
	}
}

func (r *Reader) enrichProcess(core processCore, process *model.ProcessInfo) *model.ProcessInfo {
	rssKiB, swapKiB, hasSwap := statusMemory(core.status)
	if rssKiB == 0 {
		rssKiB = process.RSSKiB
	}
	rollup := parseKiB(r.optionalFile(core.dirfd, "smaps_rollup"))
	pssKiB, hasPSS := nonNegativeValue(rollup, "Pss")
	privateCleanKiB, privateDirtyKiB := rollup["Private_Clean"], rollup["Private_Dirty"]
	if rollupSwap, ok := nonNegativeValue(rollup, "Swap"); ok {
		swapKiB, hasSwap = rollupSwap, true
	}
	ioValues := parseKiB(r.optionalFile(core.dirfd, "io"))
	return &model.ProcessInfo{
		Identity: process.Identity,
		PPID:     process.PPID, PGID: process.PGID, SID: process.SID, Command: process.Command, State: process.State, TTYNumber: process.TTYNumber,
		StartTime: process.StartTime, StartBootNS: process.StartBootNS,
		RSSKiB: rssKiB, PSSKiB: pssKiB, HasPSS: hasPSS,
		PrivateCleanKiB: privateCleanKiB, PrivateDirtyKiB: privateDirtyKiB, SwapKiB: swapKiB, HasSwap: hasSwap,
		WorkingDir:   r.optionalLink(core.dirfd, "cwd"),
		StdinTarget:  r.optionalLink(core.dirfd, "fd/0"),
		StdoutTarget: r.optionalLink(core.dirfd, "fd/1"),
		CGroups:      readLines(r.optionalFile(core.dirfd, "cgroup")),
		IOReadChars:  uint64(ioValues["rchar"]), IOWriteChars: uint64(ioValues["wchar"]),
	}
}

func nonNegativeValue(values map[string]int64, key string) (int64, bool) {
	value, ok := values[key]
	if !ok || value < 0 {
		return 0, false
	}
	return value, true
}

func (r *Reader) openProcessAt(rootfd int, name string) (int, error) {
	if r.openProcess != nil {
		return r.openProcess(rootfd, name)
	}
	return unix.Openat(rootfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
}

func (r *Reader) closeProcessFD(fd int) {
	if r.closeProcess != nil {
		_ = r.closeProcess(fd)
		return
	}
	_ = unix.Close(fd)
}

func (r *Reader) readFileAt(dirfd int, name string) ([]byte, error) {
	if r.readProcessFile != nil {
		return r.readProcessFile(dirfd, name)
	}
	return readFileAt(dirfd, name)
}

func readFileAt(dirfd int, name string) ([]byte, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	return io.ReadAll(file)
}

func (r *Reader) readLinkAt(dirfd int, name string) (string, error) {
	if r.readProcessLink != nil {
		return r.readProcessLink(dirfd, name)
	}
	return readLinkAt(dirfd, name)
}

func readLinkAt(dirfd int, name string) (string, error) {
	for size := 256; size <= 64<<10; size *= 2 {
		buffer := make([]byte, size)
		count, err := unix.Readlinkat(dirfd, name, buffer)
		if err != nil {
			return "", err
		}
		if count < len(buffer) {
			return string(buffer[:count]), nil
		}
	}
	return "", errors.New("procfs link target exceeds 64 KiB")
}

func (r *Reader) optionalFile(dirfd int, name string) []byte {
	contents, _ := r.readFileAt(dirfd, name)
	return contents
}

func (r *Reader) optionalLink(dirfd int, name string) string {
	target, _ := r.readLinkAt(dirfd, name)
	return target
}

func isDisappearance(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ESRCH)
}

func (r *Reader) processVanishedAt(dirfd int, readErr error) bool {
	if !isDisappearance(readErr) {
		return false
	}
	_, statErr := r.readFileAt(dirfd, "stat")
	return isDisappearance(statErr)
}

type observedPID struct {
	sameUID  bool
	topology *ProcessTopology
	process  *model.ProcessInfo
	failure  *ScanFailure
}

func (r *Reader) observePID(rootfd, pid, uid int, resident bool) observedPID {
	dirfd, err := r.openProcessAt(rootfd, strconv.Itoa(pid))
	if err != nil {
		if isDisappearance(err) {
			return observedPID{}
		}
		return observedPID{failure: &ScanFailure{PID: pid, Stage: ScanFailureOwner, Err: err}}
	}
	defer r.closeProcessFD(dirfd)
	if r.afterProcessOpen != nil {
		r.afterProcessOpen(pid)
	}
	status, err := r.readFileAt(dirfd, "status")
	if err != nil {
		if isDisappearance(err) {
			return observedPID{}
		}
		return observedPID{failure: &ScanFailure{PID: pid, Stage: ScanFailureOwner, Err: err}}
	}
	owners, err := parseUIDs(status)
	if err != nil {
		return observedPID{failure: &ScanFailure{PID: pid, Stage: ScanFailureOwner, Err: err}}
	}
	if !owners.all(uid) {
		if owners.any(uid) {
			return observedPID{failure: &ScanFailure{PID: pid, Stage: ScanFailureOwner, Err: errors.New("mixed process credentials")}}
		}
		return observedPID{}
	}
	owner := uid
	result := observedPID{sameUID: true}
	core, err := r.readProcessCore(dirfd, pid, owner, status)
	if err != nil {
		if !isDisappearance(err) {
			result.failure = &ScanFailure{PID: pid, Stage: ScanFailureTopology, Err: err}
		}
		return result
	}
	topology := ProcessTopology{PID: pid, PPID: core.ppid, UID: owner, State: core.fields[0]}
	process, err := r.processBaseFromCore(core)
	if err != nil {
		if r.processVanishedAt(dirfd, err) {
			return result
		}
		result.topology = &topology
		if core.fields[0] == "Z" && isDisappearance(err) {
			return result
		}
		result.failure = &ScanFailure{PID: pid, Stage: ScanFailureIdentity, Err: err}
		return result
	}
	result.topology = &topology
	if r.DetailedExecutable == nil || r.DetailedExecutable(process.Executable()) {
		if resident {
			process = r.enrichResidentProcess(core, process)
		} else {
			process = r.enrichProcess(core, process)
		}
	}
	result.process = process
	return result
}

func (r *Reader) ReadProcess(pid int) (*model.ProcessInfo, error) {
	root, err := os.Open(r.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dirfd, err := r.openProcessAt(int(root.Fd()), strconv.Itoa(pid))
	if err != nil {
		return nil, err
	}
	defer r.closeProcessFD(dirfd)
	if r.afterProcessOpen != nil {
		r.afterProcessOpen(pid)
	}
	status, err := r.readFileAt(dirfd, "status")
	if err != nil {
		return nil, err
	}
	owners, err := parseUIDs(status)
	if err != nil {
		return nil, err
	}
	uid := owners[1]
	if !owners.all(uid) {
		return nil, errors.New("mixed process credentials")
	}
	core, err := r.readProcessCore(dirfd, pid, uid, status)
	if err != nil {
		return nil, err
	}
	return r.processFromCore(core, false)
}

// Observe performs a cleanup-grade scan. Entries that vanish normally while
// procfs is being traversed are ignored, but permission, I/O, parse, and
// identity-read failures are returned explicitly.
func (r *Reader) Observe(uid int) (Observation, error) {
	return r.observe(uid, false)
}

// ObserveResident keeps safety-relevant identity, topology, launch, RSS, and
// Swap evidence fresh without presentation-only smaps_rollup, cgroup, or I/O
// telemetry. Cleanup-grade observations retain the full collection path.
func (r *Reader) ObserveResident(uid int) (Observation, error) {
	return r.observe(uid, true)
}

func (r *Reader) observe(uid int, resident bool) (Observation, error) {
	root, err := os.Open(r.Root)
	if err != nil {
		return Observation{}, err
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return Observation{}, err
	}
	processes := make([]model.ProcessInfo, 0)
	topology := make([]ProcessTopology, 0)
	failures := make([]ScanFailure, 0)
	sameUIDProcesses := 0
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		result := r.observePID(int(root.Fd()), pid, uid, resident)
		if result.failure != nil {
			failures = append(failures, *result.failure)
		}
		if !result.sameUID {
			continue
		}
		sameUIDProcesses++
		if sameUIDProcesses > r.maxProcessLimit() {
			return Observation{}, fmt.Errorf("same-UID process bound exceeded: %d", sameUIDProcesses)
		}
		if result.topology != nil {
			topology = append(topology, *result.topology)
		}
		if result.process != nil {
			processes = append(processes, *result.process)
		}
	}
	sort.Slice(processes, func(i, j int) bool {
		if !processes[i].StartTime.Equal(processes[j].StartTime) {
			return processes[i].StartTime.Before(processes[j].StartTime)
		}
		return processes[i].PID() < processes[j].PID()
	})
	sort.Slice(topology, func(i, j int) bool { return topology[i].PID < topology[j].PID })
	sort.Slice(failures, func(i, j int) bool { return failures[i].PID < failures[j].PID })
	wallNow := time.Now()
	var bootNow time.Duration
	monotonicAvailable := false
	if r.Clock != nil {
		wallNow = r.Clock.WallNow()
		var clockErr error
		bootNow, clockErr = r.Clock.BootNow()
		monotonicAvailable = clockErr == nil && bootNow >= 0
	}
	return Observation{
		Snapshot: model.ProcessSnapshot{CapturedAt: wallNow, CapturedBootNS: int64(bootNow), MonotonicAvailable: monotonicAvailable, Processes: processes},
		Topology: topology,
		Failures: failures,
	}, nil
}

func (r *Reader) maxProcessLimit() int {
	if r.maxProcesses > 0 {
		return r.maxProcesses
	}
	return MaxSameUIDProcesses
}

// Scan remains the best-effort collector used for ordinary display. Cleanup
// safety decisions use Observe and inspect its explicit completeness result.
func (r *Reader) Scan(uid int) (model.ProcessSnapshot, error) {
	observation, err := r.Observe(uid)
	if err != nil {
		return model.ProcessSnapshot{}, err
	}
	return observation.Snapshot, nil
}
