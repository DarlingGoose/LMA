package wscheduler

import (
	"context"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/scheduler"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// ConcurrencyLimits bounds parallel execution at run, actor/project, and server levels.
// Setting MaxPerRun=1 enforces deterministic serial execution.
type ConcurrencyLimits struct {
	MaxPerRun   int
	MaxPerActor int
	MaxServer   int
}

func (l ConcurrencyLimits) withDefaults() ConcurrencyLimits {
	if l.MaxPerRun <= 0 {
		l.MaxPerRun = 1 // safe serial fallback by default
	}
	if l.MaxPerActor <= 0 {
		l.MaxPerActor = 4
	}
	if l.MaxServer <= 0 {
		l.MaxServer = 16
	}
	return l
}

// CapacityPool enforces bounded per-connector inference capacity with FIFO/priority
// queueing, context cancellation, and reuse of internal/scheduler.QueuePolicy limits.
// It never holds a slot while waiting for approvals, dependencies, or another connector.
type CapacityPool struct {
	mu       sync.Mutex
	policies map[string]scheduler.QueuePolicy
	active   map[string]int
	waiters  map[string][]chan struct{}
	clock    workflow.Clock
}

// NewCapacityPool constructs a CapacityPool with per-connector QueuePolicies.
func NewCapacityPool(policies map[string]scheduler.QueuePolicy, clock workflow.Clock) *CapacityPool {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	cp := make(map[string]scheduler.QueuePolicy, len(policies))
	for k, v := range policies {
		cp[k] = v
	}
	return &CapacityPool{
		policies: cp,
		active:   make(map[string]int),
		waiters:  make(map[string][]chan struct{}),
		clock:    clock,
	}
}

// ActiveCount returns the current active leases for connectorID.
func (p *CapacityPool) ActiveCount(connectorID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active[connectorID]
}

// AcquireSlot waits until a slot is available on connectorID or ctx is canceled.
// Returns the lease handle and the observed queue wait duration.
func (p *CapacityPool) AcquireSlot(ctx context.Context, connectorID string) (workflow.ResourceAdmission, time.Duration, error) {
	started := p.clock.Now()
	if connectorID == "" {
		connectorID = "default"
	}

	for {
		p.mu.Lock()
		pol, ok := p.policies[connectorID]
		maxActive := 1
		maxQueued := 32
		if ok {
			if pol.MaxActive > 0 {
				maxActive = pol.MaxActive
			}
			if pol.MaxQueued >= 0 {
				maxQueued = pol.MaxQueued
			}
		}
		if p.active[connectorID] < maxActive {
			p.active[connectorID]++
			p.mu.Unlock()
			var once sync.Once
			rel := releaseFunc(func() {
				once.Do(func() { p.releaseSlot(connectorID) })
			})
			return rel, p.clock.Now().Sub(started), nil
		}
		if len(p.waiters[connectorID]) >= maxQueued {
			p.mu.Unlock()
			return nil, p.clock.Now().Sub(started), workflow.NewError(workflow.ErrCodeBudgetExhausted, "connector queue is full")
		}
		ch := make(chan struct{})
		p.waiters[connectorID] = append(p.waiters[connectorID], ch)
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			p.removeWaiter(connectorID, ch)
			return nil, p.clock.Now().Sub(started), ctx.Err()
		case <-ch:
			// Slot freed; loop to re-check capacity.
		}
	}
}

func (p *CapacityPool) releaseSlot(connectorID string) {
	p.mu.Lock()
	if p.active[connectorID] > 0 {
		p.active[connectorID]--
	}
	if len(p.waiters[connectorID]) > 0 {
		ch := p.waiters[connectorID][0]
		p.waiters[connectorID] = p.waiters[connectorID][1:]
		close(ch)
	}
	p.mu.Unlock()
}

func (p *CapacityPool) removeWaiter(connectorID string, target chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.waiters[connectorID]
	for i, ch := range list {
		if ch == target {
			p.waiters[connectorID] = append(list[:i], list[i+1:]...)
			break
		}
	}
}

// Acquire implements workflow.ResourceAdmitter using the task's target connector.
func (p *CapacityPool) Acquire(ctx context.Context, _ reliability.AuthContext, scope workflow.Scope, task workflow.TaskSpec) (workflow.ResourceAdmission, error) {
	connID := scope.StorageConnectorID
	if task.Model != nil && task.Model.PreferredModel != nil && task.Model.PreferredModel.ConnectorID != "" {
		connID = task.Model.PreferredModel.ConnectorID
	}
	adm, _, err := p.AcquireSlot(ctx, connID)
	return adm, err
}

type releaseFunc func()

func (f releaseFunc) Release() { f() }
