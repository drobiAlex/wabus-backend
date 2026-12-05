package warsawapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wabus/internal/domain"
)

const fakeKey = "SECRET-KEY-123"

func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	msg := err.Error()
	if strings.Contains(msg, fakeKey) || strings.Contains(msg, "apikey=") {
		t.Errorf("error leaks API key or URL: %q", msg)
	}
}

func TestFetchErrorDoesNotLeakKey(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		baseURL := srv.URL
		srv.Close()

		c := New(baseURL, fakeKey, "res")
		_, err := c.Fetch(context.Background(), domain.VehicleType(1))
		assertNoLeak(t, err)
	})

	t.Run("context timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		c := New(srv.URL, fakeKey, "res")
		_, err := c.Fetch(ctx, domain.VehicleType(1))
		assertNoLeak(t, err)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected context.DeadlineExceeded, got %v", err)
		}
	})

	t.Run("invalid base URL", func(t *testing.T) {
		c := New("http://bad host\x7f/", fakeKey, "res")
		_, err := c.Fetch(context.Background(), domain.VehicleType(1))
		assertNoLeak(t, err)
	})
}
