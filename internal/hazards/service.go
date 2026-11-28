package hazards

import (
	"context"
	"database/sql"
	"earthquake-observatory/internal/wildfire"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed testdata/*
var fixtures embed.FS

type Snapshot struct {
	ID       string            `json:"id"`
	Schema   int               `json:"schema"`
	Product  string            `json:"product"`
	Query    string            `json:"query"`
	Fetched  string            `json:"fetched"`
	State    string            `json:"state"`
	Complete bool              `json:"complete"`
	Demo     bool              `json:"demo"`
	Error    string            `json:"error,omitempty"`
	Records  []Record          `json:"records"`
	Sources  []wildfire.Source `json:"sources"`
}
type lane struct {
	mu   sync.Mutex
	next time.Time
	last Snapshot
}
type Service struct {
	db     *sql.DB
	client *http.Client
	// overlay is the GDACS client: the same redirect policy as client, but a
	// timeout long enough for the background fetch (see gdacsDeadline).
	overlay *http.Client
	gate    lane
	demoMu  sync.Mutex
	demo    *Snapshot
	// wait overrides gdacsWait when positive; tests shorten it.
	wait time.Duration
	// background counts overlay goroutines so tests can wait for them.
	background sync.WaitGroup
}

func New(db *sql.DB) (*Service, error) {
	_, e := db.Exec(`CREATE TABLE IF NOT EXISTS hazard_snapshots(id TEXT PRIMARY KEY,query TEXT NOT NULL,fetched TEXT NOT NULL,payload BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS hazard_query ON hazard_snapshots(query,fetched);
 CREATE TABLE IF NOT EXISTS hazard_retrievals(snapshot TEXT NOT NULL,retrieved TEXT NOT NULL,PRIMARY KEY(snapshot,retrieved));
 INSERT OR IGNORE INTO schema_version VALUES(3);`)
	noRedirect := func(_ *http.Request, _ []*http.Request) error { return fmt.Errorf("redirect denied") }
	return &Service{
		db:      db,
		client:  &http.Client{Timeout: 25 * time.Second, CheckRedirect: noRedirect},
		overlay: &http.Client{Timeout: gdacsDeadline, CheckRedirect: noRedirect},
	}, e
}
func (s *Service) save(d Snapshot, raw []byte) (Snapshot, error) {
	d.ID = hashPrefixed(d.Query+"\n", raw)
	d.Schema = 1
	payload, e := json.Marshal(d)
	if e != nil {
		return d, e
	}
	tx, e := s.db.Begin()
	if e != nil {
		return d, e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT OR IGNORE INTO hazard_snapshots VALUES(?,?,?,?)`, d.ID, d.Query, d.Fetched, payload); e != nil {
		return d, e
	}
	if _, e = tx.Exec(`INSERT OR IGNORE INTO hazard_retrievals VALUES(?,?)`, d.ID, d.Fetched); e != nil {
		return d, e
	}
	_, e = tx.Exec(`DELETE FROM hazard_snapshots WHERE id NOT IN (SELECT snapshot FROM hazard_retrievals GROUP BY snapshot ORDER BY MAX(retrieved) DESC LIMIT 40); DELETE FROM hazard_retrievals WHERE snapshot NOT IN (SELECT id FROM hazard_snapshots); DELETE FROM hazard_retrievals WHERE rowid NOT IN (SELECT rowid FROM hazard_retrievals ORDER BY retrieved DESC LIMIT 1000);`)
	if e != nil {
		return d, e
	}
	return d, tx.Commit()
}
func (s *Service) latest(query string) (Snapshot, error) {
	var b []byte
	var d Snapshot
	e := s.db.QueryRow(`SELECT payload FROM hazard_snapshots WHERE query=? ORDER BY fetched DESC LIMIT 1`, query).Scan(&b)
	if e == nil {
		e = json.Unmarshal(b, &d)
	}
	return d, e
}
func (s *Service) fetch(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, fmt.Errorf("invalid provider request")
	}
	req.Header.Set("User-Agent", "HazardAtlas/0.3 local educational explorer")
	r, e := client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("provider connection failed or timed out")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("provider HTTP %d; no automatic retry", r.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024+1))
	if e != nil {
		return nil, fmt.Errorf("provider response interrupted")
	}
	if len(b) > 16*1024*1024 {
		return nil, fmt.Errorf("provider byte cap reached; incomplete")
	}
	return b, nil
}

const ttl = 15 * time.Minute

// GDACS is a severity overlay, not the event source, and its response time
// is erratic: 3.5 s, 40 s and over 120 s were all measured for the same
// request within minutes on 2026-11-28. A request therefore waits only
// gdacsWait for it. If the overlay has not arrived, the events are returned
// as "partial" and the fetch carries on in the background for up to
// gdacsDeadline; when it lands, the joined snapshot replaces the partial one
// and the next request receives it.
const (
	gdacsWait     = 8 * time.Second
	gdacsDeadline = 2 * time.Minute
)

// overlayRetry is how long a snapshot saved without its GDACS overlay counts
// as fresh. Holding it for the full ttl would leave every hazard unassessed
// for fifteen minutes after one slow response.
const overlayRetry = 2 * time.Minute

const overlayPending = "GDACS severity is still loading; hazards show as unassessed until it arrives."

type overlayResult struct {
	raw    []byte
	events []GDACSEvent
	err    error
}

// Retrieve fetches EONET's non-wildfire, non-earthquake categories and joins
// GDACS severity, behind the same rate-limited, TTL-cached "lane" gate
// internal/wildfire uses per provider — here there is one lane because both
// upstream calls are made together and cached as a single joined snapshot.
func (s *Service) Retrieve(ctx context.Context, days int) (result Snapshot, resultErr error) {
	if days <= 0 {
		days = 30
	}
	query := "hazards; all categories except wildfires and earthquakes; open and closed; trailing " + strconv.Itoa(days) + " UTC days"
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	defer func() {
		if resultErr == nil {
			s.gate.last = result
		}
	}()
	d := Snapshot{Schema: 1, Product: "EONET v3 + GDACS", Query: query, Records: []Record{}, Sources: []wildfire.Source{}}
	previous, cacheErr := s.latest(query)
	if time.Now().Before(s.gate.next) {
		if s.gate.last.Query == query && s.gate.last.State != "" {
			return s.gate.last, nil
		}
		if cacheErr == nil {
			return previous, nil
		}
		d.Error = "Provider request budget cooling down; try again after the refresh interval."
		return d, nil
	}
	if cacheErr == nil {
		t, _ := time.Parse(time.RFC3339Nano, previous.Fetched)
		fresh := ttl
		if previous.State == "partial" {
			fresh = overlayRetry
		}
		if time.Since(t) < fresh {
			return previous, nil
		}
	}
	s.gate.next = time.Now().Add(ttl)
	eonetURL := eonetEventsURL(days)
	to := time.Now().UTC().Format("2006-01-02")
	from := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
	gdacsURL := gdacsSearchURL(from, to)
	// The overlay starts alongside EONET so it adds no latency of its own. Its
	// context is detached from the request: a reader who navigates away must
	// not cancel a fetch whose result the next request will want.
	gdacsCtx, cancelGDACS := context.WithTimeout(context.WithoutCancel(ctx), gdacsDeadline)
	gdacsDone := make(chan overlayResult, 1)
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer cancelGDACS()
		raw, err := s.fetch(gdacsCtx, s.overlay, gdacsURL)
		var events []GDACSEvent
		if err == nil {
			events, err = ParseGDACS(raw)
		}
		gdacsDone <- overlayResult{raw, events, err}
	}()
	eonetRaw, err := s.fetch(ctx, s.client, eonetURL)
	var records []Record
	if err == nil {
		records, err = ParseEONET(eonetRaw)
		if err != nil && strings.Contains(err.Error(), "cap") {
			d.State = "partial"
			d.Error = err.Error()
			err = nil
		}
	}
	if err != nil {
		cancelGDACS()
		if cacheErr == nil {
			d = previous
			d.State = "stale"
		} else {
			d.State = "failed"
		}
		d.Error = err.Error()
		return d, nil
	}
	d.Sources = []wildfire.Source{{ID: "NASA EONET", URL: eonetURL}, {ID: "GDACS", URL: gdacsURL}}
	d.Complete = true
	if len(records) == 0 {
		// Nothing to assess, so the overlay is not worth waiting for.
		cancelGDACS()
		d.State = "empty"
		d.Fetched = time.Now().UTC().Format(time.RFC3339Nano)
		return s.save(d, joinedRaw(eonetRaw, nil))
	}
	wait := s.wait
	if wait <= 0 {
		wait = gdacsWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case g := <-gdacsDone:
		if g.err != nil {
			// Keep the EONET records with alertLevel "unknown" rather than
			// failing the whole snapshot when only the overlay is unavailable.
			s.gate.next = time.Now().Add(overlayRetry)
			d.State = "partial"
			d.Error = "GDACS severity overlay unavailable (" + g.err.Error() + "); every hazard shows as unassessed rather than a guessed severity."
			d.Records = Join(records, nil)
		} else {
			if d.State == "" {
				d.State = "ready"
			} // else: keep the "partial" state and error already set by an EONET record cap
			d.Records = Join(records, g.events)
		}
		d.Fetched = time.Now().UTC().Format(time.RFC3339Nano)
		return s.save(d, joinedRaw(eonetRaw, g.raw))
	case <-timer.C:
	}
	// Still loading: answer with the events now and finish the join later. No
	// new provider request is made until the background fetch has had its
	// full deadline.
	joined := d
	s.gate.next = time.Now().Add(gdacsDeadline + overlayRetry)
	s.background.Add(1)
	go s.finishOverlay(joined, records, eonetRaw, gdacsDone)
	d.State = "partial"
	d.Error = overlayPending
	d.Records = Join(records, nil)
	d.Fetched = time.Now().UTC().Format(time.RFC3339Nano)
	return s.save(d, joinedRaw(eonetRaw, nil))
}

// finishOverlay waits for a GDACS response that outlasted its request, then
// publishes the joined snapshot. On failure it reopens the gate so the next
// request can try again once the stored partial snapshot has aged out.
func (s *Service) finishOverlay(d Snapshot, records []Record, eonetRaw []byte, done <-chan overlayResult) {
	defer s.background.Done()
	g := <-done
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	if g.err != nil {
		s.gate.next = time.Now()
		return
	}
	if d.State == "" {
		d.State = "ready"
	}
	d.Records = Join(records, g.events)
	d.Fetched = time.Now().UTC().Format(time.RFC3339Nano)
	saved, err := s.save(d, joinedRaw(eonetRaw, g.raw))
	if err != nil {
		s.gate.next = time.Now()
		return
	}
	s.gate.last = saved
	s.gate.next = time.Now().Add(ttl)
}

// joinedRaw is the content a snapshot ID is derived from: both provider
// bodies, with a null GDACS member when the overlay was not available.
func joinedRaw(eonet, gdacs []byte) []byte {
	raw, _ := json.Marshal(struct {
		EONET json.RawMessage
		GDACS json.RawMessage
	}{eonet, gdacs})
	return raw
}

// Demo returns the frozen fixture snapshot. The fixtures are embedded and
// immutable, so they are parsed, joined and saved once per process and
// served from memory afterwards.
func (s *Service) Demo() (Snapshot, error) {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if s.demo != nil {
		return *s.demo, nil
	}
	d, e := s.buildDemo()
	if e != nil {
		return d, e
	}
	s.demo = &d
	return d, nil
}
func (s *Service) buildDemo() (Snapshot, error) {
	meta, _ := fixtures.ReadFile("testdata/provenance.json")
	var provenance struct{ Retrieved string }
	json.Unmarshal(meta, &provenance)
	d := Snapshot{Schema: 1, Product: "EONET v3 + GDACS", Fetched: provenance.Retrieved, Demo: true, State: "demo", Complete: true, Records: []Record{}}
	eonetRaw, _ := fixtures.ReadFile("testdata/eonet.json")
	gdacsRaw, _ := fixtures.ReadFile("testdata/gdacs.json")
	d.Query = "Frozen curated records, all categories except wildfires and earthquakes"
	records, e := ParseEONET(eonetRaw)
	if e != nil {
		return d, e
	}
	gdacs, e := ParseGDACS(gdacsRaw)
	if e != nil {
		return d, e
	}
	d.Records = Join(records, gdacs)
	d.Sources = []wildfire.Source{
		{ID: "NASA EONET", URL: "https://eonet.gsfc.nasa.gov/api/v3/events?status=open&days=30&limit=1000"},
		{ID: "GDACS", URL: "https://www.gdacs.org/gdacsapi/api/Events/geteventlist/SEARCH"},
	}
	return s.save(d, joinedRaw(eonetRaw, gdacsRaw))
}
func (s *Service) Handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var d Snapshot
	var err error
	if r.URL.Query().Get("demo") == "true" {
		d, err = s.Demo()
	} else {
		days := 30
		if v := r.URL.Query().Get("days"); v != "" {
			n, e := strconv.Atoi(v)
			if e != nil || n < 1 || n > 365 {
				http.Error(w, `{"error":"days must be an integer from 1 to 365"}`, 400)
				return
			}
			days = n
		}
		d, err = s.Retrieve(r.Context(), days)
	}
	if err != nil {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(d)
}
