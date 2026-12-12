package agentloop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/provider"
)

func observerEvents(events ...provider.StreamEvent) <-chan provider.StreamEvent {
	stream := make(chan provider.StreamEvent, len(events))
	for _, event := range events {
		stream <- event
	}
	close(stream)
	return stream
}

func observerMetadata() *provider.SessionExecutionMetadata {
	return &provider.SessionExecutionMetadata{
		FlowID: "flow-1", SessionID: "session-1", Executing: true, ExecutingRunID: "run-1",
		ExecutionAttemptID: "attempt-1", OriginClientID: "client-1", OriginDeviceID: "device-1",
	}
}

func TestAttachContinuesCursorWithoutReplayingSnapshot(t *testing.T) {
	store := NewStore(t.TempDir())
	first := observerEvents(provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{"name": "message", "run_id": "run-1"}})
	second := observerEvents(provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1"}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	snapshots := 0
	err := controller.Attach(ctx, ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{
		OnSnapshot: func(*provider.SessionMessageList) error { snapshots++; return nil },
		OnEvent: func(provider.StreamEvent) error {
			cancel()
			return nil
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected local observer cancellation, got %v", err)
	}
	if len(fake.controlRequests) != 0 {
		t.Fatal("detaching an observer must not cancel the server execution")
	}
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{
		OnSnapshot: func(*provider.SessionMessageList) error { snapshots++; return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if snapshots != 1 {
		t.Fatalf("cursor continuation must not reload a full snapshot: %d", snapshots)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("unexpected attach requests: %#v", fake.requests)
	}
	for _, request := range fake.requests {
		if request.ExecutionMode != provider.ExecutionModeAttach || request.ClientID != "client-1:observer" || request.Input != "" {
			t.Fatalf("unexpected read-only request: %#v", request)
		}
	}
	if fake.requests[0].AfterEventID != "" || fake.requests[1].AfterEventID != "event-1" {
		t.Fatalf("cursor was not continued: %#v", fake.requests)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || state.CleanCloses != 1 {
		t.Fatalf("unexpected closed observer: %#v, %v", state, err)
	}
}

func TestAttachResyncClearsCursorAndReloadsSnapshot(t *testing.T) {
	store := NewStore(t.TempDir())
	first := observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{"name": "message"}},
		provider.StreamEvent{ID: "event-2", Type: provider.EventMessage, Data: map[string]any{"name": "resync_required"}},
	)
	second := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close"}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	snapshots := 0
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{
		OnSnapshot: func(*provider.SessionMessageList) error { snapshots++; return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if snapshots != 2 {
		t.Fatalf("resync must reload the complete snapshot: %d", snapshots)
	}
	if len(fake.requests) != 2 || fake.requests[1].AfterEventID != "" || fake.requests[1].SubscriptionID == "" || fake.requests[1].SubscriptionID == fake.requests[0].SubscriptionID {
		t.Fatalf("resync must reset cursor and subscription: %#v", fake.requests)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || state.ConsecutiveFailures != 0 {
		t.Fatalf("protocol resync must not count as a network failure: %#v, %v", state, err)
	}
}

func TestAttachRejectsToolEvents(t *testing.T) {
	store := NewStore(t.TempDir())
	stream := observerEvents(provider.StreamEvent{Type: provider.EventClientTool, Data: map[string]any{"call_id": "call-1"}})
	fake := &fakeProvider{execution: observerMetadata(), stream: stream}
	controller := NewController(fake, store)
	called := false
	err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{
		OnEvent: func(provider.StreamEvent) error { called = true; return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "禁止") || called {
		t.Fatalf("observer tool event must fail closed: called=%t err=%v", called, err)
	}
	if len(fake.controlRequests) != 0 {
		t.Fatal("observer protocol violation must not control the primary run")
	}
}

func TestAttachFallsBackToPollingAfterRepeatedFailures(t *testing.T) {
	store := NewStore(t.TempDir())
	closed := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close"}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{
		observerEvents(), observerEvents(), observerEvents(), closed,
	}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	polling := 0
	snapshots := 0
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{
		OnSnapshot: func(*provider.SessionMessageList) error { snapshots++; return nil },
		OnStatus: func(status ObserverStatus) error {
			if status.Polling {
				polling++
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if polling != 1 || snapshots != 2 || len(fake.requests) != 4 {
		t.Fatalf("unexpected polling fallback: polling=%d snapshots=%d requests=%d", polling, snapshots, len(fake.requests))
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || state.PollingFallbacks != 1 || state.CleanCloses != 1 {
		t.Fatalf("unexpected observer metrics: %#v, %v", state, err)
	}
}

func TestAttachNetworkFreezeCloseKeepsObserving(t *testing.T) {
	store := NewStore(t.TempDir())
	first := observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{
			"name": "agent_loop_network_freeze_requested", "run_id": "run-1",
			"run_status": "network_freezing", "pause_reason": "network", "requires_user_resume": false,
		}},
		// 冻结收口的 close 不带 run_finished：run 仍存活，观察者不得判定完成
		provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1"}},
	)
	second := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("freeze close must reconnect instead of finishing: %#v", fake.requests)
	}
	for _, request := range fake.requests {
		if request.ExecutionMode != provider.ExecutionModeAttach {
			t.Fatalf("observer must never resume the run: %#v", request)
		}
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || state.NetworkFreezeSeen {
		t.Fatalf("unexpected observer state after final close: %#v, %v", state, err)
	}
	if len(fake.controlRequests) != 0 {
		t.Fatal("observer must not control the primary run")
	}
}

func TestAttachNetworkCheckpointCloseKeepsObserving(t *testing.T) {
	store := NewStore(t.TempDir())
	first := observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{
			"name": "agent_loop_checkpoint_created", "run_id": "run-1", "checkpoint_id": "checkpoint-1",
			"pause_reason": "network", "requires_user_resume": false,
		}},
		provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1"}},
	)
	second := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("network checkpoint close must reconnect instead of finishing: %#v", fake.requests)
	}
}

func TestAttachRunFinishedCloseAfterFreezeKeepsObserving(t *testing.T) {
	store := NewStore(t.TempDir())
	first := observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{
			"name": "agent_loop_network_freeze_requested", "run_id": "run-1",
			"run_status": "network_freezing", "pause_reason": "network", "requires_user_resume": false,
		}},
		// attach 的 run_finished 也可能是旧订阅替换等传输收尾信号，不能覆盖已见冻结事实
		provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}},
	)
	second := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("run_finished close after freeze must reconnect: %#v", fake.requests)
	}
	for _, request := range fake.requests {
		if request.ExecutionMode != provider.ExecutionModeAttach {
			t.Fatalf("observer must never resume the run: %#v", request)
		}
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || state.NetworkFreezeSeen {
		t.Fatalf("unexpected observer state: %#v, %v", state, err)
	}
	if len(fake.controlRequests) != 0 {
		t.Fatal("observer must not control the primary run")
	}
}

func TestAttachUserPauseCloseStillCloses(t *testing.T) {
	store := NewStore(t.TempDir())
	stream := observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{
			"name": "agent_loop_checkpoint_created", "run_id": "run-1", "checkpoint_id": "checkpoint-1",
			"pause_reason": "user", "requires_user_resume": true,
		}},
		provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1"}},
	)
	fake := &fakeProvider{execution: observerMetadata(), stream: stream}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("user pause close must keep terminal semantics: %#v", fake.requests)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || state.NetworkFreezeSeen {
		t.Fatalf("unexpected observer state: %#v, %v", state, err)
	}
}

