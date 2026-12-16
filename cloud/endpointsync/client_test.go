package endpointsync

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	errorv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/error/v1"
	servicev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/controltower/v1"
	gobreaker "github.com/sony/gobreaker/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/safedep/dry/usefulerror"
)

func newTestClient(t *testing.T, transport EventTransport, opts ...SyncOption) *SyncClient {
	t.Helper()
	opts = append([]SyncOption{WithWALPath(filepath.Join(t.TempDir(), "test-sync.db"))}, opts...)
	client, err := NewSyncClient("test-tool", "1.0.0", transport,
		NewEndpointIdentityResolver(WithEndpointID("test-endpoint")),
		opts...,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestNewSyncClient(t *testing.T) {
	t.Run("missing transport returns error", func(t *testing.T) {
		_, err := NewSyncClient("test", "1.0.0", nil,
			NewEndpointIdentityResolver(WithEndpointID("ep")),
			WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		)
		assert.ErrorIs(t, err, ErrMissingTransport)
	})

	t.Run("missing identity returns error", func(t *testing.T) {
		_, err := NewSyncClient("test", "1.0.0", &mockTransport{}, nil,
			WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		)
		assert.ErrorIs(t, err, ErrMissingIdentity)
	})

	t.Run("valid config creates client", func(t *testing.T) {
		client := newTestClient(t, &mockTransport{})
		assert.NotNil(t, client)
	})
}

func TestNewEventEmitterClient(t *testing.T) {
	t.Run("valid config creates client without transport or identity", func(t *testing.T) {
		client, err := NewEventEmitterClient("test-tool", "1.0.0",
			WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		)
		require.NoError(t, err)
		require.NotNil(t, client)
		require.NoError(t, client.Close())
	})

	t.Run("invalid tool name returns error", func(t *testing.T) {
		_, err := NewEventEmitterClient("../test", "1.0.0",
			WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "endpointsync: invalid tool name")
	})

	t.Run("empty tool version returns error", func(t *testing.T) {
		_, err := NewEventEmitterClient("test-tool", "",
			WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "endpointsync: tool version is required")
	})
}

func TestNewEvent(t *testing.T) {
	client := newTestClient(t, &mockTransport{})

	event, err := client.NewEvent()
	require.NoError(t, err)

	assert.NotEmpty(t, event.GetEventId())
	assert.Equal(t, "test-tool", event.GetToolName())
	assert.Equal(t, "1.0.0", event.GetToolVersion())
	assert.NotNil(t, event.GetTimestamp())

	event2, _ := client.NewEvent()
	assert.NotEqual(t, event.GetEventId(), event2.GetEventId())
}

func TestEventEmitterClientNewEvent(t *testing.T) {
	client, err := NewEventEmitterClient("test-tool", "1.0.0",
		WithWALPath(filepath.Join(t.TempDir(), "test.db")),
	)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	event, err := client.NewEvent()
	require.NoError(t, err)

	assert.NotEmpty(t, event.GetEventId())
	assert.Equal(t, "test-tool", event.GetToolName())
	assert.Equal(t, "1.0.0", event.GetToolVersion())
	assert.NotNil(t, event.GetTimestamp())

	event2, err := client.NewEvent()
	require.NoError(t, err)
	assert.NotEqual(t, event.GetEventId(), event2.GetEventId())
}

func TestEventEmitterClientEmitPersistsToWAL(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "test.db")
	emitter, err := NewEventEmitterClient("test-tool", "1.0.0", WithWALPath(walPath))
	require.NoError(t, err)

	event, err := emitter.NewEvent()
	require.NoError(t, err)
	event.PmgEvent = &controltowerv1.PmgEvent{
		EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
		SessionSummary: &controltowerv1.PmgSessionSummary{
			TotalAnalyzed: 1,
		},
	}
	require.NoError(t, emitter.Emit(context.Background(), event))
	require.NoError(t, emitter.Close())

	var uploaded []*servicev1.ToolEvent
	transport := &mockTransport{
		sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
			uploaded = append(uploaded, req.GetEvents()...)
			ids := make([]string, 0, len(req.GetEvents()))
			for _, e := range req.GetEvents() {
				ids = append(ids, e.GetEventId())
			}
			return &servicev1.SyncEventsResponse{ConfirmedEventIds: ids}, nil
		},
	}

	syncClient, err := NewSyncClient("test-tool", "1.0.0", transport,
		NewEndpointIdentityResolver(WithEndpointID("test-endpoint")),
		WithWALPath(walPath),
	)
	require.NoError(t, err)
	defer func() { _ = syncClient.Close() }()

	synced, err := syncClient.Sync(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, synced)
	require.Len(t, uploaded, 1)
	assert.Equal(t, event.GetEventId(), uploaded[0].GetEventId())
}

