package displaycore

import (
	"container/heap"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

const expiringWindow = 60 * time.Second

type registryEntry struct {
	id                   string
	name                 string
	lowercasedName       string
	size                 PixelSize
	conn                 DisplayConnection
	createdAt            time.Time
	backendKind          BackendKind
	expiresAt            *time.Time
	expirationGeneration uint64
	cbMu                 sync.Mutex // guards SetOnStateChange vs removed without holding DisplayRegistry.mu
	removed              bool
}

func (e *registryEntry) makeSession(now time.Time) DisplaySession {
	bounds := e.conn.Bounds()
	var boundsCopy *DisplayRect
	if bounds != nil {
		b := *bounds
		boundsCopy = &b
	}
	visible := e.conn.VisibleBounds()
	var visibleCopy *DisplayRect
	if visible != nil {
		v := *visible
		visibleCopy = &v
	}
	var state DisplayState
	if boundsCopy == nil {
		state = StateOffline
	} else if e.expiresAt != nil && e.expiresAt.Sub(now) <= expiringWindow {
		state = StateExpiring
	} else {
		state = StateOnline
	}
	var expCopy *time.Time
	if e.expiresAt != nil {
		t := *e.expiresAt
		expCopy = &t
	}
	sf := e.conn.ScaleFactor()
	createdCopy := e.createdAt
	return DisplaySession{
		ID:            e.id,
		Name:          e.name,
		DisplayID:     e.conn.DisplayID(),
		Size:          e.size,
		Bounds:        boundsCopy,
		VisibleBounds: visibleCopy,
		ExpiresAt:     expCopy,
		State:         state,
		ScaleFactor:   &sf,
		CreatedAt:     &createdCopy,
		Backend:       e.backendKind,
	}
}

type expirationNode struct {
	deadline   time.Time
	id         string
	generation uint64
}

type expirationMinHeap []expirationNode

func (h expirationMinHeap) Len() int           { return len(h) }
func (h expirationMinHeap) Less(i, j int) bool { return h[i].deadline.Before(h[j].deadline) }
func (h expirationMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *expirationMinHeap) Push(x any)        { *h = append(*h, x.(expirationNode)) }
func (h *expirationMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type subscriber struct {
	ch     chan DisplayEvent
	closed bool
}

// DisplayRegistry manages virtual display sessions, TTL leases, default naming,
// capacity enforcement, geometry snapshot caching, and pub/sub notifications.
// All exported methods are safe for concurrent use.
type DisplayRegistry struct {
	backend  DisplayBackend
	clock    Clock
	capacity int

	mu                        sync.Mutex
	entries                   []*registryEntry
	idToIndex                 map[string]int
	nameToID                  map[string]string
	pendingNames              map[string]struct{}
	expHeap                   expirationMinHeap
	hasEarliestDeadline       bool
	earliestDeadline          time.Time
	hasNextExpiringTransition bool
	nextExpiringTransitionAt  time.Time
	generationCounter         uint64
	cachedSnapshot            []DisplaySession
	snapshotDirty             bool
	uncachedConnectionCount   int
	revision                  uint64
	subscribers               map[uint64]*subscriber
	nextSubID                 uint64
}

// NewDisplayRegistry creates a DisplayRegistry backed by backend and clock.
func NewDisplayRegistry(backend DisplayBackend, clock Clock, capacity int) *DisplayRegistry {
	if clock == nil {
		clock = SystemClock{}
	}
	if capacity <= 0 {
		capacity = MaximumDisplays
	}
	return &DisplayRegistry{
		backend:       backend,
		clock:         clock,
		capacity:      capacity,
		idToIndex:     make(map[string]int, capacity),
		nameToID:      make(map[string]string, capacity),
		pendingNames:  make(map[string]struct{}, capacity),
		snapshotDirty: true,
		subscribers:   make(map[uint64]*subscriber),
	}
}

// Capacity returns the maximum simultaneous displays allowed by this registry.
func (r *DisplayRegistry) Capacity() int {
	return r.capacity
}

// Revision returns the monotonic state revision counter.
func (r *DisplayRegistry) Revision() uint64 {
	r.mu.Lock()
	rev := r.revision
	r.mu.Unlock()
	return rev
}

// Count returns the number of active display sessions (excluding pending creations).
func (r *DisplayRegistry) Count() int {
	r.mu.Lock()
	n := len(r.entries)
	r.mu.Unlock()
	return n
}

// CountWithRevision returns the active session count and state revision atomically.
func (r *DisplayRegistry) CountWithRevision() (int, uint64) {
	r.mu.Lock()
	n, rev := len(r.entries), r.revision
	r.mu.Unlock()
	return n, rev
}

// IsEmpty reports whether there are no active sessions and no in-flight creations.
func (r *DisplayRegistry) IsEmpty() bool {
	r.mu.Lock()
	empty := len(r.entries) == 0 && len(r.pendingNames) == 0
	r.mu.Unlock()
	return empty
}

// NextExpiration returns the earliest active lease deadline, or nil if none.
func (r *DisplayRegistry) NextExpiration() *time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.hasEarliestDeadline {
		return nil
	}
	t := r.earliestDeadline
	return &t
}

// Subscribe returns a channel receiving an immediate EventSnapshot followed by live events,
// and an unsubscribe function that closes and removes the subscription cleanly.
func (r *DisplayRegistry) Subscribe() (<-chan DisplayEvent, func()) {
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	snapshot := r.freshSnapshotLocked(now)
	rev := r.revision
	r.nextSubID++
	subID := r.nextSubID
	sub := &subscriber{ch: make(chan DisplayEvent, 64)}
	r.subscribers[subID] = sub
	// Deliver initial snapshot directly into the buffered channel while locked so no event is missed/reordered.
	sub.ch <- DisplayEvent{
		Revision: rev,
		Kind:     EventSnapshot,
		Sessions: snapshot,
	}
	r.mu.Unlock()
	r.disconnectAll(expired)

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			r.mu.Lock()
			if s, ok := r.subscribers[subID]; ok {
				delete(r.subscribers, subID)
				if !s.closed {
					s.closed = true
					close(s.ch)
				}
			}
			r.mu.Unlock()
		})
	}
	return sub.ch, cancel
}

