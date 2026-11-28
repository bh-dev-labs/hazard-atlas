// Package wildfire keeps curated incidents distinct from satellite measurements.
package wildfire

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const Product = "VIIRS_NOAA20_NRT"
const MaxRecords = 50000

// Both errors accompany records that passed validation: the provider returned
// fewer than it holds, so the snapshot is kept and marked incomplete.
var (
	errEONETCap        = errors.New("EONET response reached the 1000-record cap; showing available incidents, retrieval incomplete")
	errCWFISActivePage = errors.New("CWFIS returned one page of a larger active-fire result; showing available fires, retrieval incomplete")
)

// CanadaBox is the coverage stated for CWFIS hotspot snapshots. The daily
// Fire M3 file spans North America, so rows outside it are dropped.
var CanadaBox = Query{West: -141, South: 41, East: -52, North: 83}

// Contains reports whether a point lies inside the query's bounds, including
// bounds that cross the antimeridian.
func (q Query) Contains(lon, lat float64) bool {
	if lat < q.South || lat > q.North {
		return false
	}
	if q.West > q.East {
		return lon >= q.West || lon <= q.East
	}
	return lon >= q.West && lon <= q.East
}

// cwfisActiveFiresURL selects only the record current at `at` for each fire.
// The layer is a versioned history: every status update is a separate row
// bounded by record_start and record_end, about 190,000 rows by late 2026,
// and GeoServer returns at most 10,000 of them in no useful order whatever
// count is requested. Unfiltered, the page was mostly superseded rows for
// fires that ended months earlier.
func cwfisActiveFiresURL(at time.Time) string {
	return "https://geoserver.cwfif.nrcan.gc.ca/geoserver/ows?service=WFS&version=2.0.0&request=GetFeature&typeNames=public:cwfif_national_activefires&outputFormat=application%2Fjson&count=10000&CQL_FILTER=" +
		strings.ReplaceAll(url.QueryEscape("record_end > "+at.UTC().Format("2006-01-02T15:04:05Z")), "+", "%20")
}

type Geometry struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
	Date        string          `json:"date"`
	Precision   string          `json:"precision"`
}
type Source struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}
type Incident struct {
	ID               string     `json:"id"`
	SourceID         string     `json:"sourceId"`
	Title            string     `json:"title"`
	Description      *string    `json:"description"`
	Closed           *string    `json:"closed"`
	Status           string     `json:"status"`
	Agency           string     `json:"agency,omitempty"`
	AreaHectares     *float64   `json:"areaHectares,omitempty"`
	PercentContained *float64   `json:"percentContained,omitempty"`
	ControlStatus    string     `json:"controlStatus,omitempty"`
	StatusDate       string     `json:"statusDate,omitempty"`
	Sources          []Source   `json:"sources"`
	Geometry         []Geometry `json:"geometry"`
}
type Detection struct {
	ID          string   `json:"id"`
	Acquisition string   `json:"acquisition"`
	Precision   string   `json:"precision"`
	Longitude   float64  `json:"longitude"`
	Latitude    float64  `json:"latitude"`
	Satellite   string   `json:"satellite"`
	Instrument  string   `json:"instrument"`
	Product     string   `json:"product"`
	Version     string   `json:"version"`
	Confidence  string   `json:"confidence"`
	DayNight    string   `json:"dayNight"`
	BrightI4    *float64 `json:"brightI4"`
	BrightI5    *float64 `json:"brightI5"`
	FRP         *float64 `json:"frp"`
	Scan        *float64 `json:"scan"`
	Track       *float64 `json:"track"`
	Agency      string   `json:"agency,omitempty"`
	SourceCode  string   `json:"sourceCode,omitempty"`
	Fuel        string   `json:"fuel,omitempty"`
	FWI         *float64 `json:"fwi,omitempty"`
	ROS         *float64 `json:"ros,omitempty"`
	HFI         *float64 `json:"hfi,omitempty"`
	SFC         *float64 `json:"sfc,omitempty"`
	TFC         *float64 `json:"tfc,omitempty"`
	// acquired is Acquisition as parsed by ParseFIRMS; unexported so the JSON
	// output is unchanged and callers need not re-parse the formatted string.
	acquired time.Time
}
type Query struct {
	West  float64 `json:"west"`
	South float64 `json:"south"`
	East  float64 `json:"east"`
	North float64 `json:"north"`
	Start string  `json:"start"`
	End   string  `json:"end,omitempty"`
	Days  int     `json:"days"`
}

