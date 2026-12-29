package zzcache

// EvictionPolicy defines how entries are evicted when a shard reaches its capacity limit.
type EvictionPolicy string

const (
	// EvictionDefault selects the default eviction policy (EvictionLRU) when MaxEntries > 0.
	// To disable capacity-based eviction, set MaxEntries to 0.
	EvictionDefault EvictionPolicy = ""
	// EvictionLRU evicts the least recently used entry when a shard reaches capacity.
	EvictionLRU EvictionPolicy = "lru"
)

// Options configures a Cache created with NewWithOptions.
type Options struct {
	// Shards is the number of cache shards. Must be greater than zero.
	Shards uint32
	// StoreType selects the per-shard store implementation: "" (map) or "radix".
	StoreType string
	// MaxEntries bounds the total number of entries across all shards.
	// Setting MaxEntries to 0 disables capacity-based eviction; negative values are rejected.
	// Capacity is distributed across shards (and effective shard count is capped
	// at MaxEntries when MaxEntries < Shards) so total entries never exceed MaxEntries.
	MaxEntries int
	// EvictionPolicy selects the eviction policy used when MaxEntries > 0.
	// EvictionDefault (the zero value) selects EvictionLRU.
	// Capacity-based eviction is disabled when MaxEntries is 0 regardless of policy.
	EvictionPolicy EvictionPolicy
	// Hasher selects the hash function used to map keys to shards.
	// When nil, CRC32 is used by default.
	Hasher Hasher
	// TrackLatency enables recording of Get and Set latencies in a
	// fixed-size ring buffer per shard, summarized as percentiles by Stats.
	// It is disabled by default: each sampled operation reads the clock.
	TrackLatency bool
	// LatencySampleEvery records every Nth Get and every Nth Set when
	// TrackLatency is enabled. Zero and one record every operation.
	// Operations that are not selected do not read the clock at all.
	LatencySampleEvery uint64
}

type lruNode struct {
	key  string
	prev *lruNode
	next *lruNode
}

// lruPolicy tracks recency order for a single shard using an intrusive
// doubly-linked list and a key lookup map. Callers must hold the shard lock.
type lruPolicy struct {
	cap   int
	nodes map[string]*lruNode
	head  *lruNode // most recently used
	tail  *lruNode // least recently used
}

func newLRUPolicy(capacity int) *lruPolicy {
	return &lruPolicy{
		cap:   capacity,
		nodes: make(map[string]*lruNode),
	}
}

func (p *lruPolicy) contains(key string) bool {
	_, ok := p.nodes[key]
	return ok
}

func (p *lruPolicy) touch(key string) {
	node, ok := p.nodes[key]
	if !ok || node == p.head {
		return
	}
	p.moveToFront(node)
}

func (p *lruPolicy) add(key string) (evicted string, didEvict bool) {
	if node, ok := p.nodes[key]; ok {
		p.moveToFront(node)
		return "", false
	}
	if len(p.nodes) < p.cap {
		node := &lruNode{key: key}
		p.nodes[key] = node
		p.pushFront(node)
		return "", false
	}

	victim := p.tail
	evicted = victim.key
	delete(p.nodes, evicted)
	if p.head == p.tail {
		victim.key = key
		p.nodes[key] = victim
		return evicted, true
	}

	p.tail = victim.prev
	p.tail.next = nil
	victim.key = key
	victim.prev = nil
	victim.next = nil
	p.pushFront(victim)
	p.nodes[key] = victim
	return evicted, true
}

func (p *lruPolicy) remove(key string) {
	node, ok := p.nodes[key]
	if !ok {
		return
	}
	delete(p.nodes, key)
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		p.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		p.tail = node.prev
	}
	node.prev = nil
	node.next = nil
}

func (p *lruPolicy) clear() {
	p.nodes = make(map[string]*lruNode)
	p.head = nil
	p.tail = nil
}

func (p *lruPolicy) pushFront(node *lruNode) {
	node.prev = nil
	node.next = p.head
	if p.head != nil {
		p.head.prev = node
	} else {
		p.tail = node
	}
	p.head = node
}

func (p *lruPolicy) moveToFront(node *lruNode) {
	if node.prev != nil {
		node.prev.next = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		p.tail = node.prev
	}
	node.prev = nil
	node.next = p.head
	if p.head != nil {
		p.head.prev = node
	} else {
		p.tail = node
	}
	p.head = node
}