func TestEmitAndSync(t *testing.T) {
	t.Run("emit persists to WAL", func(t *testing.T) {
		client := newTestClient(t, &mockTransport{})

		event, _ := client.NewEvent()
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{
				TotalAnalyzed: 10,
			},
		}

		err := client.Emit(context.Background(), event)
		assert.NoError(t, err)
	})

	t.Run("sync delivers events", func(t *testing.T) {
		var received *servicev1.SyncEventsRequest
		transport := &mockTransport{
			sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
				received = req
				ids := make([]string, len(req.GetEvents()))
				for i, e := range req.GetEvents() {
					ids[i] = e.GetEventId()
				}
				return &servicev1.SyncEventsResponse{
					ConfirmedEventIds: ids,
				}, nil
			},
		}

		client := newTestClient(t, transport)

		event, _ := client.NewEvent()
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{
				TotalAnalyzed: 5,
			},
		}
		event.InvocationId = "inv-123"

		require.NoError(t, client.Emit(context.Background(), event))

		synced, err := client.Sync(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, synced)

		require.NotNil(t, received)
		assert.Equal(t, "test-endpoint", received.GetEndpoint().GetIdentifier())
		assert.Len(t, received.GetEvents(), 1)
		assert.Equal(t, "inv-123", received.GetEvents()[0].GetInvocationId())
	})

	t.Run("sync with empty WAL returns zero", func(t *testing.T) {
		client := newTestClient(t, &mockTransport{})
		synced, err := client.Sync(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 0, synced)
	})

	t.Run("sync respects context cancellation", func(t *testing.T) {
		transport := &mockTransport{
			sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
				return nil, fmt.Errorf("should not be called")
			},
		}

		client := newTestClient(t, transport)

		event, _ := client.NewEvent()
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_ERROR,
			Error:     &controltowerv1.PmgError{ErrorType: "test"},
		}
		require.NoError(t, client.Emit(context.Background(), event))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := client.Sync(ctx)
		assert.Error(t, err)
	})
}

func emitSessionSummaries(t *testing.T, client *SyncClient, n int) {
	t.Helper()
	for i := range n {
		event, err := client.NewEvent()
		require.NoError(t, err)
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{TotalAnalyzed: uint32(i)},
		}
		require.NoError(t, client.Emit(context.Background(), event))
	}
}

// failFirstSend fails every event of the first request with code, and
// confirms every event of a later request.
func failFirstSend(code servicev1.EventErrorCode, sent *[][]string) *mockTransport {
	return &mockTransport{
		sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
			ids := make([]string, len(req.GetEvents()))
			for i, e := range req.GetEvents() {
				ids[i] = e.GetEventId()
			}
			*sent = append(*sent, ids)
			if len(*sent) > 1 {
				return &servicev1.SyncEventsResponse{ConfirmedEventIds: ids}, nil
			}
			failed := make([]*servicev1.EventError, len(ids))
			for i, id := range ids {
				failed[i] = &servicev1.EventError{EventId: id, ErrorCode: code, Message: "rejected"}
			}
			return &servicev1.SyncEventsResponse{FailedEvents: failed}, nil
		},
	}
}