func (q Query) Validate() error {
	for _, x := range []float64{q.West, q.South, q.East, q.North} {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("finite bounds required")
		}
	}
	width := q.East - q.West
	if width < 0 {
		width += 360
	}
	if q.West < -180 || q.West > 180 || q.East < -180 || q.East > 180 || q.South < -90 || q.North > 90 || q.South >= q.North || width <= 0 || width > 30 || q.North-q.South > 30 {
		return fmt.Errorf("choose a region at most 30 degrees wide and high")
	}
	if q.Days < 1 || q.Days > 5 {
		return fmt.Errorf("choose 1 to 5 UTC days")
	}
	d, e := time.Parse("2006-01-02", q.Start)
	if e != nil || d.After(time.Now().UTC()) {
		return fmt.Errorf("valid non-future UTC start date required")
	}
	if q.End != "" && q.End != d.AddDate(0, 0, q.Days-1).Format("2006-01-02") {
		return fmt.Errorf("end date must agree with start and number of UTC days")
	}
	return nil
}
func (q Query) Parts() []Query {
	if q.West <= q.East {
		return []Query{q}
	}
	a, b := q, q
	a.East = 180
	b.West = -180
	return []Query{a, b}
}
func hash(raw []byte) string { s := sha256.Sum256(raw); return hex.EncodeToString(s[:]) }

// hashPrefixed hashes prefix followed by raw without concatenating them, so
// a multi-megabyte provider body is not copied just to prepend its key.
func hashPrefixed(prefix string, raw []byte) string {
	h := sha256.New()
	io.WriteString(h, prefix)
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}
func validPoint(p []float64) bool {
	return len(p) == 2 && !math.IsNaN(p[0]) && !math.IsNaN(p[1]) && math.Abs(p[0]) <= 180 && math.Abs(p[1]) <= 90
}
func validateGeometry(g Geometry) bool {
	if g.Type == "Point" {
		var p []float64
		return json.Unmarshal(g.Coordinates, &p) == nil && validPoint(p)
	}
	if g.Type == "Polygon" {
		var rings [][][]float64
		if json.Unmarshal(g.Coordinates, &rings) != nil || len(rings) == 0 {
			return false
		}
		for _, r := range rings {
			if len(r) < 4 {
				return false
			}
			for _, p := range r {
				if !validPoint(p) {
					return false
				}
			}
			a, b := r[0], r[len(r)-1]
			if a[0] != b[0] || a[1] != b[1] {
				return false
			}
		}
		return true
	}
	return false
}
func ParseEONET(raw []byte) ([]Incident, error) {
	var v struct {
		Events []struct {
			ID          string
			Title       string
			Description *string
			Closed      *string
			Sources     []Source
			Categories  []struct{ ID string }
			Geometry    []Geometry
		}
	}
	if e := json.Unmarshal(raw, &v); e != nil || v.Events == nil {
		return nil, fmt.Errorf("invalid EONET event envelope")
	}
	if len(v.Events) > 1000 {
		return nil, fmt.Errorf("EONET response exceeds the 1000-record cap")
	}
	out := []Incident{}
	seen := map[string]bool{}
	for _, e := range v.Events {
		fire := false
		for _, c := range e.Categories {
			fire = fire || c.ID == "wildfires"
		}
		if !fire {
			continue
		}
		if e.ID == "" || e.Title == "" || len(e.Geometry) == 0 {
			return nil, fmt.Errorf("invalid EONET incident")
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("duplicate EONET ID")
		}
		seen[e.ID] = true
		status := "open"
		if e.Closed != nil {
			status = "closed"
			if _, err := time.Parse(time.RFC3339, *e.Closed); err != nil {
				return nil, fmt.Errorf("invalid closed date")
			}
		}
		for i := range e.Geometry {
			g := &e.Geometry[i]
			if !validateGeometry(*g) {
				return nil, fmt.Errorf("invalid EONET geometry")
			}
			t, err := time.Parse(time.RFC3339, g.Date)
			if err != nil {
				t, err = time.Parse("2006-01-02", g.Date)
			}
			if err != nil {
				return nil, fmt.Errorf("invalid geometry date")
			}
			g.Precision = "second"
			if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
				g.Precision = "day"
				g.Date = t.Format("2006-01-02")
			}
		}
		sort.SliceStable(e.Geometry, func(i, j int) bool { return e.Geometry[i].Date < e.Geometry[j].Date })
		out = append(out, Incident{ID: "eonet:" + e.ID, SourceID: e.ID, Title: e.Title, Description: e.Description, Closed: e.Closed, Status: status, Sources: e.Sources, Geometry: e.Geometry})
	}
	if len(v.Events) == 1000 {
		return out, errEONETCap
	}
	return out, nil
}