func observerHeldSnapshotStream(status string) <-chan provider.StreamEvent {
	return observerEvents(
		provider.StreamEvent{Type: provider.EventMessage, Data: map[string]any{
			"name": "run_snapshot", "run_id": "run-1", "run_status": status, "current_event_id": "event-3",
			"checkpoint": map[string]any{"id": "checkpoint-1", "status": status},
		}},
		provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}},
	)
}

func observerHeldExecution(status string) *provider.SessionExecutionMetadata {
	return &provider.SessionExecutionMetadata{
		FlowID: "flow-1", SessionID: "session-1", Executing: false, RunStatus: status,
	}
}

func observerFreezeCloseStream() <-chan provider.StreamEvent {
	return observerEvents(
		provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{
			"name": "agent_loop_network_freeze_requested", "run_id": "run-1", "run_status": "network_freezing",
		}},
		provider.StreamEvent{ID: "event-2", Type: provider.EventClose, Data: map[string]any{"name": "close", "run_id": "run-1", "run_finished": true}},
	)
}

func TestAttachReconnectKeepsObservingWhileHeld(t *testing.T) {
	for _, test := range []struct{ status, reason string }{
		{"network_freezing", ObserverHoldNetwork},
		{"ready", ObserverHoldNetwork},
		{"waiting", ObserverHoldWaiting},
		{"resuming", ObserverHoldResuming},
	} {
		t.Run(test.status, func(t *testing.T) {
			store := NewStore(t.TempDir())
			held := observerHeldSnapshotStream(test.status)
			fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{observerEvents(), held, held, held}}
			controller := NewController(fake, store)
			ctx, cancel := context.WithCancel(context.Background())
			controller.Sleep = func(ctx context.Context, _ time.Duration) error {
				if len(fake.requests) >= 3 {
					cancel()
				}
				return ctx.Err()
			}
			var holds []string
			err := controller.Attach(ctx, ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{
				OnHold: func(reason string) error { holds = append(holds, reason); return nil },
			})
			if !errors.Is(err, context.Canceled) || len(fake.requests) < 3 {
				t.Fatalf("held run must keep reconnecting: requests=%d err=%v", len(fake.requests), err)
			}
			if len(holds) != 1 || holds[0] != test.reason {
				t.Fatalf("hold must be reported once per hold: %v", holds)
			}
			for _, request := range fake.requests {
				if request.ExecutionMode != provider.ExecutionModeAttach {
					t.Fatalf("observer must never resume the run: %#v", request)
				}
			}
		})
	}
}

