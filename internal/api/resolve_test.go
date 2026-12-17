package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

const (
	resolveCompanyID = "11111111-1111-4111-8111-111111111111"
	resolveIDOne     = "aaaaaaaa-0000-4000-8000-000000000001"
	resolveIDTwo     = "aaaaaaaa-0000-4000-8000-000000000002"
	resolveIDThree   = "aaaaaaaa-0000-4000-8000-000000000003"
	resolveIDFour    = "aaaaaaaa-0000-4000-8000-000000000004"

	businessUnitsPath = "/api/v2/organization/business-units"
	costSourcesPath   = "/api/v2/cloud/cost-data-sources"
)

// listFixture serves one list route and records each request's query.
type listFixture struct {
	mu      sync.Mutex
	queries []url.Values
}

func (f *listFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

func (f *listFixture) query(t *testing.T, call int) url.Values {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if call >= len(f.queries) {
		t.Fatalf("request %d was never sent (got %d)", call, len(f.queries))
	}
	return f.queries[call]
}

// serve answers path with rows when status is 200 and with a Backend-shaped
// error otherwise. Any other route fails the test.
func (f *listFixture) serve(t *testing.T, path string, status int, rows ...map[string]any) *Client {
	t.Helper()
	if rows == nil {
		rows = []map[string]any{}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		f.mu.Lock()
		f.queries = append(f.queries, r.URL.Query())
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": map[string]any{
				"data": map[string]any{"error": map[string]any{"api_error_name": "LIST_REJECTED", "causes": []string{"internal detail"}}},
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": rows, "meta": map[string]any{"total_count": len(rows)}})
	}))
	t.Cleanup(server.Close)
	return resolveClient(t, server)
}

func resolveClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()
	client, err := NewSessionClient(server.URL, server.Client()).Resources()
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// unreachableClient points at a server that has already been closed, so every
// request fails before any Backend answer.
func unreachableClient(t *testing.T) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	client := resolveClient(t, server)
	server.Close()
	return client
}

func assertNotFound(t *testing.T, err error, resource, selector string) {
	t.Helper()
	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("want *NotFoundError, got %T: %v", err, err)
	}
	if notFound.Resource != resource || notFound.Selector != selector {
		t.Fatalf("not found for %q/%q, want %q/%q", notFound.Resource, notFound.Selector, resource, selector)
	}
}

func assertAmbiguous(t *testing.T, err error, resource, selector string, count int) {
	t.Helper()
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("want *AmbiguousError, got %T: %v", err, err)
	}
	if ambiguous.Resource != resource || ambiguous.Selector != selector || ambiguous.Count != count {
		t.Fatalf("ambiguous %q/%q x%d, want %q/%q x%d", ambiguous.Resource, ambiguous.Selector, ambiguous.Count, resource, selector, count)
	}
}

// assertListFailure checks that a failed list is returned as itself and is
// never rewritten as a missing selector.
func assertListFailure(t *testing.T, err error, status int) {
	t.Helper()
	var notFound *NotFoundError
	if errors.As(err, &notFound) {
		t.Fatalf("list failure was rewritten as not found: %v", err)
	}
	if status == 0 {
		if !errors.Is(err, ErrTransport) {
			t.Fatalf("want ErrTransport, got %T: %v", err, err)
		}
		return
	}
	var backend *APIError
	if !errors.As(err, &backend) {
		t.Fatalf("want *APIError, got %T: %v", err, err)
	}
	if backend.Status != status || backend.Name != "LIST_REJECTED" {
		t.Fatalf("api error %d %q, want %d LIST_REJECTED", backend.Status, backend.Name, status)
	}
}

func businessUnit(id, slug, name string) map[string]any {
	return map[string]any{"id": id, "slug": slug, "name": name, "company": resolveCompanyID}
}

func costSource(id, name string) map[string]any {
	return map[string]any{"id": id, "name": name}
}

func TestResolveBusinessUnitListsOnlyTheCompanysUnitsOnce(t *testing.T) {
	var f listFixture
	client := f.serve(t, businessUnitsPath, http.StatusOK, businessUnit(resolveIDOne, "acme-clouds", "Acme Clouds"))
	unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, "acme-clouds")
	if err != nil || unit.ID() != resolveIDOne {
		t.Fatalf("resolve: %v %v", unit, err)
	}
	if f.count() != 1 {
		t.Fatalf("resolution must be one list call, got %d", f.count())
	}
	if got := f.query(t, 0).Get("company"); got != "eq "+resolveCompanyID {
		t.Fatalf("units must be listed for the selected company, got company=%q", got)
	}
}

