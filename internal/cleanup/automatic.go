// Package cleanup owns the staged, fail-closed automatic SIGTERM delivery
// workflow. It has no manual or SIGKILL command surface.
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"github.com/lc-tyabuta/ccd-curfew/internal/procfs"
	"github.com/lc-tyabuta/ccd-curfew/internal/rules"
	"golang.org/x/sys/unix"
)

const (
	RefusalDescendants            = "descendant_processes"
	RefusalEffectiveUIDChanged    = "effective_uid_changed"
	RefusalIdentityChanged        = "identity_changed"
	RefusalPIDFDUnavailable       = "pidfd_unavailable"
	RefusalPIDFDResourceExhausted = "pidfd_resource_exhausted"
	RefusalObservationUnknown     = "process_observation_incomplete"
	RefusalRevalidationFailed     = "process_revalidation_failed"
	RefusalDeliveryCancelled      = "signal_delivery_cancelled"
	RefusalSignalFailed           = "signal_failed"
	RefusalAutomaticDisabled      = "automatic_cleanup_disabled"
	RefusalAutomaticChanged       = "automatic_eligibility_changed"
	RefusalDeliveryIntent         = "delivery_intent_unavailable"
	RefusalLaunchMode             = "launch_mode_not_eligible"
	RefusalIdleBelowThreshold     = "idle_below_threshold"
	RefusalSwapRequiredZero       = "swap_required_zero"
	RefusalSwapRequiredUnknown    = "swap_required_unknown"
	RefusalSessionBusy            = "session_busy"
	RefusalSessionWaiting         = "session_waiting"
	RefusalSessionUnknown         = "session_status_unknown"
)

var ErrIntentCommitCancelled = errors.New("delivery intent commit cancelled")

type ProcessSource interface {
	Observe(uid int) (procfs.Observation, error)
	ReadProcess(pid int) (*model.ProcessInfo, error)
}

type Workflow struct {
	Source       ProcessSource
	UID          int
	Context      context.Context
	EffectiveUID func() int
	Output       func(format string, args ...any)
	Now          func() time.Time
	OpenPIDFD    func(pid int) (int, error)
	SendPIDFD    func(pidfd int, signal unix.Signal) error
	CloseFD      func(fd int) error
}

type AutomaticAuthorization struct {
	Targets        []model.ProcessIdentity
	DeliveryPolicy rules.AutomaticDeliveryPolicy
	Eligibility    func(model.ProcessInfo, model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason)
	CommitIntent   func(model.ProcessInfo) error
}

type SignalRefusal struct {
	Identity model.ProcessIdentity
	Reason   string
}

type SignalDelivery struct {
	Sent        []model.ProcessIdentity
	Exited      []model.ProcessIdentity
	Refused     []SignalRefusal
	CompletedAt time.Time
}

func NewWorkflow(source ProcessSource, output io.Writer) *Workflow {
	if output == nil {
		output = io.Discard
	}
	return &Workflow{
		Source: source, UID: os.Geteuid(), Context: context.Background(), EffectiveUID: os.Geteuid,
		Output: func(format string, args ...any) { _, _ = fmt.Fprintf(output, format+"\n", args...) },
		Now:    time.Now,
		OpenPIDFD: func(pid int) (int, error) {
			return unix.PidfdOpen(pid, 0)
		},
		SendPIDFD: func(pidfd int, signal unix.Signal) error {
			return unix.PidfdSendSignal(pidfd, signal, nil, 0)
		},
		CloseFD: unix.Close,
	}
}

type openedPIDFD struct {
	workflow *Workflow
	identity model.ProcessIdentity
	fd       int
	closed   bool
}

func (target *openedPIDFD) close() {
	if target.closed {
		return
	}
	target.closed = true
	if err := target.workflow.CloseFD(target.fd); err != nil {
		target.workflow.Output("PID %d: failed to close pidfd: %v", target.identity.PID, err)
	}
}

type validationResult struct {
	process     model.ProcessInfo
	snapshot    model.ProcessSnapshot
	disposition model.AutomationDisposition
	autoReason  model.AutomationReason
	reason      string
	exited      bool
}

func (w *Workflow) effectiveUID() int {
	if w.EffectiveUID == nil {
		return os.Geteuid()
	}
	return w.EffectiveUID()
}

func evaluateEligibility(
	process model.ProcessInfo,
	snapshot model.ProcessSnapshot,
	eligibility func(model.ProcessInfo, model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason),
) validationResult {
	disposition, reason := eligibility(process, snapshot)
	result := validationResult{
		process: process, snapshot: snapshot, disposition: disposition, autoReason: reason,
	}
	if disposition != model.AutomationCandidate {
		result.reason = string(reason)
		if result.reason == "" {
			result.reason = RefusalAutomaticChanged
		}
	}
	return result
}

