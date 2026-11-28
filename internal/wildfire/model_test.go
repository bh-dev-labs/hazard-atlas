package wildfire

import (
	"context"
	"earthquake-observatory/internal/observatory"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFixtures(t *testing.T) {
	b, _ := fixtures.ReadFile("testdata/eonet.json")
	is, e := ParseEONET(b)
	if e != nil || len(is) == 0 {
		t.Fatalf("EONET: %v", e)
	}
	b, _ = fixtures.ReadFile("testdata/firms.csv")
	ds, e := ParseFIRMS(b)
	if e != nil || len(ds) != 97 {
		t.Fatalf("FIRMS: %d %v", len(ds), e)
	}
	if ds[0].Product != Product || ds[0].Satellite != "NOAA-20" {
		t.Fatal("product")
	}
	b, _ = fixtures.ReadFile("testdata/cwfis-canada.csv")
	ca, e := ParseCWFISHotspots(b)
	if e != nil || len(ca) != 309 {
		t.Fatalf("CWFIS: %d %v", len(ca), e)
	}
	if ca[0].Product != "CWFIS_FIREM3_HOTSPOTS" {
		t.Fatal("CWFIS product")
	}
}
func TestCWFISActiveFireParsing(t *testing.T) {
	raw := []byte(`{"type":"FeatureCollection","features":[{"id":"feature-1","properties":{"national_fire_id":"2026_NB_2026346","agency_fire_id":"2026346","agency_code":"NB","latitude":46.68,"longitude":-65.694,"fire_size":3,"percent_contained":25,"stage_of_control_status":"UC","status_date":"2026-09-18T08:53:00Z"}},{"id":"feature-2","properties":{"national_fire_id":"2026_NB_2026346","agency_fire_id":"2026346","agency_code":"NB","latitude":46.68,"longitude":-65.694,"fire_size":4,"percent_contained":50,"stage_of_control_status":"BH","status_date":"2026-09-18T09:53:00Z"}}]}`)
	incidents, err := ParseCWFISActiveFires(raw)
	if err != nil || len(incidents) != 1 {
		t.Fatalf("active fire parse: %v", err)
	}
	got := incidents[0]
	if got.ID != "cwfis-active:2026_NB_2026346" || got.Agency != "NB" || got.ControlStatus != "BH" || got.AreaHectares == nil || *got.AreaHectares != 4 || got.PercentContained == nil || *got.PercentContained != 50 {
		t.Fatalf("active fire fields not preserved: %+v", got)
	}
	if got.Geometry[0].Type != "Point" || string(got.Geometry[0].Coordinates) != "[-65.694,46.68]" {
		t.Fatalf("active fire coordinates: %+v", got.Geometry[0])
	}
	bad := []byte(`{"type":"FeatureCollection","features":[{"id":"bad","properties":{"national_fire_id":"bad","latitude":91,"longitude":0,"status_date":"2026-09-18T08:53:00Z"}}]}`)
	if _, err = ParseCWFISActiveFires(bad); err == nil {
		t.Fatal("invalid active fire accepted")
	}
}
func TestFIRMSIdentityAndValidation(t *testing.T) {
	b, _ := fixtures.ReadFile("testdata/firms.csv")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	one := lines[0] + "\n" + lines[1] + "\n"
	ds, e := ParseFIRMS([]byte(one + lines[1] + "\n"))
	if e != nil || len(ds) != 1 {
		t.Fatal("dedup", e)
	}
	record := strings.Split(lines[1], ",")
	record[6] = "1234"
	other := strings.Join(record, ",")
	ds, e = ParseFIRMS([]byte(one + other + "\n"))
	if e != nil || len(ds) != 2 {
		t.Fatal("overpass merged", e)
	}
	for _, raw := range []string{"", "latitude,longitude\n0,0", strings.Replace(one, "nominal", "bad", 1), strings.Replace(one, "N20", "N21", 1), strings.Replace(one, "2026-09-05", "2026-02-30", 1), one + "bad\n"} {
		if _, e = ParseFIRMS([]byte(raw)); e == nil {
			t.Fatalf("accepted invalid CSV %q", raw)
		}
	}
	record = strings.Split(lines[1], ",")
	record[2] = ""
	record[11] = "0"
	ds, e = ParseFIRMS([]byte(lines[0] + "\n" + strings.Join(record, ",") + "\n"))
	if e != nil || ds[0].BrightI4 != nil || ds[0].FRP == nil || *ds[0].FRP != 0 {
		t.Fatal("null vs zero", e)
	}
}
func TestBounds(t *testing.T) {
	q := Query{West: 170, South: -10, East: -175, North: 10, Start: "2026-09-01", Days: 2}
	if q.Validate() != nil || len(q.Parts()) != 2 || q.Parts()[0].East != 180 || q.Parts()[1].West != -180 {
		t.Fatal("date line")
	}
	for _, q := range []Query{{West: -180, South: -90, East: 180, North: 90, Start: "2026-09-01", Days: 1}, {West: 10, South: 20, East: 0, North: 30, Start: "2026-09-01", Days: 1}, {West: 0, South: 0, East: 10, North: 10, Start: "bad", Days: 1}, {West: 0, South: 0, East: 10, North: 10, Start: "2026-09-01", Days: 6}} {
		if q.Validate() == nil {
			t.Fatal("unbounded query accepted")
		}
	}
}
func TestEONETPrecisionAndPolygons(t *testing.T) {
	raw := `{"events":[{"id":"A","title":"Real schema fixture","categories":[{"id":"wildfires"}],"closed":null,"geometry":[{"type":"Point","coordinates":[179,80],"date":"2026-09-01T00:00:00Z"},{"type":"Polygon","coordinates":[[[179,0],[-179,0],[-179,1],[179,1],[179,0]]],"date":"2026-09-02T12:34:00Z"}]}]}`
	is, e := ParseEONET([]byte(raw))
	if e != nil || is[0].Geometry[0].Precision != "day" || is[0].Geometry[0].Date != "2026-09-01" || is[0].Geometry[1].Precision != "second" {
		t.Fatal(e)
	}
	if _, e = ParseEONET([]byte(strings.Replace(raw, "179,80", "181,80", 1))); e == nil {
		t.Fatal("invalid coordinate")
	}
	if _, e = ParseEONET([]byte(`{"error":"unavailable"}`)); e == nil {
		t.Fatal("bad envelope")
	}
}
func testService(t *testing.T) *Service {
	t.Helper()
	st, e := observatory.Open(filepath.Join(t.TempDir(), "test.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { st.DB.Close() })
	s, e := New(st.DB, "")
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestSnapshotsAndMissingKey(t *testing.T) {
	s := testService(t)
	a, e := s.Demo("firms")
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.Demo("firms")
	if e != nil || a.ID != b.ID {
		t.Fatal("identity", e)
	}
	var count int
	s.db.QueryRow(`SELECT count(*) FROM wildfire_members`).Scan(&count)
	if count != 97 {
		t.Fatal("duplicate membership", count)
	}
	d, e := s.Retrieve(context.Background(), "firms", Query{West: -125, South: 30, East: -110, North: 49, Start: "2026-09-05", Days: 1})
	if e != nil || d.State != "unconfigured" || d.Fetched != "" || d.Complete {
		t.Fatal("missing key misrepresented", d, e)
	}
}
func TestBoundedFailureAndCoalescing(t *testing.T) {
	s := testService(t)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := fixtures.ReadFile("testdata/eonet.json")
		w.Write(b)
	}))
	defer server.Close()
	s.client = &http.Client{Transport: rewriteTransport{base: server.URL}}
	a, e := s.Retrieve(context.Background(), "eonet", Query{})
	if e != nil || !a.Complete {
		t.Fatal(e, a.Error)
	}
	b, e := s.Retrieve(context.Background(), "eonet", Query{})
	if e != nil || b.ID != a.ID || calls != 1 {
		t.Fatal("not coalesced")
	}
	s.eonet.next = s.eonet.next.Add(-24 * 60 * 60 * 1e9)
	s.db.Exec(`DELETE FROM wildfire_snapshots`)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "key must never surface", 429) })
	d, e := s.Retrieve(context.Background(), "eonet", Query{})
	if e != nil || d.State != "failed" || strings.Contains(d.Error, "key") {
		t.Fatal("unsafe failure", d, e)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), server.URL) {
		t.Fatal("leaked URL")
	}
}