func TestResolveBusinessUnitUUIDSelectorMatchesOnlyID(t *testing.T) {
	for _, tc := range []struct {
		name     string
		units    []map[string]any
		selector string
		wantID   string // empty means the selector must not be found
	}{
		{
			name: "id wins over another row whose slug and name look like the same UUID",
			units: []map[string]any{
				businessUnit(resolveIDOne, "alpha", "Alpha"),
				businessUnit(resolveIDTwo, resolveIDOne, resolveIDOne),
			},
			selector: resolveIDOne,
			wantID:   resolveIDOne,
		},
		{
			name: "a UUID that is only another row's slug or name is not found",
			units: []map[string]any{
				businessUnit(resolveIDOne, "alpha", "Alpha"),
				businessUnit(resolveIDTwo, resolveIDThree, resolveIDThree),
			},
			selector: resolveIDThree,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f listFixture
			client := f.serve(t, businessUnitsPath, http.StatusOK, tc.units...)
			unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, tc.selector)
			if tc.wantID == "" {
				assertNotFound(t, err, "business unit", tc.selector)
				return
			}
			if err != nil || unit.ID() != tc.wantID || unit.String("name") != "Alpha" {
				t.Fatalf("UUID selector must resolve by id only: %v %v", unit, err)
			}
		})
	}
}

func TestResolveBusinessUnitTriesSlugBeforeName(t *testing.T) {
	units := []map[string]any{
		businessUnit(resolveIDOne, "beta", "alpha"),
		businessUnit(resolveIDTwo, "gamma", "beta"),
		businessUnit(resolveIDThree, "delta", "gamma"),
	}
	for _, tc := range []struct {
		selector string
		wantID   string
	}{
		{"beta", resolveIDOne},  // slug of unit one beats the name of unit two
		{"gamma", resolveIDTwo}, // slug of unit two beats the name of unit three
		{"alpha", resolveIDOne}, // no slug "alpha", so the exact name is used
		{"delta", resolveIDThree},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var f listFixture
			client := f.serve(t, businessUnitsPath, http.StatusOK, units...)
			unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, tc.selector)
			if err != nil || unit.ID() != tc.wantID {
				t.Fatalf("selector %q resolved to %v, %v; want %s", tc.selector, unit, err, tc.wantID)
			}
		})
	}
}

func TestResolveBusinessUnitUniqueSlugIsNotMadeAmbiguousByNames(t *testing.T) {
	var f listFixture
	client := f.serve(t, businessUnitsPath, http.StatusOK,
		businessUnit(resolveIDOne, "x", "First"),
		businessUnit(resolveIDTwo, "y", "x"),
		businessUnit(resolveIDThree, "z", "x"),
	)
	unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, "x")
	if err != nil || unit.ID() != resolveIDOne {
		t.Fatalf("a unique slug hit must end the search before names are read: %v %v", unit, err)
	}
}

func TestResolveBusinessUnitMatchesSlugAndNameExactly(t *testing.T) {
	units := []map[string]any{businessUnit(resolveIDOne, "acme-clouds", "Acme Clouds")}
	for _, selector := range []string{"Acme Clouds", "acme-clouds"} {
		var f listFixture
		client := f.serve(t, businessUnitsPath, http.StatusOK, units...)
		if unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, selector); err != nil || unit.ID() != resolveIDOne {
			t.Fatalf("exact selector %q must resolve: %v %v", selector, unit, err)
		}
	}
	for _, selector := range []string{"acme clouds", "ACME-CLOUDS", "Acme Cloud", "acme-clouds "} {
		var f listFixture
		client := f.serve(t, businessUnitsPath, http.StatusOK, units...)
		_, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, selector)
		assertNotFound(t, err, "business unit", selector)
	}
}

