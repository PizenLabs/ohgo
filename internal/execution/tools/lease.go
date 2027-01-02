package tools

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// LeaseKind classifies a runtime resource lease.
type LeaseKind string

// Lease kinds. Only ports are leased today: a listening port is the scarce
// resource two tasks contend for, and binding it to a job/task is what lets a
// runtime choose an ephemeral port instead of colliding with a stale server.
const (
	// LeaseKindPort is a loopback TCP port reserved for one job or service.
	LeaseKindPort LeaseKind = "port"
)

// ErrPortLeased means a fixed port is already held by a lease owned by another
// task. A shared fixed port cannot be observed safely by a second owner.
var ErrPortLeased = errors.New("tools: port is leased to another task")

// RuntimeLease is one held runtime resource.
//
// A lease is memory-only ownership, never authority: releasing it does not
// stop a process (the job table owns that), it only makes the port available
// to the next allocation. TaskID and JobID are attribution, so cleanup can stop
// exactly the resources a task owns.
type RuntimeLease struct {
	// ID is the stable handle inside this registry.
	ID string `json:"id"`
	// TaskID is the durable task that owns the lease; empty for an unattached
	// run whose cleanup happens at session shutdown.
	TaskID string `json:"taskId,omitempty"`
	// Kind classifies the resource.
	Kind LeaseKind `json:"kind"`
	// Port is the leased loopback port for LeaseKindPort.
	Port int `json:"port,omitempty"`
	// Fixed reports that the holder asked for this exact port. An ephemeral
	// lease has Fixed=false and can be chosen freshly on every spawn.
	Fixed bool `json:"fixed,omitempty"`
	// Purpose is a short human label, e.g. "verify service".
	Purpose string `json:"purpose,omitempty"`
	// JobID binds the lease to a background job so job cleanup releases it.
	JobID string `json:"jobId,omitempty"`
	// AcquiredAt bounds the lease age for diagnostics.
	AcquiredAt time.Time `json:"acquiredAt,omitempty"`
}

// RuntimeLeases is the per-session registry of leased runtime resources.
//
// It answers one question: is this port already owned by a live task, and
// which task/job owns it? It is deliberately separate from the process table:
// the process table owns termination, the lease table owns port reservation.
// Both are released together when a job finishes, a task ends, or the session
// closes so a reused port can never be mistaken for an owned server.
type RuntimeLeases struct {
	mu   sync.Mutex
	next int
	byID map[string]*RuntimeLease
	// order preserves acquisition order for deterministic snapshots.
	order []string
}

// NewRuntimeLeases returns an empty lease registry.
func NewRuntimeLeases() *RuntimeLeases {
	return &RuntimeLeases{byID: make(map[string]*RuntimeLease)}
}