// ListWithRevision returns a copy of all active sessions and the state revision atomically.
func (r *DisplayRegistry) ListWithRevision() ([]DisplaySession, uint64) {
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	sessions := cloneSessions(r.freshSnapshotLocked(now))
	rev := r.revision
	r.mu.Unlock()
	r.disconnectAll(expired)
	return sessions, rev
}

// List returns a copy of all active sessions in insertion order.
func (r *DisplayRegistry) List() []DisplaySession {
	sessions, _ := r.ListWithRevision()
	return sessions
}

// Create validates arguments, reserves the display name, calls backend.Connect without holding
// the registry lock, and registers the live session.
func (r *DisplayRegistry) Create(ctx context.Context, inputName *string, size PixelSize, ttl *int, hiDPI bool) (DisplaySession, error) {
	if err := size.Validate(); err != nil {
		return DisplaySession{}, NewFailure(CodeInvalidInput, err.Error())
	}
	if err := validateTTL(ttl); err != nil {
		return DisplaySession{}, err
	}

	r.mu.Lock()
	expiredEvents := r.expireIfNeededCollectLocked(r.clock.Now())
	if len(r.entries)+len(r.pendingNames) >= r.capacity {
		r.mu.Unlock()
		r.disconnectAll(expiredEvents)
		return DisplaySession{}, NewFailureWithOptions(
			CodeCapacity,
			fmt.Sprintf("Close a display before creating another (limit: %d).", r.capacity),
			"Close an unused display first.",
			false,
		)
	}

	var name string
	if inputName != nil {
		validated, err := validateDisplayName(*inputName)
		if err != nil {
			r.mu.Unlock()
			r.disconnectAll(expiredEvents)
			return DisplaySession{}, err
		}
		name = validated
	} else {
		name = r.nextDefaultNameLocked()
	}

	key := strings.ToLower(name)
	if _, exists := r.nameToID[key]; exists {
		r.mu.Unlock()
		r.disconnectAll(expiredEvents)
		return DisplaySession{}, NewFailure(CodeNameInUse, fmt.Sprintf("A display named “%s” already exists.", name))
	}
	if _, pending := r.pendingNames[key]; pending {
		r.mu.Unlock()
		r.disconnectAll(expiredEvents)
		return DisplaySession{}, NewFailure(CodeNameInUse, fmt.Sprintf("A display named “%s” already exists.", name))
	}
	r.pendingNames[key] = struct{}{}
	r.mu.Unlock()
	r.disconnectAll(expiredEvents)

	conn, err := r.backend.Connect(ctx, name, size, hiDPI)
	if err != nil {
		r.mu.Lock()
		delete(r.pendingNames, key)
		r.mu.Unlock()
		return DisplaySession{}, err
	}
	if ctx.Err() != nil {
		conn.Disconnect()
		r.mu.Lock()
		delete(r.pendingNames, key)
		r.mu.Unlock()
		return DisplaySession{}, NewFailure(CodeCancelled, "The request was cancelled.")
	}

	id := NewUUID()
	r.mu.Lock()
	delete(r.pendingNames, key)
	rawNow := r.clock.Now()
	createdAt := time.Unix(rawNow.Unix(), 0).UTC()
	var expiresAt *time.Time
	if ttl != nil {
		t := rawNow.Add(time.Duration(*ttl) * time.Second).UTC()
		expiresAt = &t
	}
	r.generationCounter++
	gen := r.generationCounter

	entry := &registryEntry{
		id:                   id,
		name:                 name,
		lowercasedName:       key,
		size:                 size,
		conn:                 conn,
		createdAt:            createdAt,
		backendKind:          r.backend.Kind(),
		expiresAt:            expiresAt,
		expirationGeneration: gen,
	}

	idx := len(r.entries)
	r.entries = append(r.entries, entry)
	r.idToIndex[id] = idx
	r.nameToID[key] = id
	if !conn.CachesGeometry() {
		r.uncachedConnectionCount++
	}
	if expiresAt != nil {
		heap.Push(&r.expHeap, expirationNode{deadline: *expiresAt, id: id, generation: gen})
		r.refreshEarliestDeadlineLocked()
	}
	session := entry.makeSession(createdAt)
	r.markDirtyAndEmitLocked(EventCreated, id, rawNow)
	r.mu.Unlock()

	entry.cbMu.Lock()
	if !entry.removed {
		conn.SetOnStateChange(func(bool) {
			r.handleConnectionStateChange(id)
		})
	}
	entry.cbMu.Unlock()
	return session, nil
}

