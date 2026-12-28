package workflow

import (
	"sync"
	"time"
)

type memoryQueue struct {
	mu       sync.Mutex
	items    [][]byte
	head     int
	size     int
	notEmpty chan struct{}
	notFull  chan struct{}
	pause    *QueuePause
	// pauseChanged is closed and replaced whenever pause changes.
	pauseChanged chan struct{}
}

func newMemoryQueue(capacity int) *memoryQueue {
	queue := &memoryQueue{
		items:    make([][]byte, capacity),
		notEmpty: make(chan struct{}, 1),
		notFull:  make(chan struct{}, 1),

		pauseChanged: make(chan struct{}),
	}
	queue.syncSignals()
	return queue
}

func (q *memoryQueue) syncSignals() {
	setQueueSignal(q.notEmpty, q.size > 0)
	setQueueSignal(q.notFull, q.size < len(q.items))
}

func setQueueSignal(signal chan struct{}, ready bool) {
	if ready {
		select {
		case signal <- struct{}{}:
		default:
		}
		return
	}

	select {
	case <-signal:
	default:
	}
}

func (q *memoryQueue) enqueue(payload []byte) {
	index := (q.head + q.size) % len(q.items)
	q.items[index] = payload
	q.size++
	q.syncSignals()
}

func (q *memoryQueue) dequeue() []byte {
	payload := q.items[q.head]
	q.items[q.head] = nil
	q.head = (q.head + 1) % len(q.items)
	q.size--
	q.syncSignals()
	return payload
}

// clear empties the queue and returns what it held, oldest first.
func (q *memoryQueue) clear() [][]byte {
	cleared := make([][]byte, 0, q.size)
	for q.size > 0 {
		cleared = append(cleared, q.dequeue())
	}
	q.head = 0
	return cleared
}

func (q *memoryQueue) activePause(now time.Time) *QueuePause {
	if q.pause == nil || !q.pause.activeAt(now) {
		return nil
	}
	return q.pause
}

func (q *memoryQueue) setPause(pause *QueuePause) {
	q.pause = pause
	close(q.pauseChanged)
	q.pauseChanged = make(chan struct{})
}
