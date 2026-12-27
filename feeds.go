// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	epicURL    = "https://epic.gsfc.nasa.gov/api/natural"
	usgsBase   = "https://earthquake.usgs.gov/earthquakes/feed/v1.0/summary/2.5_"
	kpURL      = "https://services.swpc.noaa.gov/products/noaa-planetary-k-index.json"
	weatherURL = "https://api.open-meteo.com/v1/forecast"
	maxBody    = 16 * 1024 * 1024
)

// Bundled data is a dated, genuine archive, available only via --offline.
//
//go:embed snapshots/*.json
var snapshots embed.FS

type FeedInfo struct {
	Source      string    `json:"source"`
	Mode        string    `json:"mode"`
	RetrievedAt time.Time `json:"retrieved_at"`
}

type archive struct {
	RetrievedAt time.Time       `json:"retrieved_at"`
	Data        json.RawMessage `json:"data"`
	Items       json.RawMessage `json:"items"`
}

// Read a fully bounded HTTP response and reject HTTP and JSON errors.
func fetchJSON(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Tellura-CLI/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("response exceeds %d bytes", maxBody)
	}
	if !json.Valid(body) {
		return nil, fmt.Errorf("invalid JSON response")
	}
	return body, nil
}

func getFeed(ctx context.Context, client *http.Client, address, file string, offline bool) ([]byte, FeedInfo, error) {
	info := FeedInfo{Source: address, Mode: "live"}
	if !offline {
		data, err := fetchJSON(ctx, client, address)
		if err != nil {
			return nil, info, err
		}
		info.RetrievedAt = time.Now().UTC()
		return data, info, nil
	}

	info.Mode = "archive"
	raw, err := snapshots.ReadFile("snapshots/" + file)
	if err != nil {
		return nil, info, fmt.Errorf("no bundled snapshot: %w", err)
	}
	var saved archive
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, info, fmt.Errorf("read bundled snapshot: %w", err)
	}
	info.RetrievedAt = saved.RetrievedAt.UTC()
	data := saved.Data
	if len(data) == 0 {
		data = saved.Items
	}
	if len(data) == 0 || info.RetrievedAt.IsZero() {
		return nil, info, fmt.Errorf("invalid bundled snapshot")
	}
	return data, info, nil
}

func parseUTC(value string) (time.Time, error) {
	for _, layout := range []string{
		time.RFC3339Nano, "2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999", "2006-01-02T15:04",
	} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", value)
}

// USGS earthquake records.

type Earthquake struct {
	ID        string      `json:"id"`
	Magnitude float64     `json:"magnitude"`
	Place     string      `json:"place"`
	Time      time.Time   `json:"time"`
	Location  Coordinates `json:"location"`
	DepthKM   *float64    `json:"depth_km"`
	URL       string      `json:"url,omitempty"`
}

type EarthquakeReport struct {
	Feed           FeedInfo     `json:"feed"`
	GeneratedAt    time.Time    `json:"feed_generated_at"`
	Period         string       `json:"period"`
	MinMagnitude   float64      `json:"min_magnitude"`
	MatchingEvents int          `json:"matching_events"`
	MaxMagnitude   *float64     `json:"max_magnitude"`
	Events         []Earthquake `json:"events"`
}

type usgsResponse struct {
	Type     string `json:"type"`
	Metadata struct {
		Generated int64 `json:"generated"`
	} `json:"metadata"`
	Features []struct {
		ID         string `json:"id"`
		Properties struct {
			Mag   *float64 `json:"mag"`
			Place string   `json:"place"`
			Time  int64    `json:"time"`
			URL   string   `json:"url"`
			Type  string   `json:"type"`
		} `json:"properties"`
		Geometry struct {
			Type        string     `json:"type"`
			Coordinates []*float64 `json:"coordinates"`
		} `json:"geometry"`
	} `json:"features"`
}