func TestSyncFailedEvents(t *testing.T) {
	cases := []struct {
		name        string
		code        servicev1.EventErrorCode
		wantPending bool
	}{
		{"unspecified is dropped", servicev1.EventErrorCode_EVENT_ERROR_CODE_UNSPECIFIED, false},
		{"duplicate is dropped", servicev1.EventErrorCode_EVENT_ERROR_CODE_DUPLICATE, false},
		{"invalid payload is dropped", servicev1.EventErrorCode_EVENT_ERROR_CODE_INVALID_PAYLOAD, false},
		{"unknown code is dropped", servicev1.EventErrorCode(999), false},
		{"quota exceeded stays pending", servicev1.EventErrorCode_EVENT_ERROR_CODE_QUOTA_EXCEEDED, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sent [][]string
			client := newTestClient(t, failFirstSend(tc.code, &sent))
			emitSessionSummaries(t, client, 1)

			synced, err := client.Sync(context.Background())
			require.NoError(t, err)
			assert.Equal(t, 0, synced)
			require.Len(t, sent, 1)

			synced, err = client.Sync(context.Background())
			require.NoError(t, err)
			if tc.wantPending {
				assert.Equal(t, 1, synced)
				assert.Len(t, sent, 2)
			} else {
				assert.Equal(t, 0, synced)
				assert.Len(t, sent, 1)
			}
		})
	}
}

func TestSyncDrainAfterFailedBatch(t *testing.T) {
	cases := []struct {
		name       string
		code       servicev1.EventErrorCode
		wantSynced int
		wantSends  int
	}{
		{"unspecified batch does not block later events", servicev1.EventErrorCode_EVENT_ERROR_CODE_UNSPECIFIED, 2, 2},
		{"quota exceeded batch stops the drain", servicev1.EventErrorCode_EVENT_ERROR_CODE_QUOTA_EXCEEDED, 0, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sent [][]string
			client := newTestClient(t, failFirstSend(tc.code, &sent), WithBatchSize(2))
			emitSessionSummaries(t, client, 4)

			synced, err := client.Sync(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.wantSynced, synced)
			require.Len(t, sent, tc.wantSends)
			if tc.wantSends > 1 {
				assert.NotElementsMatch(t, sent[0], sent[1])
			}
		})
	}
}

// switchTransport fails every Send with fail while fail is set, and
// confirms every event otherwise.
type switchTransport struct {
	mockTransport
	fail  error
	sends int
}

func newSwitchTransport(fail error) *switchTransport {
	st := &switchTransport{fail: fail}
	st.sendFunc = func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
		st.sends++
		if st.fail != nil {
			return nil, st.fail
		}
		ids := make([]string, len(req.GetEvents()))
		for i, e := range req.GetEvents() {
			ids[i] = e.GetEventId()
		}
		return &servicev1.SyncEventsResponse{ConfirmedEventIds: ids}, nil
	}
	return st
}

func entitlementDenial() error {
	return usefulerror.NewStatus(codes.PermissionDenied, "no entitlement").
		WithReason(errorv1.ErrorReason_ERROR_REASON_ENTITLEMENT_NOT_AVAILABLE).Err()
}

// An expired subscription fails every SyncEvents RPC. Kept events would fill
// the log until Emit returns ErrWALFull, so the client drops them. Any other
// RPC error keeps them for the next Sync.
func TestSyncAfterAnRPCError(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantDropped bool
	}{
		{name: "entitlement denial drops every pending event", err: entitlementDenial(), wantDropped: true},
		{name: "plain PermissionDenied keeps the events", err: status.Error(codes.PermissionDenied, "no role")},
		{
			name: "PermissionDenied with another reason keeps the events",
			err: usefulerror.NewStatus(codes.PermissionDenied, "quota").
				WithReason(errorv1.ErrorReason_ERROR_REASON_QUOTA_EXCEEDED).Err(),
		},
		{name: "Unavailable keeps the events", err: status.Error(codes.Unavailable, "down")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := newSwitchTransport(tc.err)
			client := newTestClient(t, transport, WithBatchSize(2))
			emitSessionSummaries(t, client, 5)

			synced, err := client.Sync(context.Background())
			require.Error(t, err)
			assert.Equal(t, 0, synced)
			assert.Equal(t, 1, transport.sends)
			if tc.wantDropped {
				require.ErrorIs(t, err, ErrNotEntitled)
				assert.Contains(t, err.Error(), "5 pending events dropped")
			} else {
				require.NotErrorIs(t, err, ErrNotEntitled)
			}
			requirePendingCountInvariant(t, client.eventWriter)

			transport.fail = nil
			synced, err = client.Sync(context.Background())
			require.NoError(t, err)
			if tc.wantDropped {
				assert.Equal(t, 0, synced)
				assert.Equal(t, 1, transport.sends)
			} else {
				assert.Equal(t, 5, synced)
			}
			requirePendingCountInvariant(t, client.eventWriter)
		})
	}
}

