package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageFrom(t *testing.T) {
	cases := []struct {
		name      string
		query     string
		defLimit  int
		maxLimit  int
		wantPage  int
		wantLimit int
	}{
		{name: "no params", query: "", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "valid", query: "?page=3&limit=10", defLimit: 20, maxLimit: 100, wantPage: 3, wantLimit: 10},
		{name: "page zero", query: "?page=0", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "page negative", query: "?page=-5", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "page non numeric", query: "?page=abc", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "page huge", query: "?page=99999999999999", defLimit: 20, maxLimit: 100, wantPage: maxPage, wantLimit: 20},
		{name: "limit zero", query: "?limit=0", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "limit above max falls back to default", query: "?limit=500", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "limit non numeric", query: "?limit=abc", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
		{name: "limit at max", query: "?limit=10", defLimit: 20, maxLimit: 10, wantPage: 1, wantLimit: 10},
		{name: "limit equals max", query: "?limit=100", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 100},
		{name: "page and limit invalid", query: "?page=0&limit=0", defLimit: 20, maxLimit: 100, wantPage: 1, wantLimit: 20},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/items"+tc.query, nil)

			p := PageFrom(r, tc.defLimit, tc.maxLimit)

			if p.Page != tc.wantPage {
				t.Errorf("Page = %d, want %d", p.Page, tc.wantPage)
			}
			if p.Limit != tc.wantLimit {
				t.Errorf("Limit = %d, want %d", p.Limit, tc.wantLimit)
			}
		})
	}
}

func TestPageOffset(t *testing.T) {
	cases := []struct {
		name string
		page Page
		want int
	}{
		{name: "first page", page: Page{Page: 1, Limit: 20}, want: 0},
		{name: "second page", page: Page{Page: 2, Limit: 20}, want: 20},
		{name: "third page", page: Page{Page: 3, Limit: 10}, want: 20},
		{name: "zero page", page: Page{Page: 0, Limit: 20}, want: 0},
		{name: "negative page", page: Page{Page: -5, Limit: 20}, want: 0},
		{name: "zero limit", page: Page{Page: 3, Limit: 0}, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.page.Offset(); got != tc.want {
				t.Errorf("Offset() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPageFromOffsetNeverOverflows(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/items?page=99999999999999", nil)

	p := PageFrom(r, 20, 100)
	off := p.Offset()

	if off < 0 {
		t.Fatalf("Offset() = %d, want a non-negative offset", off)
	}
	if want := (maxPage - 1) * 20; off != want {
		t.Errorf("Offset() = %d, want %d", off, want)
	}
}

func TestOffsetNeverOverflows(t *testing.T) {
	cases := []struct {
		name string
		page Page
		want int
	}{
		{name: "max page and max limit", page: Page{Page: maxInt, Limit: maxInt}, want: maxInt},
		{name: "max page and one", page: Page{Page: maxInt, Limit: 1}, want: maxInt - 1},
		{name: "one and max limit", page: Page{Page: 1, Limit: maxInt}, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.page.Offset()
			if got != tc.want {
				t.Errorf("Offset() = %d, want %d", got, tc.want)
			}
			if got < 0 {
				t.Errorf("Offset() = %d, want a non-negative offset", got)
			}
		})
	}
}

func TestWritePage(t *testing.T) {
	cases := []struct {
		name         string
		items        []string
		total        int64
		page         Page
		wantHasNext  bool
		wantItemsLen int
	}{
		{name: "has next", items: []string{"a", "b"}, total: 5, page: Page{Page: 1, Limit: 2}, wantHasNext: true, wantItemsLen: 2},
		{name: "last page", items: []string{"a"}, total: 3, page: Page{Page: 2, Limit: 2}, wantHasNext: false, wantItemsLen: 1},
		{name: "boundary exact", items: []string{"a", "b"}, total: 2, page: Page{Page: 1, Limit: 2}, wantHasNext: false, wantItemsLen: 2},
		{name: "boundary one over", items: []string{"a", "b"}, total: 3, page: Page{Page: 1, Limit: 2}, wantHasNext: true, wantItemsLen: 2},
		{name: "empty collection", items: nil, total: 0, page: Page{Page: 1, Limit: 20}, wantHasNext: false, wantItemsLen: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()

			WritePage(rec, tc.items, tc.total, tc.page)

			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want %q", ct, "application/json")
			}

			var got struct {
				Items   []string `json:"items"`
				Total   int64    `json:"total"`
				Page    int      `json:"page"`
				Limit   int      `json:"limit"`
				HasNext bool     `json:"has_next"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal body %q: %v", rec.Body.String(), err)
			}
			if len(got.Items) != tc.wantItemsLen {
				t.Errorf("len(Items) = %d, want %d", len(got.Items), tc.wantItemsLen)
			}
			if got.Total != tc.total {
				t.Errorf("Total = %d, want %d", got.Total, tc.total)
			}
			if got.Page != tc.page.Page {
				t.Errorf("Page = %d, want %d", got.Page, tc.page.Page)
			}
			if got.Limit != tc.page.Limit {
				t.Errorf("Limit = %d, want %d", got.Limit, tc.page.Limit)
			}
			if got.HasNext != tc.wantHasNext {
				t.Errorf("HasNext = %v, want %v", got.HasNext, tc.wantHasNext)
			}
		})
	}
}

func TestWritePageNilItemsSerializeAsArray(t *testing.T) {
	rec := httptest.NewRecorder()

	WritePage(rec, []string(nil), 0, Page{Page: 1, Limit: 20})

	body := rec.Body.String()
	if !strings.Contains(body, `"items":[]`) {
		t.Errorf("body = %q, want an empty items array", body)
	}
}

func TestWritePageJSONFieldNames(t *testing.T) {
	rec := httptest.NewRecorder()

	WritePage(rec, []int{1, 2}, 7, Page{Page: 2, Limit: 2})

	want := `{"items":[1,2],"total":7,"page":2,"limit":2,"has_next":true}`
	got := strings.TrimSpace(rec.Body.String())
	if got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestWritePageHugeOffsetStillReportsHasNext(t *testing.T) {
	rec := httptest.NewRecorder()

	WritePage(rec, []int{1}, 5, Page{Page: maxInt, Limit: maxInt})

	var got struct {
		HasNext bool `json:"has_next"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal body %q: %v", rec.Body.String(), err)
	}
	if !got.HasNext {
		t.Error("HasNext = false, want true when the offset overflows and the collection is not empty")
	}
}