func TestResolveBusinessUnitMissing(t *testing.T) {
	var f listFixture
	empty := f.serve(t, businessUnitsPath, http.StatusOK)
	_, err := empty.ResolveBusinessUnit(context.Background(), resolveCompanyID, "acme-clouds")
	assertNotFound(t, err, "business unit", "acme-clouds")

	var g listFixture
	other := g.serve(t, businessUnitsPath, http.StatusOK, businessUnit(resolveIDOne, "other", "Other"))
	_, err = other.ResolveBusinessUnit(context.Background(), resolveCompanyID, resolveIDTwo)
	assertNotFound(t, err, "business unit", resolveIDTwo)
}

func TestResolveBusinessUnitDuplicateNamesAreAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		name     string
		units    []map[string]any
		selector string
		want     int
	}{
		{
			name: "same name and no slug or id hit",
			units: []map[string]any{
				businessUnit(resolveIDOne, "s1", "Shared"),
				businessUnit(resolveIDTwo, "s2", "Shared"),
				businessUnit(resolveIDThree, "s3", "Other"),
			},
			selector: "Shared",
			want:     2,
		},
		{
			name: "same slug",
			units: []map[string]any{
				businessUnit(resolveIDOne, "dup", "One"),
				businessUnit(resolveIDTwo, "dup", "Two"),
			},
			selector: "dup",
			want:     2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f listFixture
			client := f.serve(t, businessUnitsPath, http.StatusOK, tc.units...)
			unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, tc.selector)
			if unit != nil {
				t.Fatalf("an ambiguous selector must not pick a unit: %v", unit)
			}
			assertAmbiguous(t, err, "business unit", tc.selector, tc.want)
		})
	}
}

func TestResolveBusinessUnitReturnsListFailure(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusForbidden, http.StatusNotFound} {
		for _, selector := range []string{resolveIDOne, "acme-clouds"} {
			var f listFixture
			client := f.serve(t, businessUnitsPath, status)
			unit, err := client.ResolveBusinessUnit(context.Background(), resolveCompanyID, selector)
			if unit != nil {
				t.Fatalf("a failed list must not resolve a unit: %v", unit)
			}
			assertListFailure(t, err, status)
			if f.count() != 1 {
				t.Fatalf("a failed list must not be retried, got %d calls", f.count())
			}
		}
	}
	_, err := unreachableClient(t).ResolveBusinessUnit(context.Background(), resolveCompanyID, "acme-clouds")
	assertListFailure(t, err, 0)
}

func TestResolveCostSourceListsTheCompanysSourcesOnce(t *testing.T) {
	var f listFixture
	client := f.serve(t, costSourcesPath, http.StatusOK, costSource(resolveIDOne, "FOCUS export"))
	source, err := client.ResolveCostSource(context.Background(), resolveCompanyID, "FOCUS export")
	if err != nil || source.ID() != resolveIDOne {
		t.Fatalf("resolve: %v %v", source, err)
	}
	if f.count() != 1 {
		t.Fatalf("resolution must be one list call, got %d", f.count())
	}
	if got := f.query(t, 0).Get("company_id"); got != resolveCompanyID {
		t.Fatalf("sources must be listed for the selected company, got company_id=%q", got)
	}
}

func TestResolveCostSourceMatchesIDBeforeName(t *testing.T) {
	sources := []map[string]any{
		costSource(resolveIDOne, "first"),
		costSource(resolveIDTwo, resolveIDOne), // a name that is another row's id
		costSource(resolveIDThree, "third"),
	}
	for _, tc := range []struct {
		selector string
		wantID   string
	}{
		{resolveIDOne, resolveIDOne}, // id of row one beats the name of row two
		{resolveIDTwo, resolveIDTwo},
		{"third", resolveIDThree}, // no id hit, so the exact name is used
		{"first", resolveIDOne},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var f listFixture
			client := f.serve(t, costSourcesPath, http.StatusOK, sources...)
			source, err := client.ResolveCostSource(context.Background(), resolveCompanyID, tc.selector)
			if err != nil || source.ID() != tc.wantID {
				t.Fatalf("selector %q resolved to %v, %v; want %s", tc.selector, source, err, tc.wantID)
			}
		})
	}
}

