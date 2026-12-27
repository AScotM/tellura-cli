// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestSolarSeasons(t *testing.T) {
	tests := []struct {
		date string
		want float64
	}{
		{"2026-03-20T15:00:00Z", 0},
		{"2026-06-21T09:00:00Z", 23.44},
		{"2026-12-21T21:00:00Z", -23.44},
	}
	for _, tc := range tests {
		s := solarReport(at(tc.date), vilnius)
		if math.Abs(s.SubsolarPoint.Latitude-tc.want) > 0.3 {
			t.Errorf("%s: declination %.3f, expected near %.2f", tc.date, s.SubsolarPoint.Latitude, tc.want)
		}
		if s.DistanceAU < 0.982 || s.DistanceAU > 1.018 || s.OrbitalSpeedKMPS < 29 || s.OrbitalSpeedKMPS > 31 {
			t.Errorf("implausible orbit: %+v", s)
		}
	}
}

func TestSolarGeometry(t *testing.T) {
	s := solarReport(at("2026-12-27T06:00:00Z"), vilnius)
	antipode := Coordinates{-s.SubsolarPoint.Latitude, wrapLongitude(s.SubsolarPoint.Longitude + 180)}
	if math.Abs(solarElevation(s.SubsolarPoint, s.SubsolarPoint)-90) > 0.0001 {
		t.Fatal("solar elevation at subsolar point should be 90°")
	}
	if math.Abs(solarElevation(antipode, s.SubsolarPoint)+90) > 0.0001 {
		t.Fatal("solar elevation at antipode should be -90°")
	}
	if daylightHours(0, 23.44) != 12 || daylightHours(85, 23.44) != 24 || daylightHours(85, -23.44) != 0 {
		t.Fatal("incorrect geometric day lengths")
	}
	if wrapLongitude(181) != -179 || wrapLongitude(-181) != 179 {
		t.Fatal("invalid longitude normalization")
	}
}

