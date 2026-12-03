package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStaticPagesRequireLogin(t *testing.T) {
	e := testEngine(t)
	_ = e.store.update(func(s *State) error {
		s.Sessions[digest("web-session")] = Session{Expires: now() + 14*86400000, CSRF: "csrf"}
		s.Sessions[digest("stale-session")] = Session{Expires: now() - 1000, CSRF: "csrf"}
		return nil
	})
	h := (&App{engine: e, attempts: map[string]throttle{}}).handler()

	for _, tc := range []struct {
		name, path, cookie, accept string
		want                       int
	}{
		{"login screen is public", "/", "", "text/html", 200},
		{"login assets are public", "/app.js", "", "*/*", 200},
		{"guide needs a session", "/integration-guide.html", "", "text/html", 302},
		{"diagnostics needs a session", "/diagnostics.html", "", "text/html", 302},
		{"guide assets need a session", "/diagnostics.js", "", "*/*", 401},
		{"traversal does not bypass", "/foo/../integration-guide.html", "", "text/html", 302},
		{"expired session is no session", "/integration-guide.html", "stale-session", "text/html", 302},
		{"session opens the guide", "/integration-guide.html", "web-session", "text/html", 200},
		{"session opens diagnostics", "/diagnostics.html", "web-session", "text/html", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.path, nil)
			req.Header.Set("Accept", tc.accept)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "pln_session", Value: tc.cookie})
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s: got %d, want %d", tc.path, tc.cookie, rec.Code, tc.want)
			}
			if tc.want == 302 && rec.Header().Get("Location") != "/" {
				t.Fatalf("redirect target %q, want /", rec.Header().Get("Location"))
			}
		})
	}
}
