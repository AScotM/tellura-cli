// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
)

const version = "1.0.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	client := &http.Client{Timeout: 20 * time.Second}
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, client, time.Now())
	stop()
	os.Exit(code)
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `Tellura-CLI 1.0.0 — Earth observatory

Usage:
  tellura <command> [options]

Commands:
  solar         Earth orbit, subsolar point and local solar geometry
  earthquakes   USGS earthquakes, filtered by magnitude and time window
  geomagnetic   NOAA planetary Kp index and recent readings
  weather       Open-Meteo modeled current atmospheric conditions
  epic          NASA EPIC Earth image metadata and image URLs
  help          Show this help
  version       Show the version

All data commands accept --json for machine-readable output.
Network commands accept --offline for bundled dated snapshots.

Examples:
  tellura solar --lat 54.6872 --lon 25.2797
  tellura earthquakes --period 7d --min-mag 4.5 --limit 10
  tellura geomagnetic --history 12
  tellura weather --lat 51.5072 --lon -0.1276
  tellura epic --limit 3 --json

Run tellura <command> --help for command-specific options.`)
}

type commonOptions struct {
	jsonOutput bool
	offline    bool
}

func commandFlags(name, description string, out io.Writer, network bool) (*flag.FlagSet, *commonOptions) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(out)
	options := &commonOptions{}
	flags.BoolVar(&options.jsonOutput, "json", false, "Write JSON instead of human-readable output")
	if network {
		flags.BoolVar(&options.offline, "offline", false, "Use the bundled dated archive; no network request")
	}
	flags.Usage = func() {
		fmt.Fprintf(out, "Usage: tellura %s [options]\n\n%s\n\n", name, description)
		flags.PrintDefaults()
	}
	return flags, options
}

func coordinatesFlags(flags *flag.FlagSet) *Coordinates {
	location := vilnius
	flags.Float64Var(&location.Latitude, "lat", vilnius.Latitude, "Latitude in degrees (default: Vilnius)")
	flags.Float64Var(&location.Longitude, "lon", vilnius.Longitude, "Longitude in degrees (default: Vilnius)")
	return &location
}

func validateCoordinates(flags *flag.FlagSet, location Coordinates) error {
	var latSet, lonSet bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "lat":
			latSet = true
		case "lon":
			lonSet = true
		}
	})
	if latSet != lonSet {
		return fmt.Errorf("--lat and --lon must be supplied together")
	}
	return location.validate()
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return nil
}