// The breaker opens after five failed calls in a row. An entitlement denial
// is an answer of a healthy server, so it must not open the breaker and hold
// back the events of a renewed subscription.
func TestSyncBreakerAfterRPCErrors(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantOpen bool
	}{
		{name: "entitlement denials do not open the breaker", err: entitlementDenial()},
		{name: "Unavailable opens the breaker", err: status.Error(codes.Unavailable, "down"), wantOpen: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := newSwitchTransport(tc.err)
			client := newTestClient(t, transport)
			for range 6 {
				emitSessionSummaries(t, client, 1)
				_, err := client.Sync(context.Background())
				require.Error(t, err)
			}

			transport.fail = nil
			emitSessionSummaries(t, client, 1)
			synced, err := client.Sync(context.Background())
			if tc.wantOpen {
				require.ErrorIs(t, err, gobreaker.ErrOpenState)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, synced)
		})
	}
}

func TestSyncMixedResults(t *testing.T) {
	t.Run("mix of confirmed and dropped events", func(t *testing.T) {
		transport := &mockTransport{
			sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
				events := req.GetEvents()
				// Confirm first, reject second as duplicate.
				return &servicev1.SyncEventsResponse{
					ConfirmedEventIds: []string{events[0].GetEventId()},
					FailedEvents: []*servicev1.EventError{
						{
							EventId:   events[1].GetEventId(),
							ErrorCode: servicev1.EventErrorCode_EVENT_ERROR_CODE_DUPLICATE,
							Message:   "duplicate",
						},
					},
				}, nil
			},
		}

		client := newTestClient(t, transport)

		for i := 0; i < 2; i++ {
			event, _ := client.NewEvent()
			event.PmgEvent = &controltowerv1.PmgEvent{
				EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
				SessionSummary: &controltowerv1.PmgSessionSummary{TotalAnalyzed: uint32(i)},
			}
			require.NoError(t, client.Emit(context.Background(), event))
		}

		synced, err := client.Sync(context.Background())
		require.NoError(t, err)
		// Only confirmed event counts toward synced.
		assert.Equal(t, 1, synced)

		// WAL must be empty after: both events resolved.
		synced, err = client.Sync(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 0, synced)
	})
}

func TestSyncCorruptedEvents(t *testing.T) {
	t.Run("corrupted WAL entries are dropped and do not block sync", func(t *testing.T) {
		var received *servicev1.SyncEventsRequest
		transport := &mockTransport{
			sendFunc: func(ctx context.Context, req *servicev1.SyncEventsRequest) (*servicev1.SyncEventsResponse, error) {
				received = req
				ids := make([]string, len(req.GetEvents()))
				for i, e := range req.GetEvents() {
					ids[i] = e.GetEventId()
				}
				return &servicev1.SyncEventsResponse{ConfirmedEventIds: ids}, nil
			},
		}

		client := newTestClient(t, transport)

		// Insert a corrupted event directly into the WAL (invalid proto bytes).
		err := client.store.insert("corrupted-event-id", []byte("not-valid-proto"))
		require.NoError(t, err)

		// Insert a valid event via Emit.
		good, _ := client.NewEvent()
		good.PmgEvent = &controltowerv1.PmgEvent{
			EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{TotalAnalyzed: 5},
		}
		require.NoError(t, client.Emit(context.Background(), good))

		synced, err := client.Sync(context.Background())
		require.NoError(t, err)
		// Only the good event is counted as synced.
		assert.Equal(t, 1, synced)

		// The server should have received exactly the good event.
		require.NotNil(t, received)
		assert.Len(t, received.GetEvents(), 1)
		assert.Equal(t, good.GetEventId(), received.GetEvents()[0].GetEventId())

		// Third sync: both events are gone, WAL is empty.
		synced, err = client.Sync(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 0, synced)
	})
}