type rewriteTransport struct{ base string }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(r.Context(), r.Method, rt.base, nil)
	return http.DefaultTransport.RoundTrip(req)
}

func TestCappedEONETPreservesValidatedIncidents(t *testing.T) {
	s := testService(t)
	var records []json.RawMessage
	for i := 0; i < 1000; i++ {
		id, _ := json.Marshal(strconv.Itoa(i))
		records = append(records, json.RawMessage(`{"id":`+string(id)+`,"title":"Wildfire","categories":[{"id":"wildfires"}],"geometry":[{"type":"Point","coordinates":[-120,40],"date":"2026-09-05T12:00:00Z"}]}`))
	}
	raw, _ := json.Marshal(map[string]any{"events": records})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(raw) }))
	defer server.Close()
	s.client = &http.Client{Transport: rewriteTransport{base: server.URL}}
	d, err := s.Retrieve(context.Background(), "eonet", Query{})
	if err != nil || d.State != "partial" || d.Complete || len(d.Incidents) != 1000 || d.ID == "" || d.Fetched == "" || d.Error == "" {
		t.Fatalf("capped records lost or presented as complete: state=%s count=%d error=%v", d.State, len(d.Incidents), err)
	}
	cached, err := s.Retrieve(context.Background(), "eonet", Query{})
	if err != nil || cached.ID != d.ID || cached.Complete || len(cached.Incidents) != 1000 {
		t.Fatal("partial snapshot not preserved")
	}
	records[999] = json.RawMessage(`{"id":"invalid","title":"Bad","categories":[{"id":"wildfires"}],"geometry":[{"type":"Point","coordinates":[999,40],"date":"2026-09-05T12:00:00Z"}]}`)
	bad, _ := json.Marshal(map[string]any{"events": records})
	incidents, err := ParseEONET(bad)
	if err == nil || err == errEONETCap || len(incidents) != 0 {
		t.Fatal("cap bypassed validation")
	}
}