func printResult(w io.Writer, options *commonOptions, report any, human func()) error {
	if options.jsonOutput {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	human()
	return nil
}

// run returns a conventional CLI exit code and keeps diagnostics on stderr.
// 0 success, 1 retrieval/output failure, 2 invalid command or arguments.
func run(ctx context.Context, args []string, out, errOut io.Writer, client *http.Client, now time.Time) int {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		usage(out)
		return 0
	}

	// Permit common flags before the command as well as after it.
	var leading []string
	for len(args) > 0 && (args[0] == "--json" || args[0] == "--offline") {
		leading = append(leading, args[0])
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(errOut, "tellura: command required")
		return 2
	}
	command := args[0]
	args = append(append([]string{}, leading...), args[1:]...)
	if command == "version" || command == "--version" || command == "-v" {
		if len(args) != 0 {
			fmt.Fprintln(errOut, "tellura: version takes no arguments")
			return 2
		}
		fmt.Fprintf(out, "tellura-cli %s\n", version)
		return 0
	}
	if command == "help" {
		if len(args) != 1 {
			fmt.Fprintln(errOut, "Usage: tellura help <command>")
			return 2
		}
		return run(ctx, []string{args[0], "--help"}, out, errOut, client, now)
	}

	fail := func(code int, err error) int {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(errOut, "tellura: %s: %v\n", command, err)
		return code
	}
	switch command {
	case "solar":
		flags, options := commandFlags(command, "Calculate approximate solar geometry (no network required).", errOut, false)
		location := coordinatesFlags(flags)
		at := flags.String("at", "", "Calculation time in RFC3339 format (default: current UTC time)")
		if err := parseFlags(flags, args); err != nil {
			return fail(2, err)
		}
		if err := validateCoordinates(flags, *location); err != nil {
			return fail(2, err)
		}
		if *at != "" {
			var err error
			now, err = time.Parse(time.RFC3339, *at)
			if err != nil {
				return fail(2, fmt.Errorf("--at must be RFC3339, e.g. 2026-12-27T12:00:00Z"))
			}
		}
		if now.Year() < 1900 || now.Year() > 2100 {
			return fail(2, fmt.Errorf("supported solar model dates: 1900–2100"))
		}
		report := solarReport(now, *location)
		if err := printResult(out, options, report, func() { printSolar(out, report) }); err != nil {
			return fail(1, err)
		}

	case "earthquakes":
		flags, options := commandFlags(command, "List USGS magnitude 2.5+ earthquakes.", errOut, true)
		period := flags.String("period", "24h", "Feed period: 24h or 7d")
		minimum := flags.Float64("min-mag", 2.5, "Minimum magnitude (2.5 or greater)")
		limit := flags.Int("limit", 20, "Maximum displayed records (0 = all matches)")
		if err := parseFlags(flags, args); err != nil {
			return fail(2, err)
		}
		var window string
		switch *period {
		case "24h":
			window = "day"
		case "7d":
			window = "week"
		default:
			return fail(2, fmt.Errorf("--period must be 24h or 7d"))
		}
		if !finite(*minimum) || *minimum < 2.5 || *minimum > 10 {
			return fail(2, fmt.Errorf("--min-mag must be between 2.5 and 10"))
		}
		if *limit < 0 {
			return fail(2, fmt.Errorf("--limit must be non-negative"))
		}
		raw, meta, err := getFeed(ctx, client, usgsBase+window+".geojson", "quakes-"+window+".json", options.offline)
		if err != nil {
			return fail(1, err)
		}
		report, err := parseEarthquakes(raw, meta, *period, *minimum, *limit)
		if err != nil {
			return fail(1, err)
		}
		if err := printResult(out, options, report, func() { printEarthquakes(out, report) }); err != nil {
			return fail(1, err)
		}

	case "geomagnetic":
		flags, options := commandFlags(command, "Read NOAA's estimated planetary K-index.", errOut, true)
		history := flags.Int("history", 8, "Maximum recent readings (0 = all available readings)")
		if err := parseFlags(flags, args); err != nil {
			return fail(2, err)
		}
		if *history < 0 {
			return fail(2, fmt.Errorf("--history must be non-negative"))
		}
		raw, meta, err := getFeed(ctx, client, kpURL, "kp.json", options.offline)
		if err != nil {
			return fail(1, err)
		}
		report, err := parseKP(raw, meta, *history)
		if err != nil {
			return fail(1, err)
		}
		if err := printResult(out, options, report, func() { printKP(out, report) }); err != nil {
			return fail(1, err)
		}

	case "weather":
		flags, options := commandFlags(command, "Get modeled current weather for geographic coordinates.", errOut, true)
		location := coordinatesFlags(flags)
		if err := parseFlags(flags, args); err != nil {
			return fail(2, err)
		}
		if err := validateCoordinates(flags, *location); err != nil {
			return fail(2, err)
		}
		if options.offline && !sameLocation(*location, vilnius) {
			return fail(2, fmt.Errorf("offline weather is available only for Vilnius (%.4f, %.4f)", vilnius.Latitude, vilnius.Longitude))
		}
		raw, meta, err := getFeed(ctx, client, weatherAddress(*location), "weather-vilnius.json", options.offline)
		if err != nil {
			return fail(1, err)
		}
		report, err := parseWeather(raw, meta, *location)
		if err != nil {
			return fail(1, err)
		}
		if err := printResult(out, options, report, func() { printWeather(out, report) }); err != nil {
			return fail(1, err)
		}

	case "epic":
		flags, options := commandFlags(command, "Read metadata from the latest available NASA EPIC gallery.", errOut, true)
		limit := flags.Int("limit", 5, "Maximum displayed image records (0 = all available)")
		if err := parseFlags(flags, args); err != nil {
			return fail(2, err)
		}
		if *limit < 0 {
			return fail(2, fmt.Errorf("--limit must be non-negative"))
		}
		raw, meta, err := getFeed(ctx, client, epicURL, "epic-archive.json", options.offline)
		if err != nil {
			return fail(1, err)
		}
		report, err := parseEPIC(raw, meta, *limit)
		if err != nil {
			return fail(1, err)
		}
		if err := printResult(out, options, report, func() { printEPIC(out, report) }); err != nil {
			return fail(1, err)
		}

	default:
		fmt.Fprintf(errOut, "tellura: unknown command %q\n", command)
		fmt.Fprintln(errOut, "Use tellura --help to list commands.")
		return 2
	}
	return 0
}

func stamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func heading(w io.Writer, title string) {
	fmt.Fprintf(w, "Tellura | %s\n%s\n", title, strings.Repeat("-", 60))
}

func field(w io.Writer, label, value string) {
	fmt.Fprintf(w, "  %-25s %s\n", label, value)
}

func showFeed(w io.Writer, info FeedInfo) {
	mode := "Retrieved from source"
	if info.Mode == "archive" {
		mode = "ARCHIVE (bundled snapshot, not current)"
	}
	field(w, "Data mode", mode)
	field(w, "Retrieved at", stamp(info.RetrievedAt))
}

func formatCoordinates(c Coordinates) string {
	return fmt.Sprintf("%.4f°, %.4f° (lat, lon)", c.Latitude, c.Longitude)
}

func formatNumber(value *float64, digits int, units string) string {
	if value == nil {
		return "Unavailable"
	}
	return fmt.Sprintf("%.*f%s", digits, *value, units)
}

