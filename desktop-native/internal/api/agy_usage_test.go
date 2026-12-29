package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAgyUsageQuery(t *testing.T) {
	var gotPath, gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotRawQuery = r.URL.RawQuery
		fmt.Fprint(w, `{"windows":[{"group":"Gemini Models","window":"fiveHour","remaining":77}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	rows, err := c.AgyUsage(context.Background(), "")
	if err != nil || len(rows) != 1 || rows[0].Remaining != 77 {
		t.Fatalf("default: rows=%+v err=%v", rows, err)
	}
	if gotPath != "/api/acp/agy-usage" || gotRawQuery != "" {
		t.Fatalf("default request = %s?%s", gotPath, gotRawQuery)
	}

	rows, err = c.AgyUsage(context.Background(), "agy/acc 2")
	if err != nil || len(rows) != 1 {
		t.Fatalf("provider: rows=%+v err=%v", rows, err)
	}
	if gotPath != "/api/acp/agy-usage" || gotRawQuery != "providerId=agy%2Facc+2" {
		t.Fatalf("provider request = %s?%s", gotPath, gotRawQuery)
	}
}