func TestCWFISUsesItsOwnRateLimitLane(t *testing.T) {
	s := testService(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 503) }))
	defer server.Close()
	s.client = &http.Client{Transport: rewriteTransport{base: server.URL}}
	d, e := s.Retrieve(context.Background(), "cwfis", Query{Start: "2026-09-05"})
	if e != nil || d.State != "failed" {
		t.Fatalf("cwfis retrieve: state=%s err=%v", d.State, e)
	}
	if s.cwfis.next.IsZero() {
		t.Fatal("cwfis lane gate not advanced")
	}
	if !s.firms.next.IsZero() || !s.eonet.next.IsZero() || !s.cwfisActive.next.IsZero() {
		t.Fatal("cwfis retrieve advanced another provider's gate")
	}
}
func TestSavedPayloadMatchesSnapshotEncoding(t *testing.T) {
	s := testService(t)
	for _, provider := range []string{"eonet", "firms", "cwfis"} {
		d, e := s.Demo(provider)
		if e != nil {
			t.Fatal(provider, e)
		}
		want, _ := json.Marshal(d)
		var stored []byte
		if e = s.db.QueryRow(`SELECT payload FROM wildfire_snapshots WHERE id=?`, d.ID).Scan(&stored); e != nil {
			t.Fatal(provider, e)
		}
		if string(stored) != string(want) {
			t.Fatalf("%s: stored payload differs from json.Marshal(Snapshot)", provider)
		}
		again, e := s.Demo(provider)
		if e != nil || again.ID != d.ID {
			t.Fatal(provider, "cached demo differs", e)
		}
	}
}

