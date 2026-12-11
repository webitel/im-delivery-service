package registry

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

// Interface guard
var _ Connector = (*connect)(nil)

type SystemMessageFilter func(systemType string) bool

// [CONNECTOR] THE INTERFACE FOR EXTERNAL LAYERS (REGISTRY/HUB)
// This allows mocking and decoupling from the concrete implementation
type Connector interface {
	GetID() uuid.UUID
	GetUserID() uuid.UUID
	Send(ev event.Eventer, timeout time.Duration) bool // Thread-safe send with backpressure handling
	Recv() <-chan event.Eventer
	SystemMessageAllowed(systemType string) bool
	// Terminate asks the owning transport to end the connection with reason (e.g.
	// model.StatusIdentityLinked). It only signals Terminated(): the connector is not
	// closed or recycled, the transport releases it on exit as on a normal disconnect.
	Terminate(reason string)
	// Terminated is closed by Terminate. Transports select on it next to Recv().
	Terminated() <-chan struct{}
	// TerminateReason is the reason given to Terminate; valid once Terminated() is closed.
	TerminateReason() string
	Close() // Terminate connection and release resources
}

// [METADATA] EXPORTED FOR TRANSPORT AND ANALYTICS LAYERS
type ConnectMetadata struct {
	Platform  string
	Version   string
	RemoteIP  string
	UserAgent string
}

// [CONNECT] CONCRETE IMPLEMENTATION (UNEXPORTED TO FORCE INTERFACE USAGE)
type connect struct {
	id              uuid.UUID
	userID          uuid.UUID
	metadata        ConnectMetadata
	createdAt       time.Time
	ctx             context.Context
	cancelFn        context.CancelFunc
	sendCh          chan event.Eventer
	closeOnce       sync.Once // [PROTECTION]
	lastActivityAt  int64     // [ATOMIC_FIELD]
	droppedCount    uint64    // [ATOMIC_FIELD]
	lostUpdates     atomic.Bool
	lostMu          sync.Mutex
	lostCursor      string // position before the first dropped change; guarded by lostMu
	systemMsgFilter SystemMessageFilter
	terminatedCh    chan struct{}
	terminateOnce   sync.Once
	terminateReason string // written before terminatedCh is closed
}

// catchUpKinds are the events GetUpdates can replay; losing one makes the client resync.
var catchUpKinds = map[event.EventKind]struct{}{
	event.MessageCreated:    {},
	event.ThreadCreated:     {},
	event.MemberAdded:       {},
	event.MemberLeft:        {},
	event.MessageEdited:     {},
	event.MessageDeleted:    {},
	event.MessageReaction:   {},
	event.ThreadTagsChanged: {},
}

// [POOL] SYNC.POOL FOR OBJECT REUSE (REDUCES GC PRESSURE)
var connectPool = sync.Pool{
	New: func() any {
		return &connect{}
	},
}

// [NEW_CONNECTOR] FACTORY FUNCTION USING POOLING
func NewConnector(ctx context.Context, userID uuid.UUID, bufferSize int, filter SystemMessageFilter) Connector {
	c := connectPool.Get().(*connect)

	// [INITIALIZATION]
	// Delegate state setup to the reset method to ensure a clean slate.
	c.reset(ctx, userID, bufferSize, filter)

	return c
}

// reset re-initializes the connector's internal state using a struct literal.
// This is the cleanest way to wipe 'stale' data from pooled objects and reset the sync.Once guard.
func (c *connect) reset(ctx context.Context, userID uuid.UUID, bufferSize int, filter SystemMessageFilter) {
	childCtx, cancel := context.WithCancel(ctx)

	// [BLANK_SLATE_ASSIGNMENT]
	// By reassigning the pointer's value to a new literal, we ensure all fields,
	// including metadata and counters, are reset to their zero-values or defaults.
	*c = connect{
		id:              uuid.New(),
		userID:          userID,
		createdAt:       time.Now(),
		ctx:             childCtx,
		cancelFn:        cancel,
		sendCh:          make(chan event.Eventer, bufferSize),
		lastActivityAt:  time.Now().UnixNano(),
		systemMsgFilter: filter,
		terminatedCh:    make(chan struct{}),
	}
}

// --- IMPLEMENTATION OF CONNECTOR INTERFACE ---

func (c *connect) GetID() uuid.UUID     { return c.id }
func (c *connect) GetUserID() uuid.UUID { return c.userID }

func (c *connect) SystemMessageAllowed(systemType string) bool {
	if c.systemMsgFilter == nil {
		return true // no policy resolved for this connection -- fail open
	}

	return c.systemMsgFilter(systemType)
}

// Send attempts to push an event into the channel.
// If the channel is full, it tries to evict lower priority events to make room.
func (c *connect) Send(ev event.Eventer, timeout time.Duration) bool {
	if c.lostUpdates.Load() {
		c.sendResync()
	}

	// [FAST_PATH] Non-blocking enqueue. This covers the overwhelming majority of
	// deliveries — whenever the consumer keeps up there is free buffer space — and
	// it allocates nothing. The previous implementation built a context.WithTimeout
	// (timer + cancel closure) on EVERY event to EVERY session, which was the single
	// largest source of allocations on the hot delivery path.
	select {
	case <-c.ctx.Done():
		return false
	case c.sendCh <- ev:
		return true
	default:
	}

	// [SLOW_PATH] Buffer is saturated. Wait up to 'timeout' for space, using a
	// pooled timer instead of a fresh context so the wait stays allocation-free.
	t := acquireTimer(timeout)
	defer releaseTimer(t)

	select {
	// 1. [LIFECYCLE_GATE] Abort if the underlying transport is already dead.
	case <-c.ctx.Done():
		return false

	// 2. [PRIMARY_DELIVERY] Space freed up within the delivery window.
	case c.sendCh <- ev:
		return true

	// 3. [BACKPRESSURE_THRESHOLD] Buffer stayed saturated for the whole window:
	// a persistent slow consumer or network congestion. Shed via priority logic.
	case <-t.C:
		return c.handleBackpressure(ev, timeout)
	}
}

