package proxy

import (
	"sync"

	"github.com/sekret01/sekret_go_proxy/internal/core"
)

type ClassifyPrioLevel uint8

const (
	PrioControl ClassifyPrioLevel = iota
	PrioYoung
	PrioBulk
)

type PriorityClassifier struct {
	mu         sync.Mutex
	sent       map[core.RequestID]int64
	youngLimit int64
}

func NewPriorityClassifier(byteLimit int) *PriorityClassifier {
	return &PriorityClassifier{
		sent:       map[core.RequestID]int64{},
		youngLimit: int64(byteLimit),
	}
}

func (c *PriorityClassifier) Classify(t core.MessageType, id core.RequestID, n int) ClassifyPrioLevel {
	switch t {
	case core.MsgConnect, core.MsgClose, core.MsgPacket, core.MsgError:
		return PrioControl
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sent, ok := c.sent[id]
	if !ok {
		c.sent[id] = 0
		sent = 0
	}
	c.sent[id] += int64(n)
	if sent < c.youngLimit {
		return PrioYoung
	}
	return PrioBulk
}

func (c *PriorityClassifier) DeleteNote(id core.RequestID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sent, id)
}
