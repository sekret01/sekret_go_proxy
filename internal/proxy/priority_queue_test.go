package proxy

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sekret01/sekret_go_proxy/internal/buffers"
)

// ---------- helpers ----------

type QueueCfg struct {
	MaxControl int
	MaxYoung   int
	MaxBulk    int
	PolControl OverflowPolicy
	PolYoung   OverflowPolicy
	PolBulk    OverflowPolicy
}

func newTestFrame(data string) *BufferFrame {
	return &BufferFrame{
		Frame: []byte(data),
		Buf:   buffers.GetBuf(len(data)), // подгони под реальный конструктор core.Buffer
	}
}

func newTestQueue(t *testing.T, cfg QueueCfg) *PriorityQueue {
	t.Helper()
	return NewPriorityQueue(
		cfg.MaxControl,
		cfg.MaxYoung,
		cfg.MaxBulk,
		cfg.PolControl,
		cfg.PolYoung,
		cfg.PolBulk,
	)
}

func defaultCfg() QueueCfg {
	return QueueCfg{
		MaxControl: 16,
		MaxYoung:   16,
		MaxBulk:    16,
		PolControl: Block,
		PolYoung:   Block,
		PolBulk:    Drop,
	}
}

// ---------- базовые ----------

func TestPriorityQueue_PutGet_Control(t *testing.T) {
	q := newTestQueue(t, defaultCfg())
	fr := newTestFrame("connect")
	if !q.PutControl(fr) {
		t.Fatal("PutControl returned false")
	}
	got, ok := q.Get()
	if !ok || got != fr {
		t.Fatalf("Get = (%v, %v), want (%v, true)", got, ok, fr)
	}
}

func TestPriorityQueue_GetBlocksUntilPut(t *testing.T) {
	q := newTestQueue(t, defaultCfg())

	type result struct {
		fr *BufferFrame
		ok bool
	}
	res := make(chan result, 1)
	go func() {
		fr, ok := q.Get()
		res <- result{fr, ok}
	}()

	// убеждаемся, что Get действительно висит
	select {
	case <-res:
		t.Fatal("Get returned before Put")
	case <-time.After(50 * time.Millisecond):
	}

	fr := newTestFrame("x")
	q.PutBulk(fr)

	select {
	case r := <-res:
		if !r.ok || r.fr != fr {
			t.Fatalf("Get = (%v, %v), want (%v, true)", r.fr, r.ok, fr)
		}
	case <-time.After(time.Second):
		t.Fatal("Get did not return after Put")
	}
}

// ---------- приоритет ----------

func TestPriorityQueue_PriorityOrder(t *testing.T) {
	q := newTestQueue(t, defaultCfg())

	bulk := newTestFrame("bulk")
	young := newTestFrame("young")
	control := newTestFrame("control")

	// кладём в обратном приоритете
	q.PutBulk(bulk)
	q.PutYoung(young)
	q.PutControl(control)

	want := []*BufferFrame{control, young, bulk}
	for i, w := range want {
		got, ok := q.Get()
		if !ok {
			t.Fatalf("step %d: Get returned ok=false", i)
		}
		if got != w {
			t.Fatalf("step %d: got %q, want %q", i, got.Frame, w.Frame)
		}
	}
}

func TestPriorityQueue_PriorityOrder_Interleaved(t *testing.T) {
	q := newTestQueue(t, defaultCfg())

	// несколько элементов каждого уровня
	for i := 0; i < 3; i++ {
		q.PutBulk(newTestFrame("b"))
	}
	for i := 0; i < 2; i++ {
		q.PutYoung(newTestFrame("y"))
	}
	q.PutControl(newTestFrame("c"))

	// ожидаемый порядок: c, y, y, b, b, b
	wantPrefix := []string{"c", "y", "y", "b", "b", "b"}
	for i, want := range wantPrefix {
		got, ok := q.Get()
		if !ok {
			t.Fatalf("step %d: ok=false", i)
		}
		if string(got.Frame) != want {
			t.Fatalf("step %d: got %q, want %q", i, got.Frame, want)
		}
	}
}

// control не должен теряться при конкуренции с bulk
func TestPriorityQueue_ControlNotStarvedByBulk(t *testing.T) {
	cfg := defaultCfg()
	cfg.MaxBulk = 0 // без лимита
	q := newTestQueue(t, cfg)

	stop := make(chan struct{})
	var gotControl atomic.Bool

	go func() {
		for {
			fr, ok := q.Get()
			if !ok {
				return
			}
			if string(fr.Frame) == "control" {
				gotControl.Store(true)
			}
		}
	}()

	// заваливаем bulk
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				q.PutBulk(newTestFrame("bulk"))
			}
		}
	}()

	time.Sleep(50 * time.Millisecond)
	q.PutControl(newTestFrame("control"))
	time.Sleep(50 * time.Millisecond)
	close(stop)

	if !gotControl.Load() {
		t.Fatal("control frame was starved by bulk")
	}
}

