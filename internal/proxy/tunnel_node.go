package proxy

import (
	"errors"
	"net"
	"sync"
	"time"

	"github.com/sekret01/sekret_go_proxy/internal/core"
	"github.com/sekret01/sekret_go_proxy/pkg/logger"
)

type TunnelNode struct {
	framer         core.Framer
	tunnelReadChan *SafeBufferChannel
	// tunnelWriteChan *SafeBufferChannel // TODO заменить на PriorityQueue + PriorityClassifier

	prioClassifier   *PriorityClassifier
	tunnelWriteQueue *PriorityQueue

	writeTimeout   time.Duration
	maxBatchFrames int
	maxBatchBytes  int

	closeOnce        sync.Once
	remoteTunnelNode net.Conn
	logger           logger.Logger
	done             chan struct{}
}

func (t *TunnelNode) Stop() error {
	t.closeOnce.Do(func() {
		t.logger.Debug("[Stop] Close tunnel")
		select {
		case <-t.done:
		default:
			close(t.done)
		}
		_ = t.remoteTunnelNode.Close()
		t.tunnelReadChan.Close()
		t.tunnelWriteQueue.Shutdown()

	})
	return nil
}

func (t *TunnelNode) Done() chan struct{} {
	return t.done
}

func (t *TunnelNode) GetReadChan() *SafeBufferChannel {
	return t.tunnelReadChan
}

func (t *TunnelNode) GetWriteChan() *PriorityQueue {
	return t.tunnelWriteQueue
}

func (t *TunnelNode) Send(msgType core.MessageType, id core.RequestID, frame []byte, buf core.Buffer) error {
	select {
	case <-t.done:
		if buf != nil {
			buf.Free()
		}
		t.logger.Debug("[Send] Tunnel is close, exit")
		return core.ErrTunnelClosed
	default:
		prioLvl := t.prioClassifier.Classify(msgType, id, len(frame))
		if msgType == core.MsgClose {
			t.prioClassifier.DeleteNote(id)
		}
		bufFrame := &BufferFrame{Frame: frame, Buf: buf}
		if !t.tunnelWriteQueue.PutForPrioLevel(prioLvl, bufFrame) {
			if buf != nil {
				buf.Free()
			}
			t.logger.Debug("[Send] tunnel is closed, abort sending")
			return core.ErrTunnelClosed
		}
		return nil
	}

}

func (t *TunnelNode) tunnelReader() {
	t.logger.Debug("[tunnelReader] Run tunnelReader")
	for {
		select {
		case <-t.done:
			t.logger.Info("[tunnelReader] Get done signal, exit")
			return
		default:
		}
		frameBuf, frame, err := ReadFrameFromConnection(t.remoteTunnelNode, t.framer)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				t.logger.Warning("[tunnelReader] Close tunel reader: (" + err.Error() + ")")
				t.Stop()
			} else {
				t.logger.Error("[tunnelReader] ERROR in read frame: " + err.Error())
				t.Stop()
			}
			if frameBuf != nil {
				frameBuf.Free()
			}
			t.Stop()
			return
		}
		if !t.tunnelReadChan.Put(&BufferFrame{Frame: frame, Buf: frameBuf}) {
			t.logger.Debug("[tunnelReader] tunnel is closed or writeChan is full, exit reader")
			frameBuf.Free()
			return
		}
	}
}

func (t *TunnelNode) tunnelWriter() {
	queue := t.tunnelWriteQueue
	frames := make(net.Buffers, 0, t.maxBatchFrames)
	owners := make([]core.Buffer, 0, t.maxBatchFrames)

	flush := func() error {
		if len(frames) == 0 {
			return nil
		}
		defer func() {
			for _, o := range owners {
				if o != nil {
					o.Free()
				}
			}
			frames, owners = frames[:0], owners[:0]
		}()
		if err := t.remoteTunnelNode.SetWriteDeadline(time.Now().Add(t.writeTimeout)); err != nil {
			return err
		}
		b := frames
		_, err := b.WriteTo(t.remoteTunnelNode)
		return err
	}
	batch := make([]*BufferFrame, t.maxBatchFrames)
	for {

		n, err := queue.GetBatch(batch, t.maxBatchBytes)
		if err != nil {
			queue.Close()
			// t.drainWriteChan()
			return
		}
		for i := 0; i < n; i++ {
			frames = append(frames, batch[i].Frame)
			owners = append(owners, batch[i].Buf)
			batch[i] = nil
		}
		if err := flush(); err != nil {
			t.Stop()
			queue.Close()
			// t.drainWriteChan()
			return
		}

		// 	select {
		// 	case <-t.done:
		// 		t.logger.Debug("[tunnelWriter] Get done signal, exit")
		// 		t.drainWriteChan()
		// 		return
		// 	// case bufFrame, ok := <-ch:
		// 	default:
		// 	}
		// 	bufFrame, ok := queue.Get()
		// 	if !ok {
		// 		t.drainWriteChan()
		// 		return
		// 	}
		// 	frames = append(frames, bufFrame.Frame)
		// 	owners = append(owners, bufFrame.Buf)
		// 	n := len(bufFrame.Frame)
		// gather:
		// 	for len(frames) < t.maxBatchFrames && n < t.maxBatchBytes {
		// 		select {
		// 		case bf2, ok2 := <-ch:
		// 			if !ok2 {
		// 				break gather
		// 			}
		// 			frames = append(frames, bf2.Frame)
		// 			owners = append(owners, bf2.Buf)
		// 			n += len(bf2.Frame)
		// 		default:
		// 			break gather
		// 		}

		// 		bf2, ok2 := queue.Get()
		// 		if !ok2 {
		// 			break gather
		// 		}
		// 		frames = append(frames, bf2.Frame)
		// 		owners = append(owners, bf2.Buf)
		// 		n += len(bf2.Frame)
		// 	}
		// 	if err := flush(); err != nil {
		// 		t.logger.Error("[tunnelWriter] " + err.Error())
		// 		t.Stop()
		// 		t.drainWriteChan()
		// 		return
		// 	}
		//}
	}
}

func (t *TunnelNode) drainWriteChan() {
	// for {
	// 	select {
	// 	case buf, ok := <-t.tunnelWriteChan.GetChannel():
	// 		if !ok {
	// 			return
	// 		}
	// 		if buf != nil && buf.Buf != nil {
	// 			buf.Buf.Free()
	// 		}
	// 	default:
	// 		return
	// 	}
	// }
}

func NewTunnelNode(remoteConn net.Conn, framer core.Framer) *TunnelNode {
	node := &TunnelNode{
		tunnelReadChan:   NewSafeBufferChannel(1000),                           // TODO-EDIT cfg
		tunnelWriteQueue: NewPriorityQueue(64, 256, 1024, Block, Block, Block), // TODO-EDIT cfg
		prioClassifier:   NewPriorityClassifier(64 * 1024 * 1024),
		remoteTunnelNode: remoteConn,
		framer:           framer,
		logger:           logger.GetLoggerHub().WithModule("TunnelNode"),
		done:             make(chan struct{}),
		writeTimeout:     30 * time.Second, // TODO-EDIT cfg
		maxBatchFrames:   32,               // TODO-EDIT cfg
		maxBatchBytes:    64 << 10,         // TODO-EDIT cfg
	}
	go node.tunnelReader()
	go node.tunnelWriter()
	return node
}