func TestWithBatchSizeCap(t *testing.T) {
	t.Run("batch size above 100 is capped at 100", func(t *testing.T) {
		cfg := defaultSyncConfig("test")
		WithBatchSize(200)(cfg)
		assert.Equal(t, maxBatchSize, cfg.batchSize)
	})

	t.Run("batch size of 100 is accepted as-is", func(t *testing.T) {
		cfg := defaultSyncConfig("test")
		WithBatchSize(100)(cfg)
		assert.Equal(t, 100, cfg.batchSize)
	})

	t.Run("batch size below 100 is accepted as-is", func(t *testing.T) {
		cfg := defaultSyncConfig("test")
		WithBatchSize(10)(cfg)
		assert.Equal(t, 10, cfg.batchSize)
	})

	t.Run("batch size of zero is ignored", func(t *testing.T) {
		cfg := defaultSyncConfig("test")
		WithBatchSize(0)(cfg)
		assert.Equal(t, maxBatchSize, cfg.batchSize)
	})
}

func TestWALMarkDeliveredIdempotent(t *testing.T) {
	t.Run("pending count does not drift on double delivery", func(t *testing.T) {
		w, err := openWAL(filepath.Join(t.TempDir(), "test.db"))
		require.NoError(t, err)
		defer func() { _ = w.close() }()

		w.maxPending = 5
		require.NoError(t, w.insert("evt-1", []byte("p")))
		require.NoError(t, w.insert("evt-2", []byte("p")))

		// Mark evt-1 as delivered twice.
		delivered, err := w.markDelivered([]string{"evt-1"})
		require.NoError(t, err)
		assert.Equal(t, 1, delivered)

		delivered, err = w.markDelivered([]string{"evt-1"}) // already delivered
		require.NoError(t, err)
		assert.Equal(t, 0, delivered)

		// Now pending should be 1 (only evt-2).
		// If the count drifted to -1, inserting 5 more would incorrectly succeed.
		for i := 3; i <= 5; i++ {
			require.NoError(t, w.insert(fmt.Sprintf("evt-%d", i), []byte("p")))
		}

		// At this point: evt-2, evt-3, evt-4, evt-5 are pending (4 total).
		// maxPending=5, so one more should succeed.
		require.NoError(t, w.insert("evt-6", []byte("p")))

		// Now we are at capacity (5 pending).
		err = w.insert("evt-7", []byte("p"))
		assert.ErrorIs(t, err, ErrWALFull)
	})
}

func TestEmitWALFull(t *testing.T) {
	client, err := NewSyncClient("test", "1.0.0", &mockTransport{},
		NewEndpointIdentityResolver(WithEndpointID("ep")),
		WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		WithMaxPending(2),
	)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	for i := 0; i < 2; i++ {
		event, _ := client.NewEvent()
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{},
		}
		require.NoError(t, client.Emit(context.Background(), event))
	}

	event, _ := client.NewEvent()
	event.PmgEvent = &controltowerv1.PmgEvent{
		EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
		SessionSummary: &controltowerv1.PmgSessionSummary{},
	}
	err = client.Emit(context.Background(), event)
	assert.ErrorIs(t, err, ErrWALFull)
}

func TestEventEmitterClientEmitWALFull(t *testing.T) {
	client, err := NewEventEmitterClient("test", "1.0.0",
		WithWALPath(filepath.Join(t.TempDir(), "test.db")),
		WithMaxPending(2),
	)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	for i := 0; i < 2; i++ {
		event, err := client.NewEvent()
		require.NoError(t, err)
		event.PmgEvent = &controltowerv1.PmgEvent{
			EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
			SessionSummary: &controltowerv1.PmgSessionSummary{},
		}
		require.NoError(t, client.Emit(context.Background(), event))
	}

	event, err := client.NewEvent()
	require.NoError(t, err)
	event.PmgEvent = &controltowerv1.PmgEvent{
		EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
		SessionSummary: &controltowerv1.PmgSessionSummary{},
	}
	err = client.Emit(context.Background(), event)
	assert.ErrorIs(t, err, ErrWALFull)
}