func TestAttachReconnectClosesAfterUserPause(t *testing.T) {
	store := NewStore(t.TempDir())
	paused := observerHeldSnapshotStream("paused")
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{
		observerEvents(), paused, paused,
	}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{}); err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || len(fake.requests) != 2 {
		t.Fatalf("user pause must still close the observer: requests=%d state=%#v err=%v", len(fake.requests), state, err)
	}
}

func TestAttachPollingKeepsObservingWhileHeld(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata := observerMetadata()
	fake := &fakeProvider{execution: metadata, streams: []<-chan provider.StreamEvent{
		observerFreezeCloseStream(), observerEvents(), observerEvents(), observerEvents(), observerEvents(), observerEvents(),
	}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error {
		if len(fake.requests) >= 6 {
			metadata.RunStatus = "completed"
		}
		return nil
	}
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{
		OnEvent: func(event provider.StreamEvent) error {
			if event.Type == provider.EventClose {
				*metadata = *observerHeldExecution("ready")
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || !state.Closed || state.PollingFallbacks < 3 {
		t.Fatalf("held run must be polled until it really ends: %#v %v", state, err)
	}
}

func TestAttachFreshAttachOnHeldSession(t *testing.T) {
	store := NewStore(t.TempDir())
	held := observerHeldSnapshotStream("ready")
	fake := &fakeProvider{
		execution: observerHeldExecution("ready"),
		messages:  &provider.SessionMessageList{Items: []provider.SessionMessage{{ID: "message-1", RunID: "run-1"}}},
		streams:   []<-chan provider.StreamEvent{held, held, held},
	}
	controller := NewController(fake, store)
	ctx, cancel := context.WithCancel(context.Background())
	controller.Sleep = func(context.Context, time.Duration) error {
		if len(fake.requests) >= 2 {
			cancel()
		}
		return nil
	}
	err := controller.Attach(ctx, ObserverRequest{SessionID: "session-1", ClientID: "client-1"}, ObserverHandlers{})
	if !errors.Is(err, context.Canceled) || len(fake.requests) < 2 {
		t.Fatalf("held run must be located and observed: requests=%d err=%v", len(fake.requests), err)
	}
	if fake.requests[0].RunID != "run-1" {
		t.Fatalf("held run must be located from the latest message: %#v", fake.requests[0])
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || state.Closed {
		t.Fatalf("held run must not be reported as finished: %#v %v", state, err)
	}
}

func TestAttachStableConnectionResetsFailures(t *testing.T) {
	store := NewStore(t.TempDir())
	now := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	first := observerEvents(provider.StreamEvent{ID: "event-1", Type: provider.EventMessage, Data: map[string]any{"name": "message"}})
	second := observerEvents(provider.StreamEvent{Type: provider.EventClose, Data: map[string]any{"name": "close"}})
	fake := &fakeProvider{execution: observerMetadata(), streams: []<-chan provider.StreamEvent{first, second}}
	controller := NewController(fake, store)
	controller.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := controller.Attach(context.Background(), ObserverRequest{SessionID: "session-1"}, ObserverHandlers{
		OnEvent: func(provider.StreamEvent) error {
			now = now.Add(ObserverStableConnection + time.Second)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadObserver("session-1")
	if err != nil || state.StableConnections != 1 || state.ConsecutiveFailures != 0 {
		t.Fatalf("stable connection must reset failures: %#v, %v", state, err)
	}
}
