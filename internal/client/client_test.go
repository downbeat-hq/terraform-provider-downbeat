package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestErrorsAndRetries(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer dbk_test" {
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/checks/flaky":
			if gets.Add(1) < 2 {
				w.WriteHeader(502)
				return
			}
			_ = json.NewEncoder(w).Encode(Check{ID: "flaky", Name: "n"})
		case "GET /api/v1/checks/gone":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"check not found"}`))
		case "POST /api/v1/checks":
			w.WriteHeader(500) // never retried: it may have made the check
		}
	}))
	defer srv.Close()
	c := New(srv.URL+"/", "dbk_test", "test")
	ctx := context.Background()

	ch, err := c.GetCheck(ctx, "flaky")
	if err != nil || ch.ID != "flaky" {
		t.Fatalf("retried GET: %v %v", ch, err)
	}
	_, err = c.GetCheck(ctx, "gone")
	if !IsNotFound(err) || err.Error() != "downbeat API: 404 Not Found: check not found" {
		t.Fatalf("404: %v", err)
	}
	if _, err = c.CreateCheck(ctx, NewCheck{Name: "x"}); err == nil || IsNotFound(err) {
		t.Fatalf("POST 500: %v", err)
	}
	if _, err = New(srv.URL, "wrong", "").Me(ctx); err == nil {
		t.Fatal("bad key accepted")
	}
}
