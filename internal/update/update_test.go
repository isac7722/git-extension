package update

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAvailableCachesFirstLookup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		current string
		want    bool
	}{
		{"new release", 200, "2.0.0", true},
		{"current release", 200, "2.1.0", false},
		{"offline", 0, "2.0.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			calls := 0
			client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if tc.status == 0 {
					return nil, fmt.Errorf("offline")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v2.1.0"}`))}, nil
			})}
			for range 2 {
				if _, ok := available(tc.current, client); ok != tc.want {
					t.Fatalf("available = %v, want %v", ok, tc.want)
				}
			}
			if calls != 1 {
				t.Fatalf("made %d release requests, want 1", calls)
			}
		})
	}
}