// Session returns a snapshot of the session with id, or CodeNotFound.
func (r *DisplayRegistry) Session(id string) (DisplaySession, error) {
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	var (
		session DisplaySession
		found   bool
	)
	if r.isSnapshotFreshLocked(now) {
		if idx, ok := r.idToIndex[id]; ok && idx < len(r.cachedSnapshot) {
			session = cloneSession(r.cachedSnapshot[idx])
			found = true
		}
	} else if idx, ok := r.idToIndex[id]; ok {
		session = r.entries[idx].makeSession(now)
		found = true
	}
	r.mu.Unlock()
	r.disconnectAll(expired)
	if !found {
		return DisplaySession{}, NewFailure(CodeNotFound, "This display session has ended.")
	}
	return session, nil
}

// Renew updates the lease TTL of an active session (nil makes it persistent).
func (r *DisplayRegistry) Renew(id string, ttl *int) (DisplaySession, error) {
	if err := validateTTL(ttl); err != nil {
		return DisplaySession{}, err
	}
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	idx, ok := r.idToIndex[id]
	if !ok {
		r.mu.Unlock()
		r.disconnectAll(expired)
		return DisplaySession{}, NewFailure(CodeNotFound, "This display session has ended.")
	}
	var newExpiry *time.Time
	if ttl != nil {
		t := now.Add(time.Duration(*ttl) * time.Second).UTC()
		newExpiry = &t
	}
	r.generationCounter++
	gen := r.generationCounter
	r.entries[idx].expiresAt = newExpiry
	r.entries[idx].expirationGeneration = gen
	if newExpiry != nil {
		heap.Push(&r.expHeap, expirationNode{deadline: *newExpiry, id: id, generation: gen})
	}
	r.refreshEarliestDeadlineLocked()
	session := r.entries[idx].makeSession(now)
	r.markDirtyAndEmitLocked(EventUpdated, id, now)
	r.mu.Unlock()
	r.disconnectAll(expired)
	return session, nil
}

