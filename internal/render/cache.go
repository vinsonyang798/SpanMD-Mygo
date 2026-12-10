package render

import (
	"crypto/sha256"
	"slices"
	"sync"
	"unsafe"
)

const noIdx int32 = -1

type mathCacheKey struct {
	hash         [32]byte
	display      bool
	measureEpoch uint64
	hasMeasurer  bool
}

type mermaidCacheKey struct {
	hash [32]byte
	dark bool
}

type lruNode[K comparable, V any] struct {
	key  K
	val  V
	prev int32
	next int32
}

// byteLRU is a fixed-capacity, index-backed bounded LRU cache designed to minimize
// Go GC heap-pointer scanning and avoid per-node allocations once saturated.
type byteLRU[K comparable, V any] struct {
	mu    sync.Mutex
	cap   int
	nodes []lruNode[K, V]
	index map[K]int32
	head  int32
	tail  int32
}

func newByteLRU[K comparable, V any](capacity int) *byteLRU[K, V] {
	if capacity <= 0 {
		return nil
	}
	return &byteLRU[K, V]{
		cap:   capacity,
		nodes: make([]lruNode[K, V], 0, capacity),
		index: make(map[K]int32, capacity),
		head:  noIdx,
		tail:  noIdx,
	}
}

func (c *byteLRU[K, V]) Get(key K) (V, bool) {
	if c == nil {
		var zero V
		return zero, false
	}
	c.mu.Lock()
	idx, ok := c.index[key]
	if !ok {
		c.mu.Unlock()
		var zero V
		return zero, false
	}
	c.moveToFront(idx)
	val := c.nodes[idx].val
	c.mu.Unlock()
	return val, true
}

func (c *byteLRU[K, V]) Put(key K, val V) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if idx, ok := c.index[key]; ok {
		c.nodes[idx].val = val
		c.moveToFront(idx)
		c.mu.Unlock()
		return
	}
	if len(c.nodes) < c.cap {
		idx := int32(len(c.nodes))
		c.nodes = append(c.nodes, lruNode[K, V]{
			key:  key,
			val:  val,
			prev: noIdx,
			next: noIdx,
		})
		c.index[key] = idx
		c.pushFront(idx)
		c.mu.Unlock()
		return
	}

	victimIdx := c.tail
	delete(c.index, c.nodes[victimIdx].key)
	c.nodes[victimIdx].key = key
	c.nodes[victimIdx].val = val
	c.index[key] = victimIdx
	c.moveToFront(victimIdx)
	c.mu.Unlock()
}

func (c *byteLRU[K, V]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	n := len(c.index)
	c.mu.Unlock()
	return n
}

func (c *byteLRU[K, V]) Cap() int {
	if c == nil {
		return 0
	}
	return c.cap
}

func (c *byteLRU[K, V]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.nodes)
	c.nodes = c.nodes[:0]
	clear(c.index)
	c.head = noIdx
	c.tail = noIdx
	c.mu.Unlock()
}

func (c *byteLRU[K, V]) pushFront(idx int32) {
	c.nodes[idx].prev = noIdx
	c.nodes[idx].next = c.head
	if c.head != noIdx {
		c.nodes[c.head].prev = idx
	} else {
		c.tail = idx
	}
	c.head = idx
}

func (c *byteLRU[K, V]) moveToFront(idx int32) {
	if idx == c.head {
		return
	}
	p := c.nodes[idx].prev
	n := c.nodes[idx].next
	if p != noIdx {
		c.nodes[p].next = n
	}
	if n != noIdx {
		c.nodes[n].prev = p
	} else {
		c.tail = p
	}
	c.pushFront(idx)
}

func sha256String(s string) [32]byte {
	if len(s) == 0 {
		return sha256.Sum256(nil)
	}
	// Read-only view avoids allocating a []byte copy on cache lookup.
	return sha256.Sum256(unsafe.Slice(unsafe.StringData(s), len(s)))
}

func cloneMathArtifact(src *MathArtifact) MathArtifact {
	out := *src
	out.SVG = slices.Clone(src.SVG)
	out.RowTags = slices.Clone(src.RowTags)
	out.DegradeNotes = slices.Clone(src.DegradeNotes)
	out.CacheHit = false
	return out
}

func cloneDiagramArtifact(src *DiagramArtifact) DiagramArtifact {
	out := *src
	out.SVG = slices.Clone(src.SVG)
	return out
}