func TestResolveCostSourceMatchesIDAndNameCaseSensitively(t *testing.T) {
	sources := []map[string]any{costSource("aaaaaaaa-0000-4000-8000-00000000000a", "Billing Export")}
	for _, selector := range []string{"aaaaaaaa-0000-4000-8000-00000000000a", "Billing Export"} {
		var f listFixture
		client := f.serve(t, costSourcesPath, http.StatusOK, sources...)
		if source, err := client.ResolveCostSource(context.Background(), resolveCompanyID, selector); err != nil || source.ID() != "aaaaaaaa-0000-4000-8000-00000000000a" {
			t.Fatalf("exact selector %q must resolve: %v %v", selector, source, err)
		}
	}
	for _, selector := range []string{"AAAAAAAA-0000-4000-8000-00000000000A", "billing export", "BILLING EXPORT", "Billing Export "} {
		var f listFixture
		client := f.serve(t, costSourcesPath, http.StatusOK, sources...)
		_, err := client.ResolveCostSource(context.Background(), resolveCompanyID, selector)
		assertNotFound(t, err, "cost source", selector)
	}
}

func TestResolveCostSourceMissing(t *testing.T) {
	var f listFixture
	empty := f.serve(t, costSourcesPath, http.StatusOK)
	_, err := empty.ResolveCostSource(context.Background(), resolveCompanyID, "FOCUS export")
	assertNotFound(t, err, "cost source", "FOCUS export")

	var g listFixture
	other := g.serve(t, costSourcesPath, http.StatusOK, costSource(resolveIDOne, "other"))
	_, err = other.ResolveCostSource(context.Background(), resolveCompanyID, resolveIDTwo)
	assertNotFound(t, err, "cost source", resolveIDTwo)
}

func TestResolveCostSourceDuplicateNamesAreAmbiguous(t *testing.T) {
	var f listFixture
	client := f.serve(t, costSourcesPath, http.StatusOK,
		costSource(resolveIDOne, "FOCUS export"),
		costSource(resolveIDTwo, "FOCUS export"),
		costSource(resolveIDThree, "other"),
	)
	source, err := client.ResolveCostSource(context.Background(), resolveCompanyID, "FOCUS export")
	if source != nil {
		t.Fatalf("an ambiguous name must not pick a source: %v", source)
	}
	assertAmbiguous(t, err, "cost source", "FOCUS export", 2)

	// The same duplicate names do not block selection by the unique ID.
	var g listFixture
	byID := g.serve(t, costSourcesPath, http.StatusOK,
		costSource(resolveIDOne, "FOCUS export"),
		costSource(resolveIDTwo, "FOCUS export"),
	)
	if source, err := byID.ResolveCostSource(context.Background(), resolveCompanyID, resolveIDTwo); err != nil || source.ID() != resolveIDTwo {
		t.Fatalf("a unique ID must still resolve beside duplicate names: %v %v", source, err)
	}
}

func TestResolveCostSourceReturnsListFailure(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusForbidden, http.StatusNotFound} {
		for _, selector := range []string{resolveIDOne, "FOCUS export"} {
			var f listFixture
			client := f.serve(t, costSourcesPath, status)
			source, err := client.ResolveCostSource(context.Background(), resolveCompanyID, selector)
			if source != nil {
				t.Fatalf("a failed list must not resolve a source: %v", source)
			}
			assertListFailure(t, err, status)
			if f.count() != 1 {
				t.Fatalf("a failed list must not be retried, got %d calls", f.count())
			}
		}
	}
	_, err := unreachableClient(t).ResolveCostSource(context.Background(), resolveCompanyID, "FOCUS export")
	assertListFailure(t, err, 0)
}

func TestResolveCostSourceRejectsInvalidCompanyBeforeListing(t *testing.T) {
	for _, company := range []string{"", "not-a-uuid", "00000000-0000-0000-0000-000000000000", resolveCompanyID + "0"} {
		t.Run(company, func(t *testing.T) {
			var f listFixture
			client := f.serve(t, costSourcesPath, http.StatusOK, costSource(resolveIDOne, "FOCUS export"))
			source, err := client.ResolveCostSource(context.Background(), company, "FOCUS export")
			if source != nil || err == nil || err.Error() != "company ID required" {
				t.Fatalf("invalid company must fail with the existing error: %v %v", source, err)
			}
			var notFound *NotFoundError
			if errors.As(err, &notFound) {
				t.Fatalf("invalid company must not be reported as a missing source: %v", err)
			}
			if f.count() != 0 {
				t.Fatalf("invalid company must not reach the Backend, got %d calls", f.count())
			}
		})
	}
}