// The active-fire layer keeps every past status row, so the request must
// select the rows current at retrieval, and a response that is one page of a
// larger result must not be presented as the whole picture.
func TestCWFISActiveFiresCurrentRecordsAndPaging(t *testing.T) {
	u, err := url.Parse(cwfisActiveFiresURL(time.Date(2026, 11, 28, 20, 17, 5, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("CQL_FILTER"); got != "record_end > 2026-11-28T20:17:05Z" {
		t.Fatalf("filter: %q", got)
	}
	if strings.Contains(u.RawQuery, "+") {
		t.Fatalf("spaces must be percent-encoded: %s", u.RawQuery)
	}
	fire := `{"id":"f","properties":{"national_fire_id":"2026_NB_1","agency_code":"NB","latitude":46.68,"longitude":-65.694,"status_date":"2026-11-27T21:10:00Z"}}`
	for _, envelope := range []string{`"numberMatched":1,`, `"numberMatched":"unknown",`, ``} {
		incidents, err := ParseCWFISActiveFires([]byte(`{` + envelope + `"features":[` + fire + `]}`))
		if err != nil || len(incidents) != 1 {
			t.Fatalf("complete page %q: %d %v", envelope, len(incidents), err)
		}
	}
	paged := []byte(`{"numberMatched":190474,"features":[` + fire + `]}`)
	incidents, err := ParseCWFISActiveFires(paged)
	if err != errCWFISActivePage || len(incidents) != 1 {
		t.Fatalf("paged response: %d %v", len(incidents), err)
	}
	s := testService(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(paged) }))
	defer server.Close()
	s.client = &http.Client{Transport: rewriteTransport{base: server.URL}}
	d, err := s.Retrieve(context.Background(), "cwfis-active", Query{})
	if err != nil || d.State != "partial" || d.Complete || len(d.Incidents) != 1 || d.Error == "" {
		t.Fatalf("paged snapshot presented as complete: state=%s complete=%v count=%d err=%v", d.State, d.Complete, len(d.Incidents), err)
	}
}

// The daily hotspot file covers North America; the snapshot states Canadian
// coverage, so it must contain only detections inside that box.
func TestCWFISHotspotsKeepStatedCoverage(t *testing.T) {
	s := testService(t)
	csv := "lat,lon,rep_date,source,sensor,fwi,fuel,ros,sfc,tfc,bfc,hfi,estarea\n" +
		"56.1946,-118.519,2026-09-05 03:14:00,NASA_z,MODIS,0,farm,0,0,0,0,0,0.19\n" +
		"25.0439,-80.5,2026-09-05 03:14:00,NASA_w,VIIRS-I,0,farm,0,0,0,0,0,0.19\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(csv)) }))
	defer server.Close()
	s.client = &http.Client{Transport: rewriteTransport{base: server.URL}}
	d, err := s.Retrieve(context.Background(), "cwfis", Query{Start: "2026-09-05"})
	if err != nil || d.State != "ready" || len(d.Detections) != 1 || d.Detections[0].Latitude != 56.1946 {
		t.Fatalf("coverage: state=%s count=%d error=%q err=%v", d.State, len(d.Detections), d.Error, err)
	}
	if d.Coverage == nil || !d.Coverage.Contains(d.Detections[0].Longitude, d.Detections[0].Latitude) || d.Coverage.Contains(-80.5, 25.0439) {
		t.Fatalf("coverage box: %+v", d.Coverage)
	}
	if !(Query{West: 170, East: -170, South: -10, North: 10}).Contains(179, 0) || (Query{West: 170, East: -170, South: -10, North: 10}).Contains(0, 0) {
		t.Fatal("antimeridian bounds")
	}
}
