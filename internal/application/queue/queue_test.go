package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func processOK(_ context.Context, _ Task) (bool, time.Duration) { return false, 0 }

func TestEnqueueRejectWhenFull(t *testing.T) {
	// 单 worker、容量 1，且 worker 阻塞不放行 → 第二次 Enqueue 应 Reject
	q := New(Config{Capacity: 1, Workers: 1, Backpressure: BackpressureReject},
		func(context.Context, Task) (bool, time.Duration) { time.Sleep(100 * time.Millisecond); return false, 0 })

	if err := q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"}); err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	err := q.Enqueue(context.Background(), Task{ID: "b", Session: "s1"})
	if err != ErrQueueFull {
		t.Fatalf("second enqueue err = %v, want ErrQueueFull", err)
	}
	if m := q.Metrics(); m.Rejected != 1 {
		t.Fatalf("Rejected = %d, want 1", m.Rejected)
	}
	q.Close()
	q.Wait()
}

func TestEnqueueDropWhenFull(t *testing.T) {
	q := New(Config{Capacity: 1, Workers: 1, Backpressure: BackpressureDrop},
		func(context.Context, Task) (bool, time.Duration) { time.Sleep(100 * time.Millisecond); return false, 0 })

	_ = q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"})
	if err := q.Enqueue(context.Background(), Task{ID: "b", Session: "s1"}); err != nil {
		t.Fatalf("drop enqueue should not error: %v", err)
	}
	if m := q.Metrics(); m.Rejected != 1 {
		t.Fatalf("Rejected = %d, want 1", m.Rejected)
	}
	q.Close()
	q.Wait()
}

func TestEnqueueBlock(t *testing.T) {
	q := New(Config{Capacity: 1, Workers: 1, Backpressure: BackpressureBlock},
		func(context.Context, Task) (bool, time.Duration) { time.Sleep(50 * time.Millisecond); return false, 0 })

	_ = q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"})
	// Block：第二个入队应阻塞直到有空间（worker 消费后）
	done := make(chan error, 1)
	go func() {
		done <- q.Enqueue(context.Background(), Task{ID: "b", Session: "s1"})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("block enqueue: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("block enqueue did not unblock")
	}
	q.Close()
	q.Wait()
}

func TestSessionOrdering(t *testing.T) {
	var mu sync.Mutex
	var order []string
	q := New(Config{Capacity: 100, Workers: 4, Backpressure: BackpressureBlock},
		func(_ context.Context, task Task) (bool, time.Duration) {
			mu.Lock()
			order = append(order, task.ID)
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			return false, 0
		})

	// 同一 session 顺序入队
	for i := 0; i < 20; i++ {
		_ = q.Enqueue(context.Background(), Task{ID: string(rune('a' + i)), Session: "same-session"})
	}
	q.Close()
	q.Wait()

	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(order); i++ {
		if order[i] <= order[i-1] {
			t.Fatalf("session order violated: %v", order)
		}
	}
}

func TestEnqueueAfterClose(t *testing.T) {
	q := New(Config{Capacity: 10, Workers: 1, Backpressure: BackpressureReject}, processOK)
	q.Close()
	q.Wait()
	if err := q.Enqueue(context.Background(), Task{ID: "a", Session: "s"}); err != ErrQueueClosed {
		t.Fatalf("enqueue after close err = %v, want ErrQueueClosed", err)
	}
}

func TestRetryScheduledNotBlockingWorker(t *testing.T) {
	var retried atomic.Int64
	q := New(Config{Capacity: 10, Workers: 1, Backpressure: BackpressureBlock},
		func(_ context.Context, task Task) (bool, time.Duration) {
			if retried.Load() == 0 && task.ID == "a" {
				retried.Add(1)
				return true, 50 * time.Millisecond // 重试，走 scheduler
			}
			return false, 0
		})

	_ = q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"})
	// worker 不应被 retry 阻塞：第二个任务应很快被处理
	done := make(chan struct{})
	go func() {
		_ = q.Enqueue(context.Background(), Task{ID: "b", Session: "s1"})
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	select {
	case <-done:
	case <-deadline:
		t.Fatal("second task blocked by retry sleep")
	}
	// 等待 scheduler 重试完成
	time.Sleep(150 * time.Millisecond)
	q.Close()
	q.Wait()
	if retried.Load() != 1 {
		t.Fatalf("retried = %d, want 1", retried.Load())
	}
}

func TestMetricsReported(t *testing.T) {
	q := New(Config{Capacity: 10, Workers: 2, Backpressure: BackpressureReject},
		func(context.Context, Task) (bool, time.Duration) { return false, 0 })
	_ = q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"})
	q.Close()
	q.Wait()
	m := q.Metrics()
	if m.Capacity != 10 {
		t.Fatalf("Capacity = %d", m.Capacity)
	}
	if m.Processed != 1 {
		t.Fatalf("Processed = %d, want 1", m.Processed)
	}
}

func TestConcurrentCloseEnqueueNoPanic(t *testing.T) {
	// 200 次交错 Close/Enqueue：Close 与发送持锁互斥，不得 panic
	for round := 0; round < 200; round++ {
		q := New(Config{Capacity: 4, Workers: 2, Backpressure: BackpressureReject}, processOK)
		errCh := make(chan error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			errCh <- q.Enqueue(context.Background(), Task{ID: "a", Session: "s"})
		}()
		go func() {
			defer wg.Done()
			q.Close()
		}()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			if err != nil && err != ErrQueueFull && err != ErrQueueClosed {
				t.Fatalf("round %d unexpected enqueue err: %v", round, err)
			}
		}
		q.Wait()
		if err := q.Enqueue(context.Background(), Task{ID: "b", Session: "s"}); err != ErrQueueClosed {
			t.Fatalf("round %d enqueue after close err = %v, want ErrQueueClosed", round, err)
		}
	}
}

func TestConcurrentBurstEnqueueWithClose(t *testing.T) {
	for round := 0; round < 20; round++ {
		q := New(Config{Capacity: 8, Workers: 4, Backpressure: BackpressureReject}, processOK)
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := 0; i < 30; i++ {
					err := q.Enqueue(context.Background(), Task{ID: fmt.Sprintf("%d-%d", w, i), Session: fmt.Sprintf("s%d", w)})
					if err != nil && err != ErrQueueFull && err != ErrQueueClosed {
						t.Errorf("round %d unexpected enqueue err: %v", round, err)
						return
					}
				}
			}(w)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.Close()
		}()
		wg.Wait()
		q.Close()
		q.Wait()
		if err := q.Enqueue(context.Background(), Task{ID: "late", Session: "s"}); err != ErrQueueClosed {
			t.Fatalf("round %d late enqueue err = %v, want ErrQueueClosed", round, err)
		}
	}
}

