package proxy

import (
	"sync"

	"github.com/sekret01/sekret_go_proxy/internal/core"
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

func (q *PriorityQueue) PutForPrioLevel(prioLvl ClassifyPrioLevel, fr *BufferFrame) bool {
	switch prioLvl {
	case PrioControl:
		return q.PutControl(fr)
	case PrioYoung:
		return q.PutYoung(fr)
	case PrioBulk:
		return q.PutBulk(fr)
	default:
		return false
	}
}

func (q *PriorityQueue) put(dst *[]*BufferFrame, limit int, pol OverflowPolicy, fr *BufferFrame) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	for {
		if q.closed {
			return false
		}
		if limit == 0 || len(*dst) < limit {
			*dst = append(*dst, fr)
			q.cond.Signal()
			return true
		}
		switch pol {
		case Drop:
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

func (q *PriorityQueue) GetBatch(dst []*BufferFrame, maxBytes int) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		n, total := 0, 0
		for n < len(dst) {
			src := q.pickLocked() // control → young → bulk
			if src == nil || len(*src) == 0 {
				break
			}
			sz := len((*src)[0].Frame)
			if n > 0 && total+sz > maxBytes {
				break // не рвём батч, оставляем на следующий раунд
			}
			fr := (*src)[0]
			(*src)[0] = nil
			*src = (*src)[1:]
			dst[n] = fr
			n++
			total += sz
		}
		if n > 0 {
			q.cond.Broadcast() // один раз на батч, не на кадр
			return n, nil
		}
		if q.closed || q.done {
			return 0, core.ErrTunnelClosed
		}
		q.cond.Wait()
	}
}

func (q *PriorityQueue) pickLocked() *[]*BufferFrame {
	switch {
	case len(q.control) > 0:
		return &q.control
	case len(q.young) > 0:
		return &q.young
	case len(q.bulk) > 0:
		return &q.bulk
	}
	return nil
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

	clearBuf := func([]*BufferFrame) {
		for _, fr := range ctrl {
			if fr.Buf != nil {
				fr.Buf.Free()
			}
		}
	}
	clearBuf(ctrl)
	clearBuf(yng)
	clearBuf(blk)
}