func (w *Workflow) strictObservation(
	identity model.ProcessIdentity,
	policy rules.AutomaticDeliveryPolicy,
	eligibility func(model.ProcessInfo, model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason),
	checkEligibility bool,
) validationResult {
	observation, err := w.Source.Observe(w.UID)
	if err != nil {
		return validationResult{reason: RefusalObservationUnknown}
	}
	return w.validateObservation(observation, identity, policy, eligibility, checkEligibility)
}

func (w *Workflow) validateObservation(
	observation procfs.Observation,
	identity model.ProcessIdentity,
	policy rules.AutomaticDeliveryPolicy,
	eligibility func(model.ProcessInfo, model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason),
	checkEligibility bool,
) validationResult {
	if !observation.CompleteFor([]model.ProcessIdentity{identity}) {
		return validationResult{reason: RefusalObservationUnknown}
	}
	process, exists := observation.Snapshot.ByPID()[identity.PID]
	if !exists {
		current, readErr := w.Source.ReadProcess(identity.PID)
		switch {
		case errors.Is(readErr, fs.ErrNotExist), errors.Is(readErr, unix.ESRCH):
			return validationResult{exited: true}
		case readErr != nil:
			return validationResult{reason: RefusalRevalidationFailed}
		case current == nil || current.Identity != identity || current.UID() != w.UID:
			return validationResult{reason: RefusalIdentityChanged}
		default:
			return validationResult{reason: RefusalRevalidationFailed}
		}
	}
	if process.Identity != identity || process.UID() != w.UID {
		return validationResult{reason: RefusalIdentityChanged}
	}
	if w.UID != w.effectiveUID() {
		return validationResult{reason: RefusalEffectiveUIDChanged}
	}
	if len(observation.DescendantPIDs(identity.PID)) > 0 && policy.Descendants != rules.AllowDescendantsForAutomaticSIGTERM {
		return validationResult{reason: RefusalDescendants}
	}
	if checkEligibility {
		return evaluateEligibility(process, observation.Snapshot, eligibility)
	}
	return validationResult{process: process, snapshot: observation.Snapshot}
}

func (w *Workflow) immediateIdentity(
	validated model.ProcessInfo,
	snapshot model.ProcessSnapshot,
	eligibility func(model.ProcessInfo, model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason),
) validationResult {
	current, err := w.Source.ReadProcess(validated.PID())
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ESRCH):
		return validationResult{exited: true}
	case err != nil:
		return validationResult{reason: RefusalRevalidationFailed}
	case current == nil || current.Identity != validated.Identity || current.UID() != w.UID:
		return validationResult{reason: RefusalIdentityChanged}
	case w.UID != w.effectiveUID():
		return validationResult{reason: RefusalEffectiveUIDChanged}
	}
	return evaluateEligibility(*current, snapshot, eligibility)
}

func (delivery *SignalDelivery) refuse(identity model.ProcessIdentity, reason string) {
	delivery.Refused = append(delivery.Refused, SignalRefusal{Identity: identity, Reason: reason})
}

func (delivery *SignalDelivery) refuseRemaining(targets []model.ProcessIdentity, reason string) {
	done := make(map[model.ProcessIdentity]struct{}, len(delivery.Sent)+len(delivery.Exited)+len(delivery.Refused))
	for _, identity := range delivery.Sent {
		done[identity] = struct{}{}
	}
	for _, identity := range delivery.Exited {
		done[identity] = struct{}{}
	}
	for _, refusal := range delivery.Refused {
		done[refusal.Identity] = struct{}{}
	}
	for _, identity := range targets {
		if _, exists := done[identity]; !exists {
			delivery.refuse(identity, reason)
		}
	}
}

func (delivery *SignalDelivery) sort() {
	sort.Slice(delivery.Sent, func(i, j int) bool { return delivery.Sent[i].PID < delivery.Sent[j].PID })
	sort.Slice(delivery.Exited, func(i, j int) bool { return delivery.Exited[i].PID < delivery.Exited[j].PID })
	sort.Slice(delivery.Refused, func(i, j int) bool { return delivery.Refused[i].Identity.PID < delivery.Refused[j].Identity.PID })
}

