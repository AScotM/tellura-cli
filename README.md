# Tellura-CLI

Tellura-CLI is a standalone Earth observatory for the terminal, written in Go.
A companion to the Tellura web observatory, it uses real scientific feeds and
locally calculated solar geometry. All commands are suitable for scripts and
Linux workstations or servers.

## Highlights

- Approximate Earth–Sun distance, orbital velocity, light travel time,
  subsolar point, solar elevation and day length.
- USGS earthquake records from 24-hour and 7-day feeds with configurable
  magnitude filters and output limits.
- Latest NOAA planetary Kp estimate and recent three-hour readings.
- Open-Meteo modeled current weather by latitude and longitude.
- NASA DSCOVR EPIC image metadata, capture timestamps and image URLs.
- Structured JSON output, explicit archive mode, bounded HTTP requests,
  clear diagnostics and conventional exit codes.
- Go standard library only: no external packages or API keys.

## Build

Go 1.22 or newer and (optionally) Make. A current Fedora system is suitable.

```bash
go build -o tellura .
./tellura --help
```

Alternatively:

```bash
make
./tellura --version
sudo make install
```

The Makefile installs to `/usr/local/bin` by default. Override with
`PREFIX`, `BINDIR`, or `DESTDIR` as needed. Run `make uninstall` to remove
the installed binary. The CLI needs no elevated privileges to run.

## Usage

```bash
tellura solar
tellura solar --lat 54.6872 --lon 25.2797
tellura solar --at 2026-12-27T12:00:00Z --json
tellura earthquakes
tellura earthquakes --period 7d --min-mag 4.5 --limit 10
tellura earthquakes --period 24h --limit 0 --json
tellura geomagnetic --history 12
tellura weather --lat 51.5072 --lon -0.1276
tellura epic --limit 3
tellura epic --json
```

The default location for solar and weather commands is Vilnius, Lithuania
(54.6872° N, 25.2797° E). Specify both latitude and longitude to change it.
Solar calculations need no internet access. Other commands request data
directly from their respective providers.

All five data commands support `--json`. Successful JSON output contains
only the report on standard output; diagnostics are written to standard
error. `--json` and `--offline` may also precede the command.

Earthquake windows are `24h` and `7d`; the underlying USGS feeds cover
M 2.5+ events. The minimum accepted filter is 2.5. A limit of zero
returns all matching or available records. For NOAA, `--history 0` returns
all available readings.

```bash
tellura earthquakes --help
tellura help solar
tellura version
```

## Offline archive

All network commands accept an explicit `--offline` flag:

```bash
tellura earthquakes --offline --period 7d --min-mag 4.5
tellura geomagnetic --offline --json
tellura weather --offline
tellura epic --offline
```

The binary includes the original dated scientific snapshots retrieved
on 27 December 2026 (UTC). EPIC imagery metadata refers to captures on
23 December 2026. Images themselves are not embedded or downloaded.
The offline weather snapshot covers only Vilnius. Archive mode is
marked in both human and JSON output, with original feed timestamps.
There is no silent fallback to old data when a live request fails.

Live mode prints the source's actual observation, model, capture or
feed-generation timestamp and the local retrieval time. Retrieval does
not imply that the underlying measurement was taken just now.

## Data sources

- [NASA EPIC](https://epic.gsfc.nasa.gov/about) — DSCOVR natural-color
  image metadata and capture URLs.
- [USGS earthquake GeoJSON feeds](https://earthquake.usgs.gov/earthquakes/feed/v1.0/geojson.php)
  — seismic data.
- [NOAA Space Weather Prediction Center](https://www.spaceweather.gov/products/planetary-k-index)
  — estimated Kp.
- [Open-Meteo](https://open-meteo.com/en/docs) — modeled weather.

Provider availability, rate limits and data terms may change.
The free Open-Meteo hosted endpoint is intended for noncommercial use;
see its [pricing and commercial use information](https://open-meteo.com/en/pricing).
Attribution must be preserved.

## Accuracy and limitations

Tellura-CLI uses a low-order approximate solar ephemeris for years
1900–2100. Daylight is based on the geometric horizon; refraction,
terrain and observer elevation are not modeled. It is not a
precision ephemeris or navigation tool.

The USGS M 2.5+ feed is not a complete global seismic event catalogue.
Kp is a planetary disturbance estimate, not a local aurora forecast.
Weather values are modeled current conditions, not necessarily
instrument observations. NASA image capture times may precede the
date of retrieval by days. This tool is not for emergency alerts
or operational meteorology.

## Development

```text
main.go        CLI commands, arguments and readable terminal output
solar.go       Approximate Earth and solar calculations
feeds.go       HTTP, archive loading and provider-specific parsing
main_test.go   Unit and command-line tests
snapshots/     Dated genuine scientific feed data (embedded)
Makefile       Build, test and install targets
go.mod         Go module (standard library only)
LICENSE        GNU GPL version 3
```

```bash
make test
make vet
go test -cover ./...
```

Exit codes: 0 success, 1 request/data/output failure, 2 invalid command
or arguments. Use the timestamps to evaluate data freshness.

## License

The original Tellura-CLI source code is released under the GNU General
Public License, version 3 (GPL-3.0-only). See LICENSE.

The bundled data snapshots retain their original source attribution
and terms (NASA/NOAA DSCOVR EPIC, USGS, NOAA SWPC and Open-Meteo).
See [NASA imagery usage guidelines](https://www.nasa.gov/nasa-brand-center/images-and-media/)
and provider documentation. No endorsement by any data provider is implied.
