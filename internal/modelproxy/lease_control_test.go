package modelproxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func control(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(method, target, strings.NewReader(body)))
	return res
}

// A launcher puts a lease and gets its token, renews it while the session runs, and ends it; the entrance's
// table follows each step. Errors never carry a token.
func TestLeaseControl_PutRenewDelete(t *testing.T) {
	leases := NewLeases()
	h := LeaseControl(leases)
	token, _ := NewLeaseToken()
	res := control(t, h, http.MethodPut, "/v1/leases", `{"session":"`+testSession+`","sandbox":"eng-coding","profile":"coding","token":"`+token+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("put: HTTP %d %s", res.Code, res.Body)
	}
	var put struct {
		Token   string
		Expires time.Time `json:"expires"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &put); err != nil || put.Expires.IsZero() || strings.Contains(res.Body.String(), token) {
		t.Fatalf("put answer %s: %v", res.Body, err)
	}
	put.Token = token
	if l, ok := leases.Lookup(put.Token, time.Now()); !ok || l.Sandbox != "eng-coding" {
		t.Fatalf("the table does not hold the lease: %+v %v", l, ok)
	}
	if res := control(t, h, http.MethodPost, "/v1/leases/renew", `{"token":"`+put.Token+`"}`); res.Code != http.StatusNoContent {
		t.Errorf("renew: HTTP %d %s", res.Code, res.Body)
	}
	if res := control(t, h, http.MethodPost, "/v1/leases/end", `{"token":"`+put.Token+`"}`); res.Code != http.StatusNoContent {
		t.Errorf("delete: HTTP %d", res.Code)
	}
	if _, ok := leases.Lookup(put.Token, time.Now()); ok {
		t.Error("a deleted lease still works")
	}
	if res := control(t, h, http.MethodPost, "/v1/leases/renew", `{"token":"`+put.Token+`"}`); res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), put.Token) {
		t.Errorf("renewing a deleted lease: HTTP %d %s", res.Code, res.Body)
	}
}

// A lease without a session id, or a body that is not one, is refused and nothing is stored.
func TestLeaseControl_RefusesABadLease(t *testing.T) {
	leases := NewLeases()
	h := LeaseControl(leases)
	for _, body := range []string{`{}`, `{"session":"not-an-id"}`, `not json`, `{"session":"` + testSession + `","sandbox":"s","extra":1}`, `{"session":"` + testSession + `","sandbox":"s"}`} {
		if res := control(t, h, http.MethodPut, "/v1/leases", body); res.Code != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d", body, res.Code)
		}
	}
	if len(leases.bySession) != 0 {
		t.Error("a refused lease was stored")
	}
}