// ParseCWFISActiveFires reads the CWFIF GeoServer FeatureCollection for
// agency-reported active fires. These are reported incident locations, not
// satellite detections and not fire-perimeter geometry.
func ParseCWFISActiveFires(raw []byte) ([]Incident, error) {
	type feature struct {
		ID         string `json:"id"`
		Properties struct {
			NationalFireID   string   `json:"national_fire_id"`
			AgencyFireID     string   `json:"agency_fire_id"`
			AgencyCode       string   `json:"agency_code"`
			Latitude         float64  `json:"latitude"`
			Longitude        float64  `json:"longitude"`
			FireSize         *float64 `json:"fire_size"`
			PercentContained *float64 `json:"percent_contained"`
			ControlStatus    string   `json:"stage_of_control_status"`
			StatusDate       string   `json:"status_date"`
			ReportDate       string   `json:"situation_report_date"`
		} `json:"properties"`
	}
	// numberMatched is a count, or the string "unknown" when GeoServer skips
	// counting, hence the untyped field.
	var v struct {
		Features      []feature `json:"features"`
		NumberMatched any       `json:"numberMatched"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Features == nil {
		return nil, fmt.Errorf("invalid CWFIS active-fire envelope")
	}
	matched, counted := v.NumberMatched.(float64)
	truncated := counted && int(matched) > len(v.Features)
	if len(v.Features) > MaxRecords {
		return nil, fmt.Errorf("CWFIS active-fire record cap reached; incomplete")
	}
	out := make([]Incident, 0, len(v.Features))
	seen := map[string]int{}
	const sourceURL = "https://geoserver.cwfif.nrcan.gc.ca/geoserver/ows?service=WFS&version=2.0.0&request=GetFeature&typeNames=public:cwfif_national_activefires&outputFormat=application/json"
	for _, f := range v.Features {
		p := f.Properties
		key := p.NationalFireID
		if key == "" {
			key = p.AgencyFireID
		}
		if key == "" {
			key = f.ID
		}
		if key == "" || !validPoint([]float64{p.Longitude, p.Latitude}) {
			return nil, fmt.Errorf("invalid CWFIS active-fire record")
		}
		statusDate := p.StatusDate
		if statusDate == "" {
			statusDate = p.ReportDate
		}
		if _, err := time.Parse(time.RFC3339, statusDate); err != nil {
			return nil, fmt.Errorf("invalid CWFIS active-fire status date")
		}
		title := key
		if p.AgencyCode != "" {
			title = p.AgencyCode + " · " + key
		}
		geometry, _ := json.Marshal([]float64{p.Longitude, p.Latitude})
		incident := Incident{
			ID: "cwfis-active:" + key, SourceID: key, Title: title,
			Status: "open", Agency: p.AgencyCode, AreaHectares: nonNegative(p.FireSize),
			PercentContained: nonNegative(p.PercentContained), ControlStatus: p.ControlStatus,
			StatusDate: statusDate, Sources: []Source{{ID: "Natural Resources Canada CWFIS", URL: sourceURL}},
			Geometry: []Geometry{{Type: "Point", Coordinates: geometry, Date: statusDate, Precision: "second"}},
		}
		if at, ok := seen[key]; ok {
			if incident.StatusDate > out[at].StatusDate {
				out[at] = incident
			}
		} else {
			seen[key] = len(out)
			out = append(out, incident)
		}
	}
	if truncated {
		return out, errCWFISActivePage
	}
	return out, nil
}

func nonNegative(v *float64) *float64 {
	if v == nil || *v < 0 || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return v
}

func ParseFIRMS(raw []byte) ([]Detection, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("missing FIRMS CSV header")
	}
	columns := map[string]int{}
	for i, h := range header {
		h = strings.TrimSpace(h)
		if _, ok := columns[h]; ok {
			return nil, fmt.Errorf("duplicate CSV header")
		}
		columns[h] = i
	}
	for _, k := range []string{"latitude", "longitude", "acq_date", "acq_time", "satellite", "confidence", "version", "bright_ti4", "bright_ti5", "frp", "scan", "track", "daynight"} {
		if _, ok := columns[k]; !ok {
			return nil, fmt.Errorf("missing FIRMS column %s", k)
		}
	}
	out := []Detection{}
	seen := map[string]int{}
	count := 0
	for {
		row, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, fmt.Errorf("malformed FIRMS CSV")
		}
		count++
		if count > MaxRecords {
			return nil, fmt.Errorf("FIRMS record cap reached; incomplete")
		}
		get := func(k string) string { return strings.TrimSpace(row[columns[k]]) }
		num := func(k string) (*float64, error) {
			s := get(k)
			if s == "" {
				return nil, nil
			}
			v, e := strconv.ParseFloat(s, 64)
			if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("invalid numeric field %s", k)
			}
			return &v, nil
		}
		lon, e := num("longitude")
		if e != nil {
			return nil, e
		}
		lat, e := num("latitude")
		if e != nil || lon == nil || lat == nil || !validPoint([]float64{*lon, *lat}) {
			return nil, fmt.Errorf("invalid detection coordinates")
		}
		clock := get("acq_time")
		if len(clock) < 4 {
			clock = strings.Repeat("0", 4-len(clock)) + clock
		}
		t, e := time.Parse("2006-01-02 1504", get("acq_date")+" "+clock)
		if e != nil {
			return nil, fmt.Errorf("invalid acquisition date/time")
		}
		if get("satellite") != "N20" && get("satellite") != "NOAA-20" {
			return nil, fmt.Errorf("unexpected satellite for NOAA-20 product")
		}
		conf := get("confidence")
		switch conf {
		case "l":
			conf = "low"
		case "n":
			conf = "nominal"
		case "h":
			conf = "high"
		}
		if conf != "low" && conf != "nominal" && conf != "high" {
			return nil, fmt.Errorf("unknown VIIRS confidence")
		}
		if get("version") == "" || (get("daynight") != "D" && get("daynight") != "N") {
			return nil, fmt.Errorf("invalid product metadata")
		}
		d := Detection{acquired: t.UTC(), Acquisition: t.UTC().Format(time.RFC3339), Precision: "minute", Longitude: *lon, Latitude: *lat, Satellite: "NOAA-20", Instrument: "VIIRS", Product: Product, Version: get("version"), Confidence: conf, DayNight: get("daynight")}
		dests := [...]**float64{&d.BrightI4, &d.BrightI5, &d.FRP, &d.Scan, &d.Track}
		for i, k := range firmsMeasurements {
			dest := dests[i]
			v, e := num(k)
			if e != nil {
				return nil, e
			}
			if v != nil && *v < 0 {
				return nil, fmt.Errorf("negative measurement %s", k)
			}
			*dest = v
		}
		identity := fmt.Sprintf("%s|%s|%s|%.8f|%.8f|%s", Product, d.Satellite, d.Acquisition, d.Longitude, d.Latitude, d.Version)
		d.ID = "firms:" + hash([]byte(identity))
		if at, ok := seen[d.ID]; ok {
			out[at] = d
		} else {
			seen[d.ID] = len(out)
			out = append(out, d)
		}
	}
	return out, nil
}

// Optional numeric columns, in the order of the destination fields each
// parser lists per row; package-level so no map is allocated per CSV record.
var (
	firmsMeasurements = [...]string{"bright_ti4", "bright_ti5", "frp", "scan", "track"}
	cwfisMeasurements = [...]string{"fwi", "ros", "hfi", "sfc", "tfc"}
)

// ParseCWFISHotspots reads the public Canadian Wildland Fire Information
// System Fire M3 daily hotspot CSV. These are satellite observations with
// Canada-specific fire-weather attributes, not agency incident records.
func ParseCWFISHotspots(raw []byte) ([]Detection, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("missing CWFIS CSV header")
	}
	columns := map[string]int{}
	for i, h := range header {
		name := strings.TrimSpace(h)
		if _, exists := columns[name]; exists {
			return nil, fmt.Errorf("duplicate CWFIS column")
		}
		columns[name] = i
	}
	for _, k := range []string{"lat", "lon", "rep_date", "source", "sensor", "fwi", "estarea"} {
		if _, ok := columns[k]; !ok {
			return nil, fmt.Errorf("missing CWFIS column %s", k)
		}
	}
	get := func(row []string, k string) string {
		if i, ok := columns[k]; ok {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	out := []Detection{}
	seen := map[string]int{}
	for n := 0; ; n++ {
		row, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, fmt.Errorf("malformed CWFIS CSV")
		}
		if n >= MaxRecords {
			return nil, fmt.Errorf("CWFIS record cap reached; incomplete")
		}
		lat, e1 := strconv.ParseFloat(get(row, "lat"), 64)
		lon, e2 := strconv.ParseFloat(get(row, "lon"), 64)
		if e1 != nil || e2 != nil || !validPoint([]float64{lon, lat}) {
			return nil, fmt.Errorf("invalid CWFIS coordinates")
		}
		t, e := time.Parse("2006-01-02 15:04:05", get(row, "rep_date"))
		if e != nil {
			return nil, fmt.Errorf("invalid CWFIS report time")
		}
		identity := fmt.Sprintf("CWFIS_FIREM3|%s|%s|%s|%.8f|%.8f", get(row, "sensor"), get(row, "source"), t.UTC().Format(time.RFC3339), lon, lat)
		d := Detection{ID: "cwfis:" + hash([]byte(identity)), Acquisition: t.UTC().Format(time.RFC3339), Precision: "second", Longitude: lon, Latitude: lat, Satellite: get(row, "satellite"), SourceCode: get(row, "source"), Agency: get(row, "agency"), Fuel: get(row, "fuel"), Instrument: get(row, "sensor"), Product: "CWFIS_FIREM3_HOTSPOTS", Version: "daily", Confidence: "unknown", DayNight: "unknown"}
		dests := [...]**float64{&d.FWI, &d.ROS, &d.HFI, &d.SFC, &d.TFC}
		for i, k := range cwfisMeasurements {
			dest := dests[i]
			value := get(row, k)
			if value == "" {
				continue
			}
			v, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("invalid CWFIS measurement %s", k)
			}
			// Negative provider sentinel values are unavailable, not measurements.
			if v >= 0 {
				*dest = &v
			}
		}
		if at, ok := seen[d.ID]; ok {
			out[at] = d
		} else {
			seen[d.ID] = len(out)
			out = append(out, d)
		}
	}
	return out, nil
}
