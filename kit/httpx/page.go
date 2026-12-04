package httpx

import (
	"math"
	"net/http"
	"strconv"
)

// maxPage is the highest page number PageFrom accepts. It keeps the page
// number itself in a sane range for every platform, so a hostile or buggy
// client cannot ask for page 9e13 and have stores and logs filled with
// absurd offsets. It is math.MaxInt32 rather than a larger value so that it
// fits in an int on 32-bit platforms too.
const maxPage = math.MaxInt32

// maxInt is the largest value an int can hold on this platform, used to
// bound the limit before it is compared with the caller's maximum.
const maxInt = int(^uint(0) >> 1)

// Page is a 1-based pagination request: Page is the first page to return
// and Limit is the number of items per page.
//
// Page is 1-based so that the first page is 1 rather than 0, which is what
// clients send in ?page= and what they read back from PageResult.
type Page struct {
	// Page is the 1-based page number. It is always >= 1 for pages built
	// by PageFrom.
	Page int
	// Limit is the maximum number of items per page. It is always >= 1
	// for pages built by PageFrom.
	Limit int
}

// PageFrom reads the ?page= and ?limit= query parameters of r and returns
// the page they describe.
//
// Both parameters are 1-based and failures fall back instead of failing the
// request, so a malformed or hostile query string can never make a list
// endpoint answer an error:
//
//   - page missing, non-numeric or < 1 becomes 1 (the first page).
//   - limit missing, non-numeric, < 1 or greater than maxLimit becomes
//     defLimit. An out-of-range limit falls back to the default rather than
//     to maxLimit because existing clients rely on that behaviour.
//   - page is capped so that Offset can never overflow.
//
// defLimit is the number of items per page used when ?limit= is absent or
// unusable; maxLimit is the highest limit a client may ask for. Both are
// expressed in items. A defLimit below 1 becomes 1, and a maxLimit below 1
// disables the cap, in which case the limit itself is bounded by the
// largest int the platform can hold.
func PageFrom(r *http.Request, defLimit, maxLimit int) Page {
	if defLimit < 1 {
		defLimit = 1
	}
	if maxLimit < 1 {
		maxLimit = maxInt
	}
	if maxLimit > maxInt {
		maxLimit = maxInt
	}

	page := 1
	if r != nil {
		if v, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && v >= 1 {
			page = v
		}
	}

	limit := defLimit
	if r != nil {
		if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v >= 1 && v <= maxLimit {
			limit = v
		}
	}

	if page > maxPage {
		page = maxPage
	}

	return Page{Page: page, Limit: limit}
}

// Offset returns the number of items to skip before the first item of the
// page, that is (Page-1)*Limit.
//
// The result is in items and is never negative for pages built by
// PageFrom, because both Page and Limit are at least 1 and Page is capped
// so that the product cannot overflow. A Page built by hand with a negative
// Page or Limit yields 0 instead of a negative offset, and a hand-built Page
// whose product would overflow the platform's int yields the largest
// representable offset instead, so a caller never receives a wrapped value.
func (p Page) Offset() int {
	if p.Page < 1 || p.Limit < 1 {
		return 0
	}
	skipped := p.Page - 1
	if skipped > maxInt/p.Limit {
		return maxInt
	}
	return skipped * p.Limit
}

// PageResult is the standard JSON body of a paginated list endpoint. It
// carries the items of the current page plus the counters a client needs to
// walk the collection without guessing.
type PageResult[T any] struct {
	// Items holds the items of the current page. It is never null on the
	// wire: an empty page is encoded as an empty JSON array.
	Items []T `json:"items"`
	// Total is the total number of items in the collection, in items,
	// across every page.
	Total int64 `json:"total"`
	// Page is the 1-based number of the page carried in Items.
	Page int `json:"page"`
	// Limit is the maximum number of items per page, in items.
	Limit int `json:"limit"`
	// HasNext reports whether another page follows the current one.
	HasNext bool `json:"has_next"`
}

// WritePage writes a paginated list as HTTP 200 JSON through WriteJSON.
//
// items are the items of the current page; they are encoded as an empty
// JSON array rather than null when empty. total is the number of items in
// the whole collection and p describes the page that was returned.
// HasNext is true when items remain after the current page, that is when
// Offset()+len(items) is below total.
func WritePage[T any](w http.ResponseWriter, items []T, total int64, p Page) {
	if items == nil {
		items = []T{}
	}
	hasNext := false
	// The offset is bounded by maxInt and the item count by the size of
	// the slice, so the sum can only overflow int64 when the offset is
	// close to the int64 maximum. In that case there are certainly more
	// items to fetch whenever total is a sane collection size.
	offset := int64(p.Offset())
	if offset > math.MaxInt64-int64(len(items)) {
		hasNext = total > 0
	} else {
		hasNext = offset+int64(len(items)) < total
	}
	res := PageResult[T]{
		Items:   items,
		Total:   total,
		Page:    p.Page,
		Limit:   p.Limit,
		HasNext: hasNext,
	}
	WriteJSON(w, http.StatusOK, res)
}