// DeliverAutomaticSIGTERM is split into explicit safety stages: initial strict
// observation, immutable identity selection, pidfd open, first strict
// revalidation, durable intent commit, immediate strict revalidation, and the
// sole signal syscall/result path.
func (w *Workflow) DeliverAutomaticSIGTERM(authorization AutomaticAuthorization) (delivery SignalDelivery, err error) {
	defer func() {
		delivery.CompletedAt = w.Now()
		delivery.sort()
	}()
	if w.Source == nil || authorization.Eligibility == nil || authorization.CommitIntent == nil {
		return delivery, errors.New("automatic SIGTERM authorization is incomplete")
	}
	if authorization.DeliveryPolicy.Descendants != rules.RequireNoDescendants &&
		authorization.DeliveryPolicy.Descendants != rules.AllowDescendantsForAutomaticSIGTERM {
		return delivery, errors.New("automatic SIGTERM descendant policy is invalid")
	}
	ctx := w.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
		return delivery, err
	}

	// Stage 1 and 2: select only the frozen exact identities from one strict
	// batch observation. Newly matching identities are intentionally ignored.
	selected := make(map[model.ProcessIdentity]struct{}, len(authorization.Targets))
	initial, initialErr := w.Source.Observe(w.UID)
	for _, identity := range authorization.Targets {
		result := validationResult{reason: RefusalObservationUnknown}
		if initialErr == nil {
			result = w.validateObservation(initial, identity, authorization.DeliveryPolicy, authorization.Eligibility, true)
		}
		switch {
		case result.exited:
			delivery.Exited = append(delivery.Exited, identity)
		case result.reason != "":
			delivery.refuse(identity, result.reason)
		default:
			selected[identity] = struct{}{}
		}
		if err := ctx.Err(); err != nil {
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}
	}

	for _, identity := range authorization.Targets {
		_, ok := selected[identity]
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}

		// Stage 3: pidfd open.
		fd, openErr := w.OpenPIDFD(identity.PID)
		if openErr != nil {
			switch {
			case errors.Is(openErr, unix.ESRCH):
				delivery.Exited = append(delivery.Exited, identity)
			case errors.Is(openErr, unix.EMFILE), errors.Is(openErr, unix.ENFILE), errors.Is(openErr, unix.ENOMEM):
				delivery.refuse(identity, RefusalPIDFDResourceExhausted)
			default:
				delivery.refuse(identity, RefusalPIDFDUnavailable)
			}
			continue
		}
		opened := &openedPIDFD{workflow: w, identity: identity, fd: fd}
		if err := ctx.Err(); err != nil {
			opened.close()
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}

		// Stage 4: first strict revalidation after the pidfd is open.
		first := w.strictObservation(identity, authorization.DeliveryPolicy, authorization.Eligibility, true)
		switch {
		case first.exited:
			opened.close()
			delivery.Exited = append(delivery.Exited, identity)
			continue
		case first.reason != "":
			opened.close()
			delivery.refuse(identity, first.reason)
			continue
		}
		process := first.process
		if err := ctx.Err(); err != nil {
			opened.close()
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}

		// Stage 5: the daemon owner durably commits intent.
		if commitErr := authorization.CommitIntent(process); commitErr != nil {
			opened.close()
			if errors.Is(commitErr, ErrIntentCommitCancelled) {
				delivery.refuse(identity, RefusalDeliveryCancelled)
			} else {
				delivery.refuse(identity, RefusalDeliveryIntent)
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			opened.close()
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}

		// Stage 6: repeat the strict observation and exact identity read after
		// intent durability and immediately before the signal syscall.
		immediate := w.strictObservation(identity, authorization.DeliveryPolicy, authorization.Eligibility, false)
		switch {
		case immediate.exited:
			opened.close()
			delivery.Exited = append(delivery.Exited, identity)
			continue
		case immediate.reason != "":
			opened.close()
			delivery.refuse(identity, immediate.reason)
			continue
		}
		if err := ctx.Err(); err != nil {
			opened.close()
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}
		identityCheck := w.immediateIdentity(immediate.process, immediate.snapshot, authorization.Eligibility)
		switch {
		case identityCheck.exited:
			opened.close()
			delivery.Exited = append(delivery.Exited, identity)
			continue
		case identityCheck.reason != "":
			opened.close()
			delivery.refuse(identity, identityCheck.reason)
			continue
		}
		if err := ctx.Err(); err != nil {
			opened.close()
			delivery.refuseRemaining(authorization.Targets, RefusalDeliveryCancelled)
			return delivery, err
		}

		// Stage 7: the sole production pidfd signal invocation.
		sendErr := w.SendPIDFD(opened.fd, unix.SIGTERM)
		opened.close()
		switch {
		case sendErr == nil:
			delivery.Sent = append(delivery.Sent, identity)
		case errors.Is(sendErr, unix.ESRCH):
			delivery.Exited = append(delivery.Exited, identity)
		default:
			delivery.refuse(identity, RefusalSignalFailed)
		}
	}
	return delivery, nil
}