func TestCloseDrainsPendingTasks(t *testing.T) {
	const total = 40
	var processed atomic.Int64
	start := make(chan struct{})
	// Capacity = total*Workers，保证单分区可容纳全部同 session 任务
	q := New(Config{Capacity: total * 4, Workers: 4, Backpressure: BackpressureReject},
		func(context.Context, Task) (bool, time.Duration) {
			<-start
			processed.Add(1)
			return false, 0
		})
	for i := 0; i < total; i++ {
		if err := q.Enqueue(context.Background(), Task{ID: fmt.Sprintf("e%d", i), Session: "same-session"}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	done := make(chan struct{})
	go func() {
		q.Close()
		q.Wait()
		close(done)
	}()
	close(start)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close/Wait did not drain pending tasks")
	}
	if got := processed.Load(); got != total {
		t.Fatalf("processed = %d, want %d", got, total)
	}
	if m := q.Metrics(); m.Processed != total || m.Depth != 0 {
		t.Fatalf("metrics = %+v, want Processed=%d Depth=0", m, total)
	}
}

func TestCloseUnblocksBlockedEnqueue(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	q := New(Config{Capacity: 1, Workers: 1, Backpressure: BackpressureBlock},
		func(context.Context, Task) (bool, time.Duration) {
			started <- struct{}{}
			<-release
			return false, 0
		})
	if err := q.Enqueue(context.Background(), Task{ID: "a", Session: "s1"}); err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	<-started // worker 已取走 a 并阻塞在处理中
	if err := q.Enqueue(context.Background(), Task{ID: "b", Session: "s1"}); err != nil {
		t.Fatalf("enqueue b: %v", err)
	}
	// 缓冲区已满，c 阻塞在发送上
	third := make(chan error, 1)
	go func() {
		third <- q.Enqueue(context.Background(), Task{ID: "c", Session: "s1"})
	}()
	q.Close()
	select {
	case err := <-third:
		if err != ErrQueueClosed {
			t.Fatalf("blocked enqueue err = %v, want ErrQueueClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked enqueue did not unblock on Close")
	}
	close(release)
	q.Wait()
}

func TestCloseCancelsProcessContext(t *testing.T) {
	started := make(chan struct{}, 1)
	result := make(chan error, 1)
	q := New(Config{Capacity: 4, Workers: 1, Backpressure: BackpressureReject},
		func(ctx context.Context, _ Task) (bool, time.Duration) {
			started <- struct{}{}
			<-ctx.Done()
			result <- ctx.Err()
			return false, 0
		})
	if err := q.Enqueue(context.Background(), Task{ID: "a", Session: "s"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	<-started
	q.Close()
	q.Wait()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("process ctx err = %v, want context.Canceled", err)
		}
	default:
		t.Fatal("process did not observe ctx cancellation")
	}
}

func TestRetryScheduledAfterCloseSafe(t *testing.T) {
	release := make(chan struct{})
	q := New(Config{Capacity: 2, Workers: 1, Backpressure: BackpressureReject},
		func(context.Context, Task) (bool, time.Duration) {
			<-release
			return true, time.Millisecond
		})
	if err := q.Enqueue(context.Background(), Task{ID: "a", Session: "s"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	// Close 关闭 scheduler 后 worker 才返回 retry：After 应被忽略，不 panic
	q.Close()
	close(release)
	q.Wait()
	time.Sleep(20 * time.Millisecond)
	if m := q.Metrics(); m.Processed != 1 {
		t.Fatalf("Processed = %d, want 1", m.Processed)
	}
}
