package zzcache

// EvictionPolicy selects which entry is removed when a shard reaches its
// capacity limit.
type EvictionPolicy string

const (
	// EvictionNone disables capacity-based eviction (the default when MaxEntries is 0).
	EvictionNone EvictionPolicy = ""
	// EvictionLRU evicts the least recently used entry.
	EvictionLRU EvictionPolicy = "lru"
	// EvictionLFU evicts the least frequently used entry, breaking ties by least recently used.
	EvictionLFU EvictionPolicy = "lfu"
)

// evictor tracks keys stored in a shard to choose eviction victims.
// Callers must hold the owning shard's write lock.
type evictor interface {
	contains(key string) bool
	len() int
	add(key string)
	touch(key string)
	remove(key string)
	evict() (string, bool)
}

func newEvictor(policy EvictionPolicy, capacity int) evictor {
	switch policy {
	case EvictionLFU:
		return newLFUEvictor(capacity)
	default:
		return newLRUEvictor(capacity)
	}
}

type lruNode struct {
	key        string
	prev, next *lruNode
}

type lruEvictor struct {
	head, tail *lruNode // head is most recently used, tail is least recently used
	nodes      map[string]*lruNode
}

func newLRUEvictor(capacity int) *lruEvictor {
	return &lruEvictor{
		nodes: make(map[string]*lruNode, capacity),
	}
}

func (l *lruEvictor) contains(key string) bool {
	_, ok := l.nodes[key]
	return ok
}

func (l *lruEvictor) len() int {
	return len(l.nodes)
}

func (l *lruEvictor) add(key string) {
	if n, ok := l.nodes[key]; ok {
		l.moveToFront(n)
		return
	}
	n := &lruNode{key: key}
	l.pushFront(n)
	l.nodes[key] = n
}

func (l *lruEvictor) touch(key string) {
	if n, ok := l.nodes[key]; ok {
		l.moveToFront(n)
	}
}

func (l *lruEvictor) remove(key string) {
	n, ok := l.nodes[key]
	if !ok {
		return
	}
	l.unlink(n)
	delete(l.nodes, key)
}

func (l *lruEvictor) evict() (string, bool) {
	if l.tail == nil {
		return "", false
	}
	victim := l.tail
	l.unlink(victim)
	delete(l.nodes, victim.key)
	return victim.key, true
}

func (l *lruEvictor) pushFront(n *lruNode) {
	n.prev = nil
	n.next = l.head
	if l.head != nil {
		l.head.prev = n
	} else {
		l.tail = n
	}
	l.head = n
}

func (l *lruEvictor) unlink(n *lruNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		l.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		l.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (l *lruEvictor) moveToFront(n *lruNode) {
	if l.head == n {
		return
	}
	l.unlink(n)
	l.pushFront(n)
}

type lfuNode struct {
	key        string
	bucket     *freqBucket
	prev, next *lfuNode
}

type freqBucket struct {
	freq       uint64
	head, tail *lfuNode    // head is most recently used, tail is least recently used
	prev, next *freqBucket // ascending frequency order
}

func (b *freqBucket) pushFront(n *lfuNode) {
	n.prev = nil
	n.next = b.head
	if b.head != nil {
		b.head.prev = n
	} else {
		b.tail = n
	}
	b.head = n
}

func (b *freqBucket) unlink(n *lfuNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		b.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		b.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

type lfuEvictor struct {
	minBucket *freqBucket
	nodes     map[string]*lfuNode
}

func newLFUEvictor(capacity int) *lfuEvictor {
	return &lfuEvictor{
		nodes: make(map[string]*lfuNode, capacity),
	}
}

func (l *lfuEvictor) contains(key string) bool {
	_, ok := l.nodes[key]
	return ok
}

func (l *lfuEvictor) len() int {
	return len(l.nodes)
}

func (l *lfuEvictor) add(key string) {
	if n, ok := l.nodes[key]; ok {
		l.increment(n)
		return
	}
	if l.minBucket == nil || l.minBucket.freq != 1 {
		b := &freqBucket{freq: 1, next: l.minBucket}
		if l.minBucket != nil {
			l.minBucket.prev = b
		}
		l.minBucket = b
	}
	n := &lfuNode{key: key, bucket: l.minBucket}
	l.minBucket.pushFront(n)
	l.nodes[key] = n
}

func (l *lfuEvictor) touch(key string) {
	if n, ok := l.nodes[key]; ok {
		l.increment(n)
	}
}

func (l *lfuEvictor) remove(key string) {
	n, ok := l.nodes[key]
	if !ok {
		return
	}
	b := n.bucket
	b.unlink(n)
	if b.head == nil {
		l.removeBucket(b)
	}
	delete(l.nodes, key)
}

func (l *lfuEvictor) evict() (string, bool) {
	if l.minBucket == nil || l.minBucket.tail == nil {
		return "", false
	}
	victim := l.minBucket.tail
	b := victim.bucket
	b.unlink(victim)
	if b.head == nil {
		l.removeBucket(b)
	}
	delete(l.nodes, victim.key)
	return victim.key, true
}

func (l *lfuEvictor) increment(n *lfuNode) {
	b := n.bucket
	nextFreq := b.freq + 1
	nextBucket := b.next
	if nextBucket == nil || nextBucket.freq != nextFreq {
		nb := &freqBucket{freq: nextFreq, prev: b, next: nextBucket}
		if nextBucket != nil {
			nextBucket.prev = nb
		}
		b.next = nb
		nextBucket = nb
	}
	b.unlink(n)
	if b.head == nil {
		l.removeBucket(b)
	}
	n.bucket = nextBucket
	nextBucket.pushFront(n)
}

func (l *lfuEvictor) removeBucket(b *freqBucket) {
	if b.prev != nil {
		b.prev.next = b.next
	} else {
		l.minBucket = b.next
	}
	if b.next != nil {
		b.next.prev = b.prev
	}
	b.prev = nil
	b.next = nil
}
