package app_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// An invitation token sits in the path, so the log of a 500 must not hold the path.
func TestWriteErrorLogsTheRouteAndNotTheTokenInThePath(t *testing.T) {
	records := make(chan slog.Record, 1)
	previous := slog.Default()
	slog.SetDefault(slog.New(recordHandler{slog.DiscardHandler, records}))
	defer slog.SetDefault(previous)

	routes := app.NewRoutes(&app.App{Config: &platform.Config{}})
	routes.Open("POST /invitations/{id}/accept", func(http.ResponseWriter, *http.Request) error {
		return errors.New("database is gone")
	})
	const token = "secret-invitation-token"
	recorder := httptest.NewRecorder()
	routes.Serve(recorder, httptest.NewRequest("POST", "/api/invitations/"+token+"/accept", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", recorder.Code)
	}
	record := <-records
	var line strings.Builder
	line.WriteString(record.Message)
	record.Attrs(func(attr slog.Attr) bool {
		line.WriteString(" " + attr.Key + "=" + attr.Value.String())
		return true
	})
	if strings.Contains(line.String(), token) || !strings.Contains(line.String(), "/invitations/{id}/accept") {
		t.Fatalf("logged %s", line.String())
	}
}
