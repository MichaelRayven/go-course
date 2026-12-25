package finish_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	api "github.com/MichaelRayven/go-course/internal/generated"
	"github.com/MichaelRayven/go-course/internal/http/trip/finish"
	finishuc "github.com/MichaelRayven/go-course/internal/usecase/trip/finish"
)

var (
	tripID     = uuid.UUID{15: 0xaa}
	finishedAt = time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC)
)

func setup(t *testing.T) (*finish.Handler, *Mockusecase) {
	t.Helper()

	uc := NewMockusecase(gomock.NewController(t))
	return finish.New(uc, slog.New(slog.DiscardHandler)), uc
}

func serve(h *finish.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/trips/"+tripID.String()+"/finish", http.NoBody)
	rec := httptest.NewRecorder()
	h.FinishTrip(rec, req, tripID)
	return rec
}

func TestFinishTrip(t *testing.T) {
	h, uc := setup(t)
	uc.EXPECT().Execute(gomock.Any(), tripID).Return(&trip.Trip{
		ID:         tripID,
		UserID:     uuid.UUID{15: 1},
		DriverID:   uuid.UUID{15: 2},
		StartPoint: trip.Coordinates{Latitude: 10, Longitude: 20},
		EndPoint:   trip.Coordinates{Latitude: 30, Longitude: 40},
		Price:      100,
		Status:     trip.StatusCompleted,
		StartedAt:  time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
		FinishedAt: &finishedAt,
	}, nil)

	rec := serve(h)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}

	var got api.Trip
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if got.Id != tripID || got.Status != api.Completed ||
		got.FinishedAt == nil || !got.FinishedAt.Equal(finishedAt) ||
		got.StartPoint != (api.Coordinates{Latitude: 10, Longitude: 20}) ||
		got.EndPoint != (api.Coordinates{Latitude: 30, Longitude: 40}) {
		t.Errorf("body = %+v", got)
	}
}

func TestFinishTripErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"not found", trip.ErrTripNotFound, http.StatusNotFound, "trip_not_found"},
		{"already completed", trip.ErrTripCompleted, http.StatusConflict, "trip_completed"},
		{"internal error", errors.New("pq: secret details"), http.StatusInternalServerError, "internal_error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, uc := setup(t)
			uc.EXPECT().Execute(gomock.Any(), tripID).Return(nil, tt.err)

			rec := serve(h)

			assertProblem(t, rec, tt.wantStatus, tt.wantCode)
		})
	}
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()

	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, wantStatus, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}
	if strings.Contains(rec.Body.String(), "pq") || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("internal details leaked: %s", rec.Body)
	}

	var p api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if p.Code != wantCode {
		t.Errorf("code = %q, want %q", p.Code, wantCode)
	}
}

type stubFinishRepo struct {
	tr *trip.Trip
}

func (r *stubFinishRepo) Fetch(_ context.Context, _ uuid.UUID) (*trip.Trip, error) {
	cp := *r.tr
	return &cp, nil
}

func (r *stubFinishRepo) Finish(_ context.Context, _ trip.Trip) error {
	return nil
}

func (r *stubFinishRepo) AddStatusHistory(_ context.Context, _ trip.StatusChange) error {
	return nil
}

type stubTx struct{}

func (stubTx) Do(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) }

type stubCounter struct{}

func (stubCounter) Inc(context.Context) {}

type hangingPublisher struct {
	timeout time.Duration
}

func (p hangingPublisher) PublishTripCompleted(ctx context.Context, _ trip.Trip) error {
	pubCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	<-pubCtx.Done()
	return pubCtx.Err()
}

func TestFinishTripReturns200WhenBrokerHangs(t *testing.T) {
	tr, err := trip.New(
		tripID,
		uuid.UUID{15: 1},
		uuid.UUID{15: 2},
		trip.Coordinates{Latitude: 10, Longitude: 20},
		trip.Coordinates{Latitude: 30, Longitude: 40},
		100,
		time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatalf("trip.New: %v", err)
	}

	uc := finishuc.New(
		&stubFinishRepo{tr: tr},
		stubTx{},
		stubCounter{},
		hangingPublisher{timeout: 80 * time.Millisecond},
		slog.New(slog.DiscardHandler),
		func() time.Time { return finishedAt },
	)
	h := finish.New(uc, slog.New(slog.DiscardHandler))

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.FinishTrip(w, r, tripID)
	}))
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("HTTP finish request failed (connection aborted?): %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	var got api.Trip
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode response body: %v", err)
	}
	if got.Id != tripID || got.Status != api.Completed {
		t.Fatalf("unexpected trip in response: %+v", got)
	}
}
