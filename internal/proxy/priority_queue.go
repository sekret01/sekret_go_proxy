package proxy

import (
	"sync"
)

type OverflowPolicy int

const (
	Block OverflowPolicy = iota
	Drop
)

type PriorityQueue struct {
	mu   sync.Mutex
	cond *sync.Cond

	control []*BufferFrame
	young   []*BufferFrame
	bulk    []*BufferFrame

	maxControl int
	maxYoung   int
	maxBulk    int

	polControl OverflowPolicy
	polYoung   OverflowPolicy
	polBulk    OverflowPolicy

	closed bool
	done   bool
}

func NewPriorityQueue(
	maxControl int,
	maxYoung int,
	maxBulk int,
	polControl OverflowPolicy,
	polYoung OverflowPolicy,
	polBulk OverflowPolicy,
) *PriorityQueue {
	q := &PriorityQueue{
		maxControl: maxControl,
		maxYoung:   maxYoung,
		maxBulk:    maxBulk,
		polControl: polControl,
		polYoung:   polYoung,
		polBulk:    polBulk,
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *PriorityQueue) PutControl(fr *BufferFrame) bool {
	return q.put(&q.control, q.maxControl, q.polControl, fr)
}
func (q *PriorityQueue) PutYoung(fr *BufferFrame) bool {
	return q.put(&q.young, q.maxYoung, q.polYoung, fr)
}
func (q *PriorityQueue) PutBulk(fr *BufferFrame) bool {
	return q.put(&q.bulk, q.maxBulk, q.polBulk, fr)
}

func (q *PriorityQueue) put(dst *[]*BufferFrame, limit int, pol OverflowPolicy, fr *BufferFrame) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	for {
		if q.closed {
			q.mu.Unlock()
			fr.Buf.Free()
			q.mu.Lock()
			return false
		}
		if limit == 0 || len(*dst) < limit {
			*dst = append(*dst, fr)
			q.cond.Signal()
			return true
		}
		switch pol {
		case Drop:
			q.mu.Unlock()
			fr.Buf.Free()
			q.mu.Lock()
			return false
		case Block:
			q.cond.Wait()
		}
	}
}

func (q *PriorityQueue) Get() (*BufferFrame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	for {
		if len(q.control) > 0 {
			fr := q.control[0]
			q.control = q.control[1:]
			q.cond.Broadcast()
			return fr, true
		}
		if len(q.young) > 0 {
			fr := q.young[0]
			q.young = q.young[1:]
			q.cond.Broadcast()
			return fr, true
		}
		if len(q.bulk) > 0 {
			fr := q.bulk[0]
			q.bulk = q.bulk[1:]
			q.cond.Broadcast()
			return fr, true
		}
		if q.done {
			return nil, false
		}
		if q.closed {
			return nil, false
		}
		q.cond.Wait()
	}
}

func (q *PriorityQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.cond.Broadcast()
}

func (q *PriorityQueue) Shutdown() {
	q.mu.Lock()
	q.closed = true
	q.done = true
	ctrl, yng, blk := q.control, q.young, q.bulk
	q.control, q.young, q.bulk = nil, nil, nil
	q.mu.Unlock()
	q.cond.Broadcast()

	for _, fr := range ctrl {
		fr.Buf.Free()
	}
	for _, fr := range yng {
		fr.Buf.Free()
	}
	for _, fr := range blk {
		fr.Buf.Free()
	}
}
