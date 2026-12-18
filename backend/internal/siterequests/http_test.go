package siterequests

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	cases := []struct{ xff, remote, want string }{
		{"", "10.0.0.5:1234", "10.0.0.5"},
		{"84.54.70.1, 172.18.0.1", "172.18.0.1", "84.54.70.1"},
		{"1.2.3.4, 84.54.70.1, 172.18.0.1", "172.18.0.1", "84.54.70.1"},
		{"garbage, 127.0.0.1", "127.0.0.1:80", "127.0.0.1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r); got != c.want {
			t.Errorf("clientIP(%q, %q) = %q, want %q", c.xff, c.remote, got, c.want)
		}
	}
}