// [TIMER_POOL] Reusable timers for the Send slow path. Pooling avoids the
// per-call allocation that time.NewTimer / context.WithTimeout would incur
// under sustained backpressure.
var timerPool = sync.Pool{
	New: func() any {
		t := time.NewTimer(time.Hour)
		t.Stop()
		return t
	},
}

func acquireTimer(d time.Duration) *time.Timer {
	t := timerPool.Get().(*time.Timer)
	t.Reset(d)
	return t
}

func releaseTimer(t *time.Timer) {
	// Stop and drain so a fired-but-unread tick never leaks into the next user.
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	timerPool.Put(t)
}

// replayable reports whether GetUpdates can bring the event back: every journaled change,
// including delivered/read/failed statuses.
func replayable(ev event.Eventer) bool {
	if _, ok := ev.GetPayload().(*model.MessageStatusUpdate); ok {
		return true
	}

	_, ok := catchUpKinds[ev.GetKind()]

	return ok
}

// markLost remembers that a replayable event never reached the client, keeping the cursor
// of the first loss so the resync replays from before it.
func (c *connect) markLost(ev event.Eventer) {
	if !replayable(ev) {
		return
	}

	c.lostMu.Lock()
	defer c.lostMu.Unlock()

	if !c.lostUpdates.Load() {
		c.lostCursor = model.UpdatesCursorOf(ev.GetPayload())
		c.lostUpdates.Store(true)
	}
}

// sendResync queues the resync hint ahead of the next event once the buffer has room.
func (c *connect) sendResync() {
	c.lostMu.Lock()
	defer c.lostMu.Unlock()

	if !c.lostUpdates.Load() {
		return
	}

	resync := event.NewSystemEvent(c.userID, event.Resync, &model.ResyncPayload{Cursor: c.lostCursor},
		event.WithPriority[*model.ResyncPayload](event.PriorityHigh))

	select {
	case <-c.ctx.Done():
	case c.sendCh <- resync:
		c.lostUpdates.Store(false)
		c.lostCursor = ""
	default:
	}
}

// handleBackpressure manages full buffers by dropping low-priority events.
func (c *connect) handleBackpressure(ev event.Eventer, timeout time.Duration) bool {
	// If the incoming event is low priority, drop it immediately to save buffer for high priority
	if ev.GetPriority() <= event.PriorityLow {
		atomic.AddUint64(&c.droppedCount, 1)
		c.markLost(ev)

		return false
	}

	// Try to evict one existing low-priority event from the channel to make room
	// This is a simplified LIFO eviction for high-priority messages
	select {
	case oldEv := <-c.sendCh:
		if oldEv.GetPriority() < ev.GetPriority() {
			// Successfully replaced lower priority event with a higher one
			c.markLost(oldEv)
			c.sendCh <- ev

			return true
		}
		// If the existing event was also high priority, put it back (best effort)
		select {
		case c.sendCh <- oldEv:
		default:
			// If we can't even put it back, it's lost
			c.markLost(oldEv)
		}
	case <-time.After(timeout):
		// Hard timeout reached
	}

	atomic.AddUint64(&c.droppedCount, 1)
	c.markLost(ev)

	return false
}

func (c *connect) Recv() <-chan event.Eventer { return c.sendCh }

// Terminate signals the transport to end this connection. Idempotent. It deliberately
// does not call Close: Close recycles the connector into connectPool while the
// transport may still be reading it.
func (c *connect) Terminate(reason string) {
	c.terminateOnce.Do(func() {
		c.terminateReason = reason
		close(c.terminatedCh)
	})
}

func (c *connect) Terminated() <-chan struct{} { return c.terminatedCh }

func (c *connect) TerminateReason() string { return c.terminateReason }

// Close terminates the session, triggers cleanup, and recycles the object.
func (c *connect) Close() {
	// [IDEMPOTENCY_SHIELD]
	// Ensures the teardown logic runs exactly once. This prevents "panic: close of closed channel"
	// and double-entry corruption of the sync.Pool when called concurrently
	// by the Hub (shutdown), Cell (eviction), or gRPC handler (defer).
	c.closeOnce.Do(func() {
		// 1. [SIGNAL_ABORT] Immediately cancel the context to stop any pending Send operations.
		c.cancelFn()

		// 2. [UPSTREAM_NOTIFY] Closing the channel signals the gRPC stream handler (via !ok)
		// to send a final 'Disconnected' event and exit the loop gracefully.
		if c.sendCh != nil {
			close(c.sendCh)
		}

		// 3. [MEMORY_SANITIZATION]
		// Zero out references to prevent memory leaks while the object is idle in the pool.
		// This ensures the next user of this pooled object starts with a clean slate.
		c.sendCh = nil
		c.metadata = ConnectMetadata{}
		c.systemMsgFilter = nil

		// 4. [RESOURCE_RECYCLING] Return the sanitized structure to reduce GC allocation pressure.
		connectPool.Put(c)
	})
}
