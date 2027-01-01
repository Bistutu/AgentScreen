package displaycore

import (
	"math/bits"
	"sync"
)

// SerialPool allocates virtual display serial numbers in [1, capacity] using LIFO reuse
// so the most-recently-released serial is reused first, minimizing WindowServer churn.
type SerialPool struct {
	mu        sync.Mutex
	capacity  int
	available []uint32
	inUseMask uint64              // used when capacity <= 64
	inUseMap  map[uint32]struct{} // fallback when capacity > 64
}

// NewSerialPool creates a SerialPool of size capacity (defaults to MaximumDisplays if <= 0).
func NewSerialPool(capacity int) *SerialPool {
	if capacity <= 0 {
		capacity = MaximumDisplays
	}
	avail := make([]uint32, capacity)
	for i := 0; i < capacity; i++ {
		avail[i] = uint32(capacity - i)
	}
	p := &SerialPool{
		capacity:  capacity,
		available: avail,
	}
	if capacity > 64 {
		p.inUseMap = make(map[uint32]struct{}, capacity)
	}
	return p
}

// Capacity returns the total number of managed serials.
func (p *SerialPool) Capacity() int {
	return p.capacity
}

// Acquire returns an unused serial number and true, or (0, false) if exhausted.
func (p *SerialPool) Acquire() (uint32, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.available) == 0 {
		return 0, false
	}
	last := len(p.available) - 1
	serial := p.available[last]
	p.available = p.available[:last]
	if p.capacity <= 64 {
		p.inUseMask |= uint64(1) << (serial - 1)
	} else {
		p.inUseMap[serial] = struct{}{}
	}
	return serial, true
}

// Release returns serial to the pool. Releasing an unknown or already-released serial is a no-op.
func (p *SerialPool) Release(serial uint32) {
	if serial == 0 || serial > uint32(p.capacity) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.capacity <= 64 {
		bit := uint64(1) << (serial - 1)
		if p.inUseMask&bit == 0 {
			return
		}
		p.inUseMask &^= bit
	} else {
		if _, ok := p.inUseMap[serial]; !ok {
			return
		}
		delete(p.inUseMap, serial)
	}
	p.available = append(p.available, serial)
}

// AvailableCount returns the number of free serials.
func (p *SerialPool) AvailableCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.available)
}

// InUseCount returns the number of currently acquired serials.
func (p *SerialPool) InUseCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.capacity <= 64 {
		return bits.OnesCount64(p.inUseMask)
	}
	return len(p.inUseMap)
}