func parseEarthquakes(raw []byte, info FeedInfo, period string, minimum float64, limit int) (EarthquakeReport, error) {
	result := EarthquakeReport{Feed: info, Period: period, MinMagnitude: minimum, Events: []Earthquake{}}
	var data usgsResponse
	if err := json.Unmarshal(raw, &data); err != nil {
		return result, fmt.Errorf("decode USGS feed: %w", err)
	}
	if data.Type != "FeatureCollection" || data.Metadata.Generated <= 0 || data.Features == nil {
		return result, fmt.Errorf("invalid USGS feature collection")
	}
	result.GeneratedAt = time.UnixMilli(data.Metadata.Generated).UTC()

	for _, feature := range data.Features {
		p, g := feature.Properties, feature.Geometry
		if p.Type != "earthquake" || p.Mag == nil || *p.Mag < minimum || p.Time <= 0 ||
			g.Type != "Point" || len(g.Coordinates) < 2 || g.Coordinates[0] == nil || g.Coordinates[1] == nil {
			continue
		}
		location := Coordinates{Latitude: *g.Coordinates[1], Longitude: *g.Coordinates[0]}
		if location.validate() != nil {
			continue
		}
		var depth *float64
		if len(g.Coordinates) >= 3 {
			depth = g.Coordinates[2]
		}
		place := p.Place
		if place == "" {
			place = "Location unspecified"
		}
		event := Earthquake{
			ID: feature.ID, Magnitude: *p.Mag, Place: place,
			Time: time.UnixMilli(p.Time).UTC(), Location: location, DepthKM: depth,
			URL: p.URL,
		}
		result.Events = append(result.Events, event)
		if result.MaxMagnitude == nil || event.Magnitude > *result.MaxMagnitude {
			magnitude := event.Magnitude
			result.MaxMagnitude = &magnitude
		}
	}

	sort.SliceStable(result.Events, func(i, j int) bool {
		return result.Events[i].Time.After(result.Events[j].Time)
	})
	result.MatchingEvents = len(result.Events)
	if limit > 0 && len(result.Events) > limit {
		result.Events = result.Events[:limit]
	}
	return result, nil
}

// NOAA planetary Kp. Both current object records and older array rows supported.

type KPReading struct {
	Time time.Time `json:"time"`
	KP   float64   `json:"kp"`
}

type KPReport struct {
	Feed           FeedInfo    `json:"feed"`
	Latest         KPReading   `json:"latest"`
	Classification string      `json:"classification"`
	History        []KPReading `json:"history"`
}

func jsonNumber(value json.RawMessage) (float64, bool) {
	if len(value) == 0 || string(value) == "null" {
		return 0, false
	}
	var number float64
	if err := json.Unmarshal(value, &number); err == nil {
		return number, finite(number)
	}
	var str string
	if err := json.Unmarshal(value, &str); err != nil {
		return 0, false
	}
	number, err := strconv.ParseFloat(str, 64)
	return number, err == nil && finite(number)
}

func kpClassification(kp float64) string {
	switch {
	case kp >= 9:
		return "G5 - extreme storm level"
	case kp >= 8:
		return "G4 - severe storm level"
	case kp >= 7:
		return "G3 - strong storm level"
	case kp >= 6:
		return "G2 - moderate storm level"
	case kp >= 5:
		return "G1 - minor storm level"
	case kp >= 4:
		return "Active conditions"
	default:
		return "Quiet to unsettled"
	}
}