// AllocatePort binds an ephemeral loopback port, releases the probe listener,
// and records it as a lease. The caller expands the returned port into the
// command or plan it is about to start.
//
// A port chosen this way is free at allocation time; no other task in this
// registry can hold it, and an unrelated host process that binds it between
// allocation and start is still caught by the ordinary readiness/duplicate
// checks.
func (l *RuntimeLeases) AllocatePort(taskID, purpose, jobID string) (RuntimeLease, error) {
	if l == nil {
		return RuntimeLease{}, errors.New("tools: no lease registry")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return RuntimeLease{}, fmt.Errorf("allocate loopback port: %w", err)
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	port := 0
	if ok {
		port = address.Port
	}
	_ = listener.Close()
	if port <= 0 {
		return RuntimeLease{}, errors.New("allocate loopback port: listener reported no port")
	}
	return l.record(taskID, purpose, jobID, port, false), nil
}

// ReservePort claims an explicit port for taskID. It is idempotent for the
// same task: a repeated plan reuses the existing lease instead of inventing a
// second owner. Another task's lease is refused before a process starts.
func (l *RuntimeLeases) ReservePort(taskID string, port int, purpose, jobID string) (RuntimeLease, error) {
	if l == nil {
		return RuntimeLease{}, errors.New("tools: no lease registry")
	}
	if port < 1 || port > 65535 {
		return RuntimeLease{}, fmt.Errorf("invalid port %d", port)
	}
	taskID = strings.TrimSpace(taskID)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range l.order {
		lease, ok := l.byID[id]
		if !ok || lease.Kind != LeaseKindPort || lease.Port != port {
			continue
		}
		if lease.TaskID != taskID {
			return RuntimeLease{}, fmt.Errorf("%w: port %d is held by task %q (%s); stop that job or use an ephemeral {port}",
				ErrPortLeased, port, lease.TaskID, lease.Purpose)
		}
		return *lease, nil
	}
	l.next++
	lease := &RuntimeLease{
		ID:         fmt.Sprintf("lease-%d", l.next),
		TaskID:     taskID,
		Kind:       LeaseKindPort,
		Port:       port,
		Fixed:      true,
		Purpose:    purpose,
		JobID:      jobID,
		AcquiredAt: time.Now().UTC(),
	}
	l.byID[lease.ID] = lease
	l.order = append(l.order, lease.ID)
	return *lease, nil
}

// record stores a new lease; the caller must hold l.mu when it is not
// AllocatePort. AllocatePort acquires the lock through this helper.
func (l *RuntimeLeases) record(taskID, purpose, jobID string, port int, fixed bool) RuntimeLease {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	lease := &RuntimeLease{
		ID:         fmt.Sprintf("lease-%d", l.next),
		TaskID:     strings.TrimSpace(taskID),
		Kind:       LeaseKindPort,
		Port:       port,
		Fixed:      fixed,
		Purpose:    purpose,
		JobID:      jobID,
		AcquiredAt: time.Now().UTC(),
	}
	l.byID[lease.ID] = lease
	l.order = append(l.order, lease.ID)
	return *lease
}

// AttachJob binds a lease to the background job that will hold it, so the job
// table can release the lease when the process finishes or is killed.
func (l *RuntimeLeases) AttachJob(leaseID, jobID string) {
	if l == nil || strings.TrimSpace(leaseID) == "" || strings.TrimSpace(jobID) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if lease, ok := l.byID[leaseID]; ok {
		lease.JobID = jobID
	}
}

// Release drops one lease. It reports whether the lease existed. It never
// terminates a process: the job table owns stopping, the lease owns the port.
func (l *RuntimeLeases) Release(leaseID string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.byID[leaseID]; !ok {
		return false
	}
	delete(l.byID, leaseID)
	l.compactLocked()
	return true
}

// ReleaseJob drops every lease attached to jobID.
func (l *RuntimeLeases) ReleaseJob(jobID string) int {
	if l == nil || strings.TrimSpace(jobID) == "" {
		return 0
	}
	return l.releaseMatching(func(lease *RuntimeLease) bool { return lease.JobID == jobID })
}

// ReleaseTask drops every lease owned by taskID. It is the task-lifecycle
// cleanup path, paired with stopping that task's background jobs.
func (l *RuntimeLeases) ReleaseTask(taskID string) int {
	if l == nil {
		return 0
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return 0
	}
	return l.releaseMatching(func(lease *RuntimeLease) bool { return lease.TaskID == taskID })
}

// ReleaseAll drops every lease. It is the session-shutdown path.
func (l *RuntimeLeases) ReleaseAll() int {
	if l == nil {
		return 0
	}
	return l.releaseMatching(func(*RuntimeLease) bool { return true })
}

// LeaseForPort reports the current lease holding port, if any.
func (l *RuntimeLeases) LeaseForPort(port int) (RuntimeLease, bool) {
	if l == nil || port <= 0 {
		return RuntimeLease{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range l.order {
		lease, ok := l.byID[id]
		if ok && lease.Kind == LeaseKindPort && lease.Port == port {
			return *lease, true
		}
	}
	return RuntimeLease{}, false
}

// Snapshot returns copies of every held lease in acquisition order.
func (l *RuntimeLeases) Snapshot() []RuntimeLease {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]RuntimeLease, 0, len(l.byID))
	for _, id := range l.order {
		if lease, ok := l.byID[id]; ok {
			out = append(out, *lease)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].AcquiredAt.Equal(out[j].AcquiredAt) {
			return out[i].AcquiredAt.Before(out[j].AcquiredAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// releaseMatching drops leases selected by match and returns how many were
// removed.
func (l *RuntimeLeases) releaseMatching(match func(*RuntimeLease) bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	removed := 0
	for _, id := range l.order {
		lease, ok := l.byID[id]
		if !ok || !match(lease) {
			continue
		}
		delete(l.byID, id)
		removed++
	}
	if removed > 0 {
		l.compactLocked()
	}
	return removed
}

// compactLocked drops deleted ids from the order slice. The caller holds mu.
func (l *RuntimeLeases) compactLocked() {
	kept := l.order[:0]
	for _, id := range l.order {
		if _, ok := l.byID[id]; ok {
			kept = append(kept, id)
		}
	}
	l.order = kept
}