// ---------- политика переполнения ----------

func TestPriorityQueue_BulkDropOnFull(t *testing.T) {
	cfg := defaultCfg()
	cfg.MaxBulk = 2
	q := newTestQueue(t, cfg)

	if !q.PutBulk(newTestFrame("1")) || !q.PutBulk(newTestFrame("2")) {
		t.Fatal("first two PutBulk should succeed")
	}
	if q.PutBulk(newTestFrame("3")) {
		t.Fatal("third PutBulk should be dropped")
	}
}

func TestPriorityQueue_ControlBlockOnFull(t *testing.T) {
	cfg := defaultCfg()
	cfg.MaxControl = 1
	cfg.PolControl = Block
	q := newTestQueue(t, cfg)

	if !q.PutControl(newTestFrame("1")) {
		t.Fatal("first PutControl should succeed")
	}

	done := make(chan bool, 1)
	go func() {
		done <- q.PutControl(newTestFrame("2"))
	}()

	// должен висеть
	select {
	case <-done:
		t.Fatal("PutControl should block when full")
	case <-time.After(50 * time.Millisecond):
	}

	// освобождаем место
	if _, ok := q.Get(); !ok {
		t.Fatal("Get failed")
	}

	select {
	case ok := <-done:
		if !ok {
			t.Fatal("PutControl should succeed after space freed")
		}
	case <-time.After(time.Second):
		t.Fatal("PutControl did not unblock")
	}
}

// ---------- Close / Shutdown ----------

func TestPriorityQueue_Close_StopsNewPuts(t *testing.T) {
	q := newTestQueue(t, defaultCfg())
	q.PutControl(newTestFrame("1"))
	q.Close()

	if q.PutControl(newTestFrame("2")) {
		t.Fatal("PutControl after Close should return false")
	}
	if q.PutBulk(newTestFrame("3")) {
		t.Fatal("PutBulk after Close should return false")
	}

	// уже положенный элемент должен вычитаться
	fr, ok := q.Get()
	if !ok || string(fr.Frame) != "1" {
		t.Fatalf("Get after Close = (%v, %v), want (1, true)", fr, ok)
	}

	// после опустошения — (nil, false)
	_, ok = q.Get()
	if ok {
		t.Fatal("Get on drained+closed queue should return ok=false")
	}
}

func TestPriorityQueue_Close_UnblocksWaitingGet(t *testing.T) {
	q := newTestQueue(t, defaultCfg())

	done := make(chan bool, 1)
	go func() {
		_, ok := q.Get()
		done <- ok
	}()

	time.Sleep(50 * time.Millisecond)
	q.Close()

	select {
	case ok := <-done:
		if ok {
			t.Fatal("Get should return ok=false after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("Get did not unblock on Close")
	}
}

func TestPriorityQueue_Close_UnblocksBlockedPut(t *testing.T) {
	cfg := defaultCfg()
	cfg.MaxControl = 1
	cfg.PolControl = Block
	q := newTestQueue(t, cfg)

	q.PutControl(newTestFrame("1"))

	done := make(chan bool, 1)
	go func() {
		done <- q.PutControl(newTestFrame("2"))
	}()

	time.Sleep(50 * time.Millisecond)
	q.Close()

	select {
	case ok := <-done:
		if ok {
			t.Fatal("blocked PutControl should return false after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked PutControl did not unblock on Close")
	}
}

func TestPriorityQueue_Shutdown_Idempotent(t *testing.T) {
	q := newTestQueue(t, defaultCfg())
	q.Shutdown()
	q.Shutdown() // не должно паниковать
}

// ---------- конкурентность (запускать с -race) ----------

func TestPriorityQueue_ConcurrentProducersAndConsumer(t *testing.T) {
	cfg := defaultCfg()
	cfg.MaxControl = 0
	cfg.MaxYoung = 0
	cfg.MaxBulk = 0 // без лимитов — только проверяем корректность под гонкой
	q := newTestQueue(t, cfg)

	const producers = 4
	const perProducer = 100

	var wg sync.WaitGroup
	wg.Add(producers)
	for i := 0; i < producers; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perProducer; j++ {
				q.PutBulk(newTestFrame("b"))
				q.PutYoung(newTestFrame("y"))
			}
		}(i)
	}

	var consumed atomic.Int32
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		for {
			_, ok := q.Get()
			if !ok {
				return
			}
			consumed.Add(1)
			if consumed.Load() == int32(producers*perProducer*2) {
				q.Close()
			}
		}
	}()

	wg.Wait()
	// дождёмся, пока consumer дочитает
	select {
	case <-consumerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("consumer did not finish")
	}

	if consumed.Load() != int32(producers*perProducer*2) {
		t.Fatalf("consumed %d, want %d", consumed.Load(), producers*perProducer*2)
	}
}