func parseKP(raw []byte, info FeedInfo, history int) (KPReport, error) {
	result := KPReport{Feed: info, History: []KPReading{}}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return result, fmt.Errorf("decode NOAA feed: %w", err)
	}
	for _, row := range rows {
		var timestamp string
		var reading json.RawMessage
		if len(row) == 0 {
			continue
		}
		if row[0] == '[' {
			var columns []json.RawMessage
			if json.Unmarshal(row, &columns) != nil || len(columns) < 2 {
				continue
			}
			_ = json.Unmarshal(columns[0], &timestamp)
			reading = columns[1]
		} else {
			var record struct {
				Time string          `json:"time_tag"`
				KP   json.RawMessage `json:"Kp"`
			}
			if json.Unmarshal(row, &record) != nil {
				continue
			}
			timestamp, reading = record.Time, record.KP
		}
		t, err := parseUTC(timestamp)
		kp, ok := jsonNumber(reading)
		if err != nil || !ok || kp < 0 || kp > 9 {
			continue
		}
		result.History = append(result.History, KPReading{Time: t, KP: kp})
	}
	if len(result.History) == 0 {
		return result, fmt.Errorf("NOAA feed contains no valid Kp values")
	}
	sort.SliceStable(result.History, func(i, j int) bool {
		return result.History[i].Time.Before(result.History[j].Time)
	})
	result.Latest = result.History[len(result.History)-1]
	result.Classification = kpClassification(result.Latest.KP)
	if history > 0 && len(result.History) > history {
		result.History = result.History[len(result.History)-history:]
	}
	return result, nil
}

// Open-Meteo modeled current conditions. Missing data remains null in JSON.

type WeatherReport struct {
	Feed          FeedInfo    `json:"feed"`
	Requested     Coordinates `json:"requested_location"`
	ModelLocation Coordinates `json:"model_location"`
	ModelTime     time.Time   `json:"model_time"`
	TemperatureC  *float64    `json:"temperature_c"`
	HumidityPct   *float64    `json:"relative_humidity_pct"`
	CloudCoverPct *float64    `json:"cloud_cover_pct"`
	PressureHPa   *float64    `json:"sea_level_pressure_hpa"`
	WindSpeedKMH  *float64    `json:"wind_speed_km_h"`
	WeatherCode   *int        `json:"weather_code"`
	Description   string      `json:"description"`
	SourceType    string      `json:"source_type"`
}

func weatherAddress(location Coordinates) string {
	query := url.Values{
		"latitude":         {strconv.FormatFloat(location.Latitude, 'f', -1, 64)},
		"longitude":        {strconv.FormatFloat(location.Longitude, 'f', -1, 64)},
		"current":          {"temperature_2m,relative_humidity_2m,cloud_cover,pressure_msl,wind_speed_10m,weather_code"},
		"timezone":         {"UTC"},
		"temperature_unit": {"celsius"},
		"wind_speed_unit":  {"kmh"},
	}
	return weatherURL + "?" + query.Encode()
}

func weatherDescription(code *int) string {
	if code == nil {
		return "Unavailable"
	}
	switch *code {
	case 0:
		return "Clear sky"
	case 1:
		return "Mainly clear"
	case 2:
		return "Partly cloudy"
	case 3:
		return "Overcast"
	case 45, 48:
		return "Fog"
	case 51, 53, 55, 56, 57:
		return "Drizzle"
	case 61, 63, 65, 66, 67, 80, 81, 82:
		return "Rain"
	case 71, 73, 75, 77, 85, 86:
		return "Snow"
	case 95, 96, 99:
		return "Thunderstorm"
	default:
		return "Unrecognized weather code"
	}
}