func TestCoordinates(t *testing.T) {
	for _, point := range []Coordinates{{91, 0}, {-91, 0}, {0, 181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if point.validate() == nil {
			t.Errorf("accepted invalid coordinates: %+v", point)
		}
	}
	if err := (Coordinates{90, -180}).validate(); err != nil {
		t.Fatal(err)
	}
}

func TestUTC(t *testing.T) {
	for _, s := range []string{"2026-12-23 21:58:15", "2026-12-23T21:58:15Z", "2026-12-23T23:58:15+02:00"} {
		got, err := parseUTC(s)
		if err != nil || !got.Equal(at("2026-12-23T21:58:15Z")) {
			t.Errorf("%q: %v, %v", s, got, err)
		}
	}
	if _, err := parseUTC("invalid"); err == nil {
		t.Fatal("accepted invalid timestamp")
	}
}

func snapshot(t *testing.T, name string) ([]byte, FeedInfo) {
	t.Helper()
	raw, meta, err := getFeed(context.Background(), nil, "https://example.invalid", name, true)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Mode != "archive" || meta.RetrievedAt.IsZero() {
		t.Fatalf("snapshot lacks provenance: %+v", meta)
	}
	return raw, meta
}

func TestEarthquakeArchive(t *testing.T) {
	raw, meta := snapshot(t, "quakes-week.json")
	all, err := parseEarthquakes(raw, meta, "7d", 2.5, 0)
	if err != nil || all.MatchingEvents == 0 || all.MaxMagnitude == nil {
		t.Fatalf("archive parse: %+v, %v", all, err)
	}
	filtered, err := parseEarthquakes(raw, meta, "7d", 4, 3)
	if err != nil || len(filtered.Events) > 3 || filtered.MatchingEvents > all.MatchingEvents {
		t.Fatalf("invalid filtered report: %+v, %v", filtered, err)
	}
	for i, event := range filtered.Events {
		if event.Magnitude < 4 || (i > 0 && event.Time.After(filtered.Events[i-1].Time)) {
			t.Fatalf("invalid event: %+v", event)
		}
	}
	empty, err := parseEarthquakes(raw, meta, "7d", 10, 0)
	if err != nil || empty.MatchingEvents != 0 || empty.MaxMagnitude != nil || empty.Events == nil {
		t.Fatalf("invalid empty result: %+v, %v", empty, err)
	}
}

func TestEarthquakeMissingValues(t *testing.T) {
	raw := []byte(`{"type":"FeatureCollection","metadata":{"generated":1000},"features":[
	  {"properties":{"type":"earthquake","mag":null,"time":1000},"geometry":{"type":"Point","coordinates":[10,20,5]}},
	  {"properties":{"type":"earthquake","mag":4,"time":1000},"geometry":{"type":"Point","coordinates":[null,20]}},
	  {"properties":{"type":"quarry blast","mag":4,"time":1000},"geometry":{"type":"Point","coordinates":[10,20]}},
	  {"properties":{"type":"earthquake","mag":4,"time":1000},"geometry":{"type":"Point","coordinates":[10,20]}}
	]}`)
	result, err := parseEarthquakes(raw, FeedInfo{}, "24h", 2.5, 0)
	if err != nil || len(result.Events) != 1 || result.Events[0].DepthKM != nil {
		t.Fatalf("missing fields incorrectly handled: %+v, %v", result, err)
	}
}

func TestKPArchiveAndLegacy(t *testing.T) {
	raw, meta := snapshot(t, "kp.json")
	report, err := parseKP(raw, meta, 3)
	if err != nil || len(report.History) != 3 || report.Latest.KP > 9 || report.Latest.KP < 0 {
		t.Fatalf("invalid Kp report: %+v, %v", report, err)
	}
	legacy := []byte(`[["time_tag","Kp"],["2026-12-27 03:00:00","5.33"],["2026-12-27 00:00:00","0"],["2026-12-27 06:00:00",null]]`)
	report, err = parseKP(legacy, meta, 0)
	if err != nil || len(report.History) != 2 || report.History[0].KP != 0 || report.Latest.KP != 5.33 ||
		!strings.HasPrefix(report.Classification, "G1") {
		t.Fatalf("legacy data incorrect: %+v, %v", report, err)
	}
	if _, err := parseKP([]byte(`[{"time_tag":"2026-12-27T00:00:00","Kp":null}]`), meta, 0); err == nil {
		t.Fatal("accepted missing Kp as zero")
	}
}

func TestWeatherArchive(t *testing.T) {
	raw, meta := snapshot(t, "weather-vilnius.json")
	report, err := parseWeather(raw, meta, vilnius)
	if err != nil || report.TemperatureC == nil || report.ModelTime.IsZero() || report.WeatherCode == nil {
		t.Fatalf("invalid weather snapshot: %+v, %v", report, err)
	}
	missing := []byte(`{"latitude":0,"longitude":0,"current":{"time":"2026-12-27T00:00","temperature_2m":0,"weather_code":0}}`)
	report, err = parseWeather(missing, meta, Coordinates{})
	if err != nil || report.TemperatureC == nil || *report.TemperatureC != 0 || report.HumidityPct != nil || report.Description != "Clear sky" {
		t.Fatalf("missing values or zero incorrectly handled: %+v, %v", report, err)
	}
}

func TestEPICArchive(t *testing.T) {
	raw, meta := snapshot(t, "epic-archive.json")
	report, err := parseEPIC(raw, meta, 1)
	if err != nil || report.AvailableImages != 3 || len(report.Images) != 1 ||
		!strings.HasPrefix(report.Images[0].ImageURL, "https://epic.gsfc.nasa.gov/archive/natural/2026/12/23/jpg/") {
		t.Fatalf("invalid EPIC archive report: %+v, %v", report, err)
	}
	if _, err := parseEPIC([]byte(`[{"image":"../bad","date":"2026-12-23 21:58:15"}]`), meta, 0); err == nil {
		t.Fatal("accepted invalid image path")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestHTTPValidation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
		wantError  bool
	}{
		{"valid", 200, `{"ok":true}`, false},
		{"status failure", 503, `{"error":"unavailable"}`, true},
		{"invalid JSON", 200, "bad", true},
		{"too large", 200, strings.Repeat(" ", maxBody+1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("User-Agent") != "Tellura-CLI/"+version {
					t.Fatal("missing user agent")
				}
				return &http.Response{StatusCode: tc.statusCode, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			_, err := fetchJSON(context.Background(), client, "https://example.invalid")
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestCLI(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("network deliberately disabled in test")
	})}
	for _, args := range [][]string{
		{"solar", "--json"}, {"earthquakes", "--offline", "--json"},
		{"--json", "geomagnetic", "--offline"}, {"weather", "--offline", "--json"},
		{"epic", "--offline", "--json"},
	} {
		var out, diagnostics bytes.Buffer
		if code := run(context.Background(), args, &out, &diagnostics, client, at("2026-12-27T06:00:00Z")); code != 0 ||
			!json.Valid(out.Bytes()) || diagnostics.Len() != 0 {
			t.Fatalf("%v: exit %d output %q, diagnostics %q", args, code, out.String(), diagnostics.String())
		}
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"solar", "--lat", "50"}, 2},
		{[]string{"solar", "--lat", "100", "--lon", "0"}, 2},
		{[]string{"solar", "--at", "nonsense"}, 2},
		{[]string{"earthquakes", "--min-mag", "1.5"}, 2},
		{[]string{"geomagnetic", "--history", "-1"}, 2},
		{[]string{"weather", "--offline", "--lat", "0", "--lon", "0"}, 2},
		{[]string{"epic"}, 1},
		{[]string{"solar", "--help"}, 0},
	} {
		var out, diagnostics bytes.Buffer
		if code := run(context.Background(), tc.args, &out, &diagnostics, client, at("2026-12-27T06:00:00Z")); code != tc.code {
			t.Errorf("%v: exit %d, want %d", tc.args, code, tc.code)
		}
	}
}

func TestHumanOutput(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"solar"}, "Geometric daylight"},
		{[]string{"earthquakes", "--offline"}, "Matching earthquakes"},
		{[]string{"geomagnetic", "--offline"}, "Estimated planetary Kp"},
		{[]string{"weather", "--offline"}, "Model time"},
		{[]string{"epic", "--offline"}, "Image"},
	} {
		var out, diagnostics bytes.Buffer
		code := run(context.Background(), tc.args, &out, &diagnostics, nil, at("2026-12-27T06:00:00Z"))
		if code != 0 || !strings.Contains(strings.ToLower(out.String()), strings.ToLower(tc.want)) || diagnostics.Len() != 0 {
			t.Errorf("%v: exit %d: %s (%s)", tc.args, code, out.String(), diagnostics.String())
		}
		if len(tc.args) > 1 && !strings.Contains(out.String(), "ARCHIVE") {
			t.Errorf("%v: missing archive marker", tc.args)
		}
	}
}
