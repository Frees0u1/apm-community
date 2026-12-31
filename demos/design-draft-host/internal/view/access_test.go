package view

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var ok = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok"))
})

func do(h http.Handler, host string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = host
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAllowLoginsTable(t *testing.T) {
	h := AllowLogins([]string{"ann@example.test", " Bob@Example.Test "}, ok)
	const tail = "host.tailnet.test"
	cases := []struct {
		name string
		host string
		hdr  map[string]string
		want int
	}{
		{"listed login", tail, map[string]string{loginHeader: "ann@example.test"}, 200},
		{"listed login, case and spaces", tail, map[string]string{loginHeader: "  ANN@example.test "}, 200},
		{"listed login with a spaced entry", tail, map[string]string{loginHeader: "bob@example.test"}, 200},
		{"unlisted login", tail, map[string]string{loginHeader: "eve@example.test"}, 403},
		{"unlisted login on loopback", "127.0.0.1:8792", map[string]string{loginHeader: "eve@example.test"}, 403},
		{"no login, tailnet host", tail, nil, 403},
		{"no login, tailnet host with forwarding", tail, map[string]string{"X-Forwarded-For": "100.64.0.1", "X-Forwarded-Host": tail}, 403},
		{"local, IPv4 with port", "127.0.0.1:8792", nil, 200},
		{"local, localhost", "localhost:8792", nil, 200},
		{"local, localhost no port", "LOCALHOST", nil, 200},
		{"local, IPv6 in brackets", "[::1]:8792", nil, 200},
		{"local, IPv6 bare", "::1", nil, 200},
		{"local, other 127 address", "127.0.0.2:1", nil, 200},
		{"forwarded for, loopback host", "127.0.0.1:8792", map[string]string{"X-Forwarded-For": "100.64.0.1"}, 403},
		{"forwarded host, loopback host", "127.0.0.1:8792", map[string]string{"X-Forwarded-Host": tail}, 403},
		{"Forwarded, loopback host", "127.0.0.1:8792", map[string]string{"Forwarded": "for=1.2.3.4"}, 403},
		{"empty forwarding header, loopback host", "127.0.0.1:8792", map[string]string{"X-Forwarded-For": ""}, 403},
		{"rebinding name", "evil.example.test:8792", nil, 403},
		{"lookalike name", "localhost.evil.test", nil, 403},
		{"empty host", "", nil, 403},
	}
	for _, c := range cases {
		if got := do(h, c.host, c.hdr).Code; got != c.want {
			t.Errorf("%s: status = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestAllowLoginsEmptyListAcceptsAll(t *testing.T) {
	for _, list := range [][]string{nil, {}, {"", "  "}} {
		h := AllowLogins(list, ok)
		for _, c := range []struct {
			host string
			hdr  map[string]string
		}{
			{"host.tailnet.test", nil},
			{"host.tailnet.test", map[string]string{loginHeader: "eve@example.test"}},
			{"127.0.0.1:8792", map[string]string{"X-Forwarded-For": "100.64.0.1"}},
		} {
			if got := do(h, c.host, c.hdr).Code; got != 200 {
				t.Errorf("list %q, host %q: status = %d, want 200", list, c.host, got)
			}
		}
	}
}

func TestAllowLoginsRefusalHoldsNoLogin(t *testing.T) {
	h := AllowLogins([]string{"ann@example.test"}, ok)
	w := do(h, "host.tailnet.test", map[string]string{loginHeader: "eve@example.test"})
	if w.Code != 403 {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	for _, secret := range []string{"eve@example.test", "ann@example.test", "example.test"} {
		if strings.Contains(body, secret) {
			t.Errorf("body holds %q: %q", secret, body)
		}
	}
	for k, v := range w.Header() {
		if strings.Contains(strings.Join(v, ","), "example.test") {
			t.Errorf("header %s holds a login", k)
		}
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("Content-Type = %q", got)
	}
}