// Close removes and disconnects a single active session.
func (r *DisplayRegistry) Close(id string) (DisplaySession, error) {
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	idx, ok := r.idToIndex[id]
	if !ok {
		r.mu.Unlock()
		r.disconnectAll(expired)
		return DisplaySession{}, NewFailure(CodeNotFound, "This display session has ended.")
	}
	removed := r.removeEntryLocked(idx)
	r.refreshEarliestDeadlineLocked()
	session := removed.makeSession(now)
	r.markDirtyAndEmitLocked(EventRemoved, id, now)
	r.mu.Unlock()

	r.disconnectAll(expired)
	disconnectEntry(removed)
	return session, nil
}

// CloseAll removes and disconnects all active sessions.
func (r *DisplayRegistry) CloseAll() []DisplaySession {
	r.mu.Lock()
	now := r.clock.Now()
	expired := r.expireIfNeededCollectLocked(now)
	if len(r.entries) == 0 {
		r.mu.Unlock()
		r.disconnectAll(expired)
		return nil
	}
	closed := make([]DisplaySession, len(r.entries))
	toDisconnect := make([]*registryEntry, len(r.entries))
	copy(toDisconnect, r.entries)
	for i, e := range r.entries {
		closed[i] = e.makeSession(now)
	}
	r.entries = nil
	r.idToIndex = make(map[string]int, r.capacity)
	r.nameToID = make(map[string]string, r.capacity)
	r.expHeap = nil
	r.hasEarliestDeadline = false
	r.earliestDeadline = time.Time{}
	r.hasNextExpiringTransition = false
	r.nextExpiringTransitionAt = time.Time{}
	r.uncachedConnectionCount = 0
	r.markDirtyAndEmitLocked(EventRemoved, "", now)
	r.mu.Unlock()

	r.disconnectAll(expired)
	r.disconnectAll(toDisconnect)
	return closed
}

// Expire evicts all sessions whose lease deadline has passed.
func (r *DisplayRegistry) Expire() []DisplaySession {
	r.mu.Lock()
	expiredEntries, expiredSessions := r.expireLocked(r.clock.Now())
	r.mu.Unlock()
	r.disconnectAll(expiredEntries)
	return expiredSessions
}

// InvalidateTopology invalidates cached geometry on all active connections and emits EventUpdated.
func (r *DisplayRegistry) InvalidateTopology() {
	r.mu.Lock()
	if len(r.entries) == 0 {
		r.mu.Unlock()
		return
	}
	conns := make([]DisplayConnection, len(r.entries))
	for i, e := range r.entries {
		conns[i] = e.conn
	}
	r.mu.Unlock()

	for _, c := range conns {
		c.InvalidateGeometry()
	}

	r.mu.Lock()
	if len(r.entries) > 0 {
		r.markDirtyAndEmitLocked(EventUpdated, "", r.clock.Now())
	}
	r.mu.Unlock()
}

