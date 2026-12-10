package push_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/gmlazutin/avito-go-template/internal/gateway/push"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

var _ positions.PushGateway = (*push.Client)(nil)

const (
	acceptedBody   = `{"message_id":"accepted","accepted_at":"2026-12-01T12:00:00Z"}`
	providerSecret = "secret"
)

func TestRequestPosition(t *testing.T) {
	t.Parallel()
	driver, trip := uuid.New(), uuid.New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/push" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var body struct {
			RequestID   string            `json:"request_id"`
			RecipientID uuid.UUID         `json:"recipient_id"`
			Kind        string            `json:"kind"`
			Data        map[string]string `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if _, err := uuid.Parse(body.RequestID); err != nil {
			t.Error(err)
		}
		if body.RecipientID != driver || body.Kind != "REQUEST_POSITION" || body.Data["trip_id"] != trip.String() {
			t.Errorf("invalid payload %+v", body)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, acceptedBody)
	}))
	defer server.Close()
	client, err := push.New(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.RequestPosition(context.Background(), driver, trip); err != nil {
		t.Fatal(err)
	}
}

func TestResponses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		valid  bool
	}{
		{"accepted", 202, acceptedBody, true},
		{"invalid JSON", 202, "{", false},
		{"missing details", 202, "{}", false},
		{"oversized", 202, strings.Repeat("x", 70000), false},
		{"bad request", 400, providerSecret, false},
		{"limited", 429, providerSecret, false},
		{"unavailable", 503, providerSecret, false},
		{"redirect", 302, providerSecret, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client, err := push.New(server.URL, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = client.RequestPosition(context.Background(), uuid.New(), uuid.New())
			if (err == nil) != tc.valid {
				t.Fatalf("unexpected error: %v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("unexpected retry/redirect: %d", calls.Load())
			}
			if err != nil && strings.Contains(err.Error(), providerSecret) {
				t.Fatal("provider details leaked")
			}
			if tc.status != 202 {
				var httpErr *push.HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
					t.Fatalf("expected HTTP error, got %v", err)
				}
			}
		})
	}
}

func TestTimeoutAndCancellation(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	client, err := push.New(server.URL, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	err = client.RequestPosition(context.Background(), uuid.New(), uuid.New())
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("expected timeout, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.RequestPosition(ctx, uuid.New(), uuid.New()); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
}

func TestInvalidConfigAndTransportError(t *testing.T) {
	t.Parallel()
	for _, address := range []string{"", "localhost:8090", "ftp://localhost", "http://localhost?q=1", "http://localhost#fragment"} {
		if _, err := push.New(address, time.Second); err == nil {
			t.Fatalf("accepted %q", address)
		}
	}
	if _, err := push.New("http://localhost", 0); err == nil {
		t.Fatal("accepted zero timeout")
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	client, err := push.New(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	err = client.RequestPosition(context.Background(), uuid.New(), uuid.New())
	var httpErr *push.HTTPError
	if err == nil || errors.As(err, &httpErr) {
		t.Fatalf("expected transport error, got %v", err)
	}
}
