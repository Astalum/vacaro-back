package google

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFreeBusyIncludesAllDayEventsAcrossCalendarsAndPages(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"test-access","token_type":"Bearer","expires_in":3600}`))
		case "/freeBusy":
			_, _ = w.Write([]byte(`{"calendars":{"work@example.com":{"busy":[{"start":"2026-11-18T01:00:00Z","end":"2026-11-18T02:00:00Z"}]},"other":{"busy":[]}}}`))
		case "/calendars/work@example.com/events", "/calendars/other/events":
			pages++
			q := r.URL.Query()
			if r.Method != http.MethodGet || q.Get("singleEvents") != "true" || q.Get("showDeleted") != "false" || q.Get("timeMin") != "2026-11-14T00:00:00Z" || q.Get("timeMax") != "2026-11-20T00:00:00Z" || q.Has("timeZone") {
				t.Errorf("unexpected event query: %s %v", r.Method, q)
			}
			if q.Get("fields") != "timeZone,nextPageToken,items(status,start(date),end(date),attendees(self,responseStatus))" {
				t.Errorf("must request dates without titles or descriptions: %v", q)
			}
			if r.URL.Path == "/calendars/other/events" {
				_, _ = w.Write([]byte(`{"timeZone":"UTC","items":[{"start":{"date":"2026-11-19"},"end":{"date":"2026-11-20"}}]}`))
			} else if q.Get("pageToken") == "next-page" {
				// A recurrence instance with the same date-only representation.
				_, _ = w.Write([]byte(`{"timeZone":"Asia/Tokyo","items":[{"start":{"date":"2026-11-17"},"end":{"date":"2026-11-18"}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"timeZone":"Asia/Tokyo","nextPageToken":"next-page","items":[
					{"start":{"date":"2026-11-15"},"end":{"date":"2026-11-17"},"transparency":"transparent"},
					{"start":{"dateTime":"2026-11-18T03:00:00Z"},"end":{"dateTime":"2026-11-18T04:00:00Z"}},
					{"status":"cancelled","start":{"date":"2026-11-18"},"end":{"date":"2026-11-19"}},
					{"start":{"date":"2026-11-18"},"end":{"date":"2026-11-19"},"attendees":[{"self":true,"responseStatus":"declined"}]}
				]}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := New(Config{ClientID: "test"})
	client.calendarAPIBaseURL = server.URL
	client.calendar.Endpoint.TokenURL = server.URL + "/token"
	start := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	busy, err := client.FreeBusy(t.Context(), "refresh", []string{"work@example.com", "other"}, start, start.AddDate(0, 0, 6), "America/New_York")
	want := [][2]string{
		{"2026-11-18T01:00:00Z", "2026-11-18T02:00:00Z"},
		{"2026-11-14T15:00:00Z", "2026-11-16T15:00:00Z"},
		{"2026-11-16T15:00:00Z", "2026-11-17T15:00:00Z"},
		{"2026-11-19T00:00:00Z", "2026-11-20T00:00:00Z"},
	}
	if err != nil || len(busy) != len(want) || pages != 3 {
		t.Fatalf("busy=%v, error=%v, pages=%d", busy, err, pages)
	}
	for i, interval := range busy {
		if interval.StartAt.Format(time.RFC3339) != want[i][0] || interval.EndAt.Format(time.RFC3339) != want[i][1] || interval.StartAt.Location() != time.UTC {
			t.Errorf("interval %d = %v, want %v", i, interval, want[i])
		}
	}
}

func TestFreeBusyAllDayDSTAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantStart, wantEnd, wantKind string
		status                                   int
	}{
		{"spring DST", `{"timeZone":"America/New_York","items":[{"start":{"date":"2026-03-08"},"end":{"date":"2026-03-09"}}]}`, "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z", "", 200},
		{"clip to window", `{"timeZone":"UTC","items":[{"start":{"date":"2026-03-01"},"end":{"date":"2026-03-20"}}]}`, "2026-03-07T12:00:00Z", "2026-03-10T12:00:00Z", "", 200},
		{"invalid date", `{"timeZone":"UTC","items":[{"start":{"date":"2026-03-99"},"end":{"date":"2026-03-10"}}]}`, "", "", "temporarily_unavailable", 200},
		{"missing end", `{"timeZone":"UTC","items":[{"start":{"date":"2026-03-08"}}]}`, "", "", "temporarily_unavailable", 200},
		{"reversed dates", `{"timeZone":"UTC","items":[{"start":{"date":"2026-03-09"},"end":{"date":"2026-03-08"}}]}`, "", "", "temporarily_unavailable", 200},
		{"invalid timezone", `{"timeZone":"Unknown/Invalid","items":[{"start":{"date":"2026-03-08"},"end":{"date":"2026-03-09"}}]}`, "", "", "temporarily_unavailable", 200},
		{"missing timezone", `{"items":[{"start":{"date":"2026-03-08"},"end":{"date":"2026-03-09"}}]}`, "", "", "temporarily_unavailable", 200},
		{"malformed response", `{`, "", "", "temporarily_unavailable", 200},
		{"permission failure", `{"error":{"message":"private@example.com secret"}}`, "", "", "permission_required", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/token":
					_, _ = w.Write([]byte(`{"access_token":"access","token_type":"Bearer","expires_in":3600}`))
				case "/freeBusy":
					_, _ = w.Write([]byte(`{"calendars":{"primary":{"busy":[{"start":"2026-03-08T12:00:00Z","end":"2026-03-08T13:00:00Z"}]}}}`))
				default:
					// Fail on a later page, after successfully reading an all-day event.
					if tc.wantKind != "" && r.URL.Query().Get("pageToken") == "" {
						_, _ = w.Write([]byte(`{"timeZone":"UTC","nextPageToken":"next","items":[{"start":{"date":"2026-03-08"},"end":{"date":"2026-03-09"}}]}`))
						return
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer server.Close()
			client := New(Config{ClientID: "test"})
			client.calendarAPIBaseURL = server.URL
			client.calendar.Endpoint.TokenURL = server.URL + "/token"
			start := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
			busy, err := client.FreeBusy(t.Context(), "refresh", []string{"primary"}, start, start.AddDate(0, 0, 3), "Asia/Tokyo")
			if tc.wantKind != "" {
				var problem *CalendarError
				if !errors.As(err, &problem) || problem.Kind != tc.wantKind || busy != nil {
					t.Fatalf("partial availability returned: %v, %v", busy, err)
				}
				if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "example.com") {
					t.Fatal("provider details leaked")
				}
			} else if err != nil || len(busy) != 2 || busy[1].StartAt.Format(time.RFC3339) != tc.wantStart || busy[1].EndAt.Format(time.RFC3339) != tc.wantEnd {
				t.Fatalf("busy=%v, error=%v", busy, err)
			}
		})
	}
}