// NotifyStopping emits EventStopping and closes all subscriber channels.
func (r *DisplayRegistry) NotifyStopping() {
	r.mu.Lock()
	r.revision++
	sessions := r.freshSnapshotLocked(r.clock.Now())
	ev := DisplayEvent{
		Revision: r.revision,
		Kind:     EventStopping,
		Sessions: sessions,
	}
	for id, sub := range r.subscribers {
		if !sub.closed {
			select {
			case sub.ch <- ev:
			default:
				// Evict oldest buffered event so EventStopping is never silently dropped.
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- ev:
				default:
				}
			}
			sub.closed = true
			close(sub.ch)
		}
		delete(r.subscribers, id)
	}
	r.mu.Unlock()
}

// --- Internal helpers ---

func (r *DisplayRegistry) handleConnectionStateChange(id string) {
	r.mu.Lock()
	idx, ok := r.idToIndex[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	conn := r.entries[idx].conn
	r.mu.Unlock()

	conn.InvalidateGeometry()

	r.mu.Lock()
	if idx, ok := r.idToIndex[id]; ok && r.entries[idx].conn == conn {
		r.markDirtyAndEmitLocked(EventUpdated, id, r.clock.Now())
	}
	r.mu.Unlock()
}

func (r *DisplayRegistry) expireIfNeededCollectLocked(now time.Time) []*registryEntry {
	if !r.hasEarliestDeadline || now.Before(r.earliestDeadline) {
		return nil
	}
	expired, _ := r.expireLocked(now)
	return expired
}

func (r *DisplayRegistry) expireLocked(now time.Time) ([]*registryEntry, []DisplaySession) {
	if len(r.expHeap) == 0 {
		return nil, nil
	}
	var expiredEntries []*registryEntry
	var expiredSessions []DisplaySession

	for len(r.expHeap) > 0 {
		head := r.expHeap[0]
		idx, ok := r.idToIndex[head.id]
		if !ok || r.entries[idx].expirationGeneration != head.generation {
			heap.Pop(&r.expHeap)
			continue
		}
		if head.deadline.After(now) {
			break
		}
		heap.Pop(&r.expHeap)
		removed := r.removeEntryLocked(idx)
		expiredEntries = append(expiredEntries, removed)
		expiredSessions = append(expiredSessions, removed.makeSession(now))
	}

	r.refreshEarliestDeadlineLocked()
	if len(expiredSessions) > 0 {
		affected := ""
		if len(expiredSessions) == 1 {
			affected = expiredSessions[0].ID
		}
		r.markDirtyAndEmitLocked(EventExpired, affected, now)
	}
	return expiredEntries, expiredSessions
}

func disconnectEntry(e *registryEntry) {
	e.cbMu.Lock()
	e.removed = true
	e.conn.SetOnStateChange(nil)
	e.cbMu.Unlock()
	e.conn.Disconnect()
}

func (r *DisplayRegistry) disconnectAll(entries []*registryEntry) {
	for _, e := range entries {
		disconnectEntry(e)
	}
}

func (r *DisplayRegistry) refreshEarliestDeadlineLocked() {
	for len(r.expHeap) > 0 {
		head := r.expHeap[0]
		idx, ok := r.idToIndex[head.id]
		if ok && r.entries[idx].expirationGeneration == head.generation && r.entries[idx].expiresAt != nil {
			r.hasEarliestDeadline = true
			r.earliestDeadline = head.deadline
			return
		}
		heap.Pop(&r.expHeap)
	}
	r.hasEarliestDeadline = false
	r.earliestDeadline = time.Time{}
}

func (r *DisplayRegistry) removeEntryLocked(idx int) *registryEntry {
	removed := r.entries[idx]
	delete(r.idToIndex, removed.id)
	delete(r.nameToID, removed.lowercasedName)
	if !removed.conn.CachesGeometry() && r.uncachedConnectionCount > 0 {
		r.uncachedConnectionCount--
	}
	copy(r.entries[idx:], r.entries[idx+1:])
	r.entries[len(r.entries)-1] = nil
	r.entries = r.entries[:len(r.entries)-1]
	for i := idx; i < len(r.entries); i++ {
		r.idToIndex[r.entries[i].id] = i
	}
	return removed
}

func (r *DisplayRegistry) nextDefaultNameLocked() string {
	for n := 1; ; n++ {
		candidate := fmt.Sprintf("AgentScreen %d", n)
		key := strings.ToLower(candidate)
		if _, exists := r.nameToID[key]; exists {
			continue
		}
		if _, pending := r.pendingNames[key]; pending {
			continue
		}
		return candidate
	}
}

func (r *DisplayRegistry) isSnapshotFreshLocked(now time.Time) bool {
	if r.snapshotDirty || r.uncachedConnectionCount != 0 {
		return false
	}
	if r.hasNextExpiringTransition && !now.Before(r.nextExpiringTransitionAt) {
		return false
	}
	return true
}

func (r *DisplayRegistry) freshSnapshotLocked(now time.Time) []DisplaySession {
	if r.isSnapshotFreshLocked(now) {
		return r.cachedSnapshot
	}
	return r.rebuildSnapshotLocked(now)
}

func (r *DisplayRegistry) rebuildSnapshotLocked(now time.Time) []DisplaySession {
	list := make([]DisplaySession, len(r.entries))
	hasNext := false
	var nextTransition time.Time
	for i, e := range r.entries {
		list[i] = e.makeSession(now)
		if e.expiresAt != nil {
			tr := e.expiresAt.Add(-expiringWindow)
			if tr.After(now) && (!hasNext || tr.Before(nextTransition)) {
				hasNext = true
				nextTransition = tr
			}
		}
	}
	r.hasNextExpiringTransition = hasNext
	r.nextExpiringTransitionAt = nextTransition
	r.cachedSnapshot = list
	r.snapshotDirty = false
	return list
}

func (r *DisplayRegistry) markDirtyAndEmitLocked(kind EventKind, affectedID string, now time.Time) {
	r.snapshotDirty = true
	r.revision++
	if len(r.subscribers) == 0 {
		return
	}
	// Share the freshly rebuilt immutable snapshot slice across all subscribers (O(sessions)).
	snapshot := r.rebuildSnapshotLocked(now)
	ev := DisplayEvent{
		Revision:   r.revision,
		Kind:       kind,
		Sessions:   snapshot,
		AffectedID: affectedID,
	}
	for _, sub := range r.subscribers {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Drop oldest event if a slow consumer fills its buffer to avoid blocking mutations.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
}

func validateTTL(ttl *int) error {
	if ttl != nil && (*ttl < 1 || *ttl > MaximumTTL) {
		return NewFailure(CodeInvalidInput, fmt.Sprintf("A lease must last between 1 and %d seconds.", MaximumTTL))
	}
	return nil
}

func cloneSession(s DisplaySession) DisplaySession {
	if s.Bounds != nil {
		b := *s.Bounds
		s.Bounds = &b
	}
	if s.VisibleBounds != nil {
		v := *s.VisibleBounds
		s.VisibleBounds = &v
	}
	if s.ExpiresAt != nil {
		t := *s.ExpiresAt
		s.ExpiresAt = &t
	}
	if s.ScaleFactor != nil {
		sf := *s.ScaleFactor
		s.ScaleFactor = &sf
	}
	if s.CreatedAt != nil {
		t := *s.CreatedAt
		s.CreatedAt = &t
	}
	return s
}

func cloneSessions(src []DisplaySession) []DisplaySession {
	out := make([]DisplaySession, len(src))
	for i, s := range src {
		out[i] = cloneSession(s)
	}
	return out
}