func parseWeather(raw []byte, info FeedInfo, location Coordinates) (WeatherReport, error) {
	result := WeatherReport{Feed: info, Requested: location, SourceType: "Modeled current conditions"}
	var data struct {
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Current   *struct {
			Time        string   `json:"time"`
			Temperature *float64 `json:"temperature_2m"`
			Humidity    *float64 `json:"relative_humidity_2m"`
			CloudCover  *float64 `json:"cloud_cover"`
			Pressure    *float64 `json:"pressure_msl"`
			WindSpeed   *float64 `json:"wind_speed_10m"`
			Code        *int     `json:"weather_code"`
		} `json:"current"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return result, fmt.Errorf("decode Open-Meteo response: %w", err)
	}
	if data.Current == nil || data.Latitude == nil || data.Longitude == nil {
		return result, fmt.Errorf("Open-Meteo response has no current conditions or model coordinates")
	}
	modelTime, err := parseUTC(data.Current.Time)
	if err != nil {
		return result, err
	}
	current := data.Current
	result.ModelLocation = Coordinates{Latitude: *data.Latitude, Longitude: *data.Longitude}
	if err := result.ModelLocation.validate(); err != nil {
		return result, err
	}
	result.ModelTime = modelTime
	result.TemperatureC, result.HumidityPct, result.CloudCoverPct = current.Temperature, current.Humidity, current.CloudCover
	result.PressureHPa, result.WindSpeedKMH, result.WeatherCode = current.Pressure, current.WindSpeed, current.Code
	if current.Temperature == nil && current.Humidity == nil && current.CloudCover == nil &&
		current.Pressure == nil && current.WindSpeed == nil && current.Code == nil {
		return result, fmt.Errorf("Open-Meteo model contains no available conditions")
	}
	result.Description = weatherDescription(current.Code)
	return result, nil
}

// NASA EPIC image metadata; image URLs are constructed from validated fields.

type EPICImage struct {
	Identifier string       `json:"identifier"`
	CapturedAt time.Time    `json:"captured_at"`
	Centroid   *Coordinates `json:"centroid,omitempty"`
	ImageURL   string       `json:"image_url"`
	Caption    string       `json:"caption"`
}

type EPICReport struct {
	Feed            FeedInfo    `json:"feed"`
	AvailableImages int         `json:"available_images"`
	Images          []EPICImage `json:"images"`
}

var epicName = regexp.MustCompile(`^epic_[a-zA-Z0-9_]+$`)

func parseEPIC(raw []byte, info FeedInfo, limit int) (EPICReport, error) {
	result := EPICReport{Feed: info, Images: []EPICImage{}}
	var entries []struct {
		Identifier string `json:"identifier"`
		Image      string `json:"image"`
		Caption    string `json:"caption"`
		Date       string `json:"date"`
		Centroid   *struct {
			Lat *float64 `json:"lat"`
			Lon *float64 `json:"lon"`
		} `json:"centroid_coordinates"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return result, fmt.Errorf("decode NASA EPIC feed: %w", err)
	}
	for _, entry := range entries {
		t, err := parseUTC(entry.Date)
		if err != nil || !epicName.MatchString(entry.Image) {
			continue
		}
		image := EPICImage{
			Identifier: entry.Identifier, CapturedAt: t, Caption: entry.Caption,
			ImageURL: "https://epic.gsfc.nasa.gov/archive/natural/" + t.Format("2006/01/02") + "/jpg/" + entry.Image + ".jpg",
		}
		if c := entry.Centroid; c != nil && c.Lat != nil && c.Lon != nil {
			point := Coordinates{Latitude: *c.Lat, Longitude: *c.Lon}
			if point.validate() == nil {
				image.Centroid = &point
			}
		}
		result.Images = append(result.Images, image)
	}
	if len(result.Images) == 0 {
		return result, fmt.Errorf("NASA EPIC feed contains no valid image metadata")
	}
	sort.SliceStable(result.Images, func(i, j int) bool {
		return result.Images[i].CapturedAt.After(result.Images[j].CapturedAt)
	})
	result.AvailableImages = len(result.Images)
	if limit > 0 && len(result.Images) > limit {
		result.Images = result.Images[:limit]
	}
	return result, nil
}

func sameLocation(a, b Coordinates) bool {
	return math.Abs(a.Latitude-b.Latitude) < 1e-8 && math.Abs(a.Longitude-b.Longitude) < 1e-8
}

// Sanitize external strings for terminal display (including escape sequences).
func terminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || (r >= 127 && r <= 159) {
			return ' '
		}
		return r
	}, s)
}
