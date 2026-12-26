package workflow

import (
	"sync"
)

type memoryQueue struct {
	mu       sync.Mutex
	items    [][]byte
	head     int
	size     int
	notEmpty chan struct{}
	notFull  chan struct{}
}

func newMemoryQueue(capacity int) *memoryQueue {
	queue := &memoryQueue{
		items:    make([][]byte, capacity),
		notEmpty: make(chan struct{}, 1),
		notFull:  make(chan struct{}, 1),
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

func (q *memoryQueue) clear() {
	for index := range q.items {
		q.items[index] = nil
	}
	q.head = 0
	q.size = 0
	q.syncSignals()
}
