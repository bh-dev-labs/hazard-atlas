package hazards

import (
	"context"
	"earthquake-observatory/internal/observatory"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseEONETExcludesWildfiresAndEarthquakes(t *testing.T) {
	raw, err := os.ReadFile("testdata/eonet.json")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ParseEONET(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 6 {
		t.Fatalf("expected 6 records, got %d", len(records))
	}
	for _, r := range records {
		if r.Category == "wildfires" || r.Category == "earthquakes" {
			t.Fatalf("wildfires/earthquakes must never come from this package, got category %q", r.Category)
		}
		if r.AlertLevel == "" {
			t.Fatalf("every record must have an alert level, even if unknown")
		}
	}
}
func TestParseEONETMultiPointGeometryPreserved(t *testing.T) {
	raw, err := os.ReadFile("testdata/eonet.json")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ParseEONET(raw)
	if err != nil {
		t.Fatal(err)
	}
	var cyclone *Record
	for i := range records {
		if records[i].ID == "eonet:EONET_00001" {
			cyclone = &records[i]
		}
	}
	if cyclone == nil {
		t.Fatal("cyclone record missing")
	}
	if len(cyclone.Geometry) != 4 {
		t.Fatalf("expected full 4-point track preserved, got %d points", len(cyclone.Geometry))
	}
	if cyclone.StartDate != cyclone.Geometry[0].Date || cyclone.EndDate != cyclone.Geometry[len(cyclone.Geometry)-1].Date {
		t.Fatal("start/end date must bracket the geometry array, not flatten to one point")
	}
}
func TestJoinMatchesByGDACSEventID(t *testing.T) {
	eonetRaw, _ := os.ReadFile("testdata/eonet.json")
	gdacsRaw, _ := os.ReadFile("testdata/gdacs.json")
	eonet, err := ParseEONET(eonetRaw)
	if err != nil {
		t.Fatal(err)
	}
	gdacs, err := ParseGDACS(gdacsRaw)
	if err != nil {
		t.Fatal(err)
	}
	if len(gdacs) != 3 {
		t.Fatalf("expected 3 GDACS events, got %d", len(gdacs))
	}
	joined := Join(eonet, gdacs)
	byID := map[string]Record{}
	for _, r := range joined {
		byID[r.ID] = r
	}
	if got := byID["eonet:EONET_00001"].AlertLevel; got != "red" {
		t.Fatalf("cyclone should join to red, got %q", got)
	}
	if got := byID["eonet:EONET_00002"].AlertLevel; got != "orange" {
		t.Fatalf("volcano should join to orange, got %q", got)
	}
	// EONET_00003 has no GDACS source at all.
	if got := byID["eonet:EONET_00003"].AlertLevel; got != "unknown" {
		t.Fatalf("no GDACS source must stay unknown, never default to green, got %q", got)
	}
	// EONET_00005 has a GDACS source URL but no matching GDACS event in this window.
	if got := byID["eonet:EONET_00005"].AlertLevel; got != "unknown" {
		t.Fatalf("unmatched GDACS eventid must stay unknown, never default to green, got %q", got)
	}
	if got := byID["eonet:EONET_00004"].AlertLevel; got != "green" {
		t.Fatalf("drought should join to green, got %q", got)
	}
}
func TestJoinProducesExactlyOneMarkerPerEvent(t *testing.T) {
	eonetRaw, _ := os.ReadFile("testdata/eonet.json")
	gdacsRaw, _ := os.ReadFile("testdata/gdacs.json")
	eonet, _ := ParseEONET(eonetRaw)
	gdacs, _ := ParseGDACS(gdacsRaw)
	joined := Join(eonet, gdacs)
	if len(joined) != len(eonet) {
		t.Fatalf("Join must not add or drop records: %d in, %d out", len(eonet), len(joined))
	}
}

// The provider URLs encode two findings from checking the live services:
// EONET closes floods and storms within days, and GDACS omits Green alerts
// unless they are asked for. Either default silently empties the join.
func TestProviderURLsAskForClosedEventsAndEveryAlertLevel(t *testing.T) {
	e, err := url.Parse(eonetEventsURL(30))
	if err != nil {
		t.Fatal(err)
	}
	q := e.Query()
	if q.Get("status") != "all" || q.Get("days") != "30" || q.Get("limit") != "1000" {
		t.Fatalf("EONET query: %s", e.RawQuery)
	}
	asked := strings.Split(q.Get("category"), ",")
	if len(asked) != len(Categories) {
		t.Fatalf("EONET categories: %v", asked)
	}
	for _, c := range asked {
		if !Categories[c] {
			t.Fatalf("EONET asked for a category this package does not render: %q", c)
		}
	}
	g := gdacsSearchURL("2026-10-29", "2026-11-28")
	for _, want := range []string{"fromdate=2026-10-29", "todate=2026-11-28", "alertlevel=red;orange;green", "eventlist=TC;FL;VO;DR"} {
		if !strings.Contains(g, want) {
			t.Fatalf("GDACS URL missing %q: %s", want, g)
		}
	}
}

func hazardService(t *testing.T, eonet, gdacs http.HandlerFunc) *Service {
	t.Helper()
	store, err := observatory.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.DB.Close() })
	s, err := New(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Upstream-Host") == "www.gdacs.org" {
			gdacs(w, r)
		} else {
			eonet(w, r)
		}
	}))
	t.Cleanup(server.Close)
	s.client = &http.Client{Transport: hostTransport{server.URL}}
	s.overlay = s.client
	t.Cleanup(s.background.Wait)
	return s
}

