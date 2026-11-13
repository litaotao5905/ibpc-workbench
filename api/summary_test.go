package api

import (
	"net/http"
	"testing"
)

func TestConversationSummaryRoute(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()
	h.assumeUser = nil
	admin := mockAdminCookie(t, mux)
	const path = "/api/conversations/missing/summary"
	cases := []struct {
		method, body string
		cookie       *http.Cookie
		want         int
	}{
		{http.MethodPost, `{"action":"generate"}`, nil, http.StatusUnauthorized},
		{http.MethodGet, "", admin, http.StatusMethodNotAllowed},
		{http.MethodPost, `{"action":"unknown"}`, admin, http.StatusBadRequest},
		{http.MethodPost, `{"action":"generate"}`, admin, http.StatusNotFound},
	}
	for _, test := range cases {
		w := do(mux, test.method, path, test.body, test.cookie)
		if w.Code != test.want {
			t.Errorf("%s %s got %d, want %d: %s", test.method, test.body, w.Code, test.want, w.Body)
		}
	}
}
