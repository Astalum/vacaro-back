package handler

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/astalum/vacaro-back/internal/auth"
	appmiddleware "github.com/astalum/vacaro-back/internal/middleware"
)

func TestLogoutClearsAllBrowserSessions(t *testing.T) {
	for _, normalSession := range []bool{true, false} {
		name := "normal and response sessions"
		if !normalSession {
			name = "response session after normal session expires"
		}
		t.Run(name, func(t *testing.T) {
			mux, sessions := newAPIRoutesTestServer(t)
			csrf, err := appmiddleware.NewCSRFProtection([]string{"https://vacaro.test"})
			if err != nil {
				t.Fatal(err)
			}
			handler := csrf(mux)
			jar, _ := cookiejar.New(nil)
			base, _ := url.Parse("https://vacaro.test/")
			initial := httptest.NewRecorder()
			if normalSession {
				if err := sessions.Set(initial, auth.Session{UserID: "user-1", AccountType: "guest", ExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
					t.Fatal(err)
				}
			}
			if err := sessions.SetResponse(initial, auth.Session{UserID: "user-1", AccountType: "response", EventID: "event-1", ExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
				t.Fatal(err)
			}
			jar.SetCookies(base, initial.Result().Cookies())
			do := func(method, path string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, base.String()+path, nil)
				for _, cookie := range jar.Cookies(r.URL) {
					r.AddCookie(cookie)
				}
				r.Header.Set("X-Vacaro-CSRF", "same-origin")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				jar.SetCookies(r.URL, w.Result().Cookies())
				return w
			}
			logout := do(http.MethodDelete, "api/v1/session")
			if logout.Code != http.StatusNoContent {
				t.Fatalf("logout status=%d; body=%s", logout.Code, logout.Body.String())
			}
			if len(logout.Result().Cookies()) != 2 {
				t.Fatalf("logout must expire both session cookies: %v", logout.Result().Cookies())
			}
			for _, path := range []string{"api/v1/me", "api/v1/events/event-1/response-user", "api/v1/events/event-1/my-availability"} {
				if response := do(http.MethodGet, path); response.Code != http.StatusUnauthorized {
					t.Errorf("access after logout: %s = %d", path, response.Code)
				}
			}
			if response := do(http.MethodDelete, "api/v1/session"); response.Code != http.StatusNoContent {
				t.Fatalf("repeated logout status=%d", response.Code)
			}
		})
	}
}

func TestUnauthenticatedLogoutStillRequiresCSRFProtection(t *testing.T) {
	mux, _ := newAPIRoutesTestServer(t)
	csrf, err := appmiddleware.NewCSRFProtection(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, crossOrigin := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodDelete, "https://vacaro.test/api/v1/session", nil)
		if crossOrigin {
			r.Header.Set("X-Vacaro-CSRF", "same-origin")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Origin", "https://untrusted.test")
		}
		w := httptest.NewRecorder()
		csrf(mux).ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Fatalf("unsafe logout was accepted: status=%d cookies=%v", w.Code, w.Result().Cookies())
		}
	}
}