func printSolar(w io.Writer, r SolarReport) {
	heading(w, "Solar geometry")
	field(w, "Calculated at", stamp(r.CalculatedAt))
	field(w, "Location", formatCoordinates(r.Location))
	field(w, "Earth–Sun distance", fmt.Sprintf("%.5f AU | %.3f million km", r.DistanceAU, r.DistanceKM/1e6))
	field(w, "Orbital velocity", fmt.Sprintf("%.3f km/s", r.OrbitalSpeedKMPS))
	field(w, "Light travel time", fmt.Sprintf("%.2f min", r.LightTravelSeconds/60))
	field(w, "Subsolar point", formatCoordinates(r.SubsolarPoint))
	field(w, "Solar elevation", fmt.Sprintf("%+.2f°", r.SolarElevationDeg))
	minutes := int(r.DaylightHours*60 + 0.5)
	field(w, "Geometric daylight", fmt.Sprintf("%dh %02dm", minutes/60, minutes%60))
	fmt.Fprintln(w, "\nApproximate model, geometric horizon; not a navigation ephemeris.")
}

func printEarthquakes(w io.Writer, r EarthquakeReport) {
	heading(w, "Seismic activity | USGS")
	showFeed(w, r.Feed)
	field(w, "Feed generated", stamp(r.GeneratedAt))
	field(w, "Feed period", r.Period)
	field(w, "Minimum magnitude", fmt.Sprintf("%.1f", r.MinMagnitude))
	field(w, "Matching earthquakes", fmt.Sprint(r.MatchingEvents))
	field(w, "Maximum magnitude", formatNumber(r.MaxMagnitude, 2, ""))
	if len(r.Events) == 0 {
		fmt.Fprintln(w, "\nNo matching earthquakes in this feed.")
		return
	}
	fmt.Fprintf(w, "\nShowing %d of %d matching earthquakes (newest first)\n\n", len(r.Events), r.MatchingEvents)
	fmt.Fprintf(w, "  %-19s  %5s  %9s  %s\n", "UTC", "MAG", "DEPTH KM", "LOCATION")
	for _, e := range r.Events {
		fmt.Fprintf(w, "  %-19s  %5.2f  %9s  %s\n", e.Time.Format("2006-01-02 15:04:05"), e.Magnitude,
			formatNumber(e.DepthKM, 1, ""), terminalText(e.Place))
	}
	fmt.Fprintln(w, "\nData: USGS M 2.5+ feeds; not a complete global seismic catalogue.")
}

func printKP(w io.Writer, r KPReport) {
	heading(w, "Geomagnetic activity | NOAA SWPC")
	showFeed(w, r.Feed)
	field(w, "Latest interval (UTC)", stamp(r.Latest.Time))
	field(w, "Estimated planetary Kp", fmt.Sprintf("%.2f / 9", r.Latest.KP))
	field(w, "Classification", r.Classification)
	fmt.Fprintln(w, "\nRecent three-hour readings (oldest first):")
	for _, reading := range r.History {
		fmt.Fprintf(w, "  %s  %4.2f  %s\n", stamp(reading.Time), reading.KP,
			strings.Repeat("#", int(reading.KP*3+0.5)))
	}
	fmt.Fprintln(w, "\nPlanetary estimate, not an aurora forecast or safety warning.")
}

func printWeather(w io.Writer, r WeatherReport) {
	heading(w, "Atmosphere | Open-Meteo")
	showFeed(w, r.Feed)
	field(w, "Model time", stamp(r.ModelTime))
	field(w, "Requested location", formatCoordinates(r.Requested))
	field(w, "Model grid location", formatCoordinates(r.ModelLocation))
	field(w, "Conditions", r.Description)
	field(w, "Temperature (2 m)", formatNumber(r.TemperatureC, 1, " °C"))
	field(w, "Relative humidity", formatNumber(r.HumidityPct, 0, " %"))
	field(w, "Cloud cover", formatNumber(r.CloudCoverPct, 0, " %"))
	field(w, "Sea-level pressure", formatNumber(r.PressureHPa, 1, " hPa"))
	field(w, "Wind speed (10 m)", formatNumber(r.WindSpeedKMH, 1, " km/h"))
	fmt.Fprintln(w, "\nModeled conditions, not direct instrument measurements.")
}

func printEPIC(w io.Writer, r EPICReport) {
	heading(w, "Earth imagery | NASA / NOAA DSCOVR EPIC")
	showFeed(w, r.Feed)
	field(w, "Available images", fmt.Sprint(r.AvailableImages))
	fmt.Fprintf(w, "\nShowing %d of %d image records (newest first)\n", len(r.Images), r.AvailableImages)
	for _, image := range r.Images {
		fmt.Fprintf(w, "\n  %s\n", stamp(image.CapturedAt))
		if image.Centroid != nil {
			fmt.Fprintf(w, "  Centroid: %s\n", formatCoordinates(*image.Centroid))
		}
		fmt.Fprintf(w, "  %s\n", image.ImageURL)
	}
	fmt.Fprintln(w, "\nCapture time is not the current instant; the gallery is the latest available.")
}