// hostTransport sends every request to the test server, passing the intended
// provider host along so one server can stand in for both.
type hostTransport struct{ base string }

func (rt hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(r.Context(), r.Method, rt.base, nil)
	req.Header.Set("X-Upstream-Host", r.URL.Host)
	return http.DefaultTransport.RoundTrip(req)
}

func TestOverlayFailureIsRetriedSoonerThanTheFullInterval(t *testing.T) {
	eonetRaw, _ := os.ReadFile("testdata/eonet.json")
	s := hazardService(t,
		func(w http.ResponseWriter, r *http.Request) { w.Write(eonetRaw) },
		func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", 503) })
	first, err := s.Retrieve(context.Background(), 30)
	if err != nil || first.State != "partial" || len(first.Records) != 6 {
		t.Fatalf("overlay failure must keep the events: state=%s records=%d err=%v", first.State, len(first.Records), err)
	}
	for _, r := range first.Records {
		if r.AlertLevel != "unknown" {
			t.Fatalf("severity guessed without GDACS: %s is %s", r.ID, r.AlertLevel)
		}
	}
	if wait := time.Until(s.gate.next); wait > overlayRetry || wait <= 0 {
		t.Fatalf("partial snapshot held for %s, want at most %s", wait, overlayRetry)
	}
	// A stored partial snapshot stops counting as fresh after overlayRetry,
	// well inside ttl; a complete one would still be served.
	stored, err := s.latest(first.Query)
	if err != nil {
		t.Fatal(err)
	}
	stored.Fetched = time.Now().Add(-overlayRetry - time.Second).UTC().Format(time.RFC3339Nano)
	payload, _ := json.Marshal(stored)
	if _, err = s.db.Exec(`UPDATE hazard_snapshots SET payload=?`, payload); err != nil {
		t.Fatal(err)
	}
	s.gate.next = time.Time{}
	calls := 0
	s.client = &http.Client{Transport: countingTransport{s.client.Transport, &calls}}
	if _, err = s.Retrieve(context.Background(), 30); err != nil || calls != 1 {
		t.Fatalf("aged partial snapshot was not refetched: calls=%d err=%v", calls, err)
	}
}

type countingTransport struct {
	next  http.RoundTripper
	calls *int
}

func (c countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	*c.calls++
	return c.next.RoundTrip(r)
}

// A GDACS response that outlasts the request must not hold the events back,
// and must still reach the reader on a later request.
func TestSlowOverlayArrivesInTheBackground(t *testing.T) {
	eonetRaw, _ := os.ReadFile("testdata/eonet.json")
	gdacsRaw, _ := os.ReadFile("testdata/gdacs.json")
	release := make(chan struct{})
	s := hazardService(t,
		func(w http.ResponseWriter, r *http.Request) { w.Write(eonetRaw) },
		func(w http.ResponseWriter, r *http.Request) { <-release; w.Write(gdacsRaw) })
	s.wait = 20 * time.Millisecond
	first, err := s.Retrieve(context.Background(), 30)
	if err != nil || first.State != "partial" || first.Error != overlayPending || len(first.Records) != 6 {
		t.Fatalf("slow overlay held the events back: state=%s error=%q records=%d err=%v", first.State, first.Error, len(first.Records), err)
	}
	// While the overlay is pending, repeat requests reuse the partial
	// snapshot instead of starting another pair of provider calls.
	again, err := s.Retrieve(context.Background(), 30)
	if err != nil || again.ID != first.ID {
		t.Fatalf("pending overlay triggered a second retrieval: err=%v", err)
	}
	close(release)
	s.background.Wait()
	joined, err := s.Retrieve(context.Background(), 30)
	if err != nil || joined.State != "ready" || joined.Error != "" || joined.ID == first.ID {
		t.Fatalf("background overlay not published: state=%s error=%q err=%v", joined.State, joined.Error, err)
	}
	levels := map[string]string{}
	for _, r := range joined.Records {
		levels[r.ID] = r.AlertLevel
	}
	if levels["eonet:EONET_00001"] != "red" || levels["eonet:EONET_00004"] != "green" || levels["eonet:EONET_00003"] != "unknown" {
		t.Fatalf("severity not joined in the background: %v", levels)
	}
}
