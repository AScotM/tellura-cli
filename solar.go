// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"fmt"
	"math"
	"time"
)

const astronomicalUnitKM = 149597870.7

type Coordinates struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

var vilnius = Coordinates{Latitude: 54.6872, Longitude: 25.2797}

type SolarReport struct {
	CalculatedAt       time.Time   `json:"calculated_at"`
	Location           Coordinates `json:"location"`
	SubsolarPoint      Coordinates `json:"subsolar_point"`
	DistanceAU         float64     `json:"distance_au"`
	DistanceKM         float64     `json:"distance_km"`
	OrbitalSpeedKMPS   float64     `json:"orbital_speed_km_s"`
	LightTravelSeconds float64     `json:"light_travel_seconds"`
	SolarElevationDeg  float64     `json:"solar_elevation_deg"`
	DaylightHours      float64     `json:"geometric_daylight_hours"`
	Model              string      `json:"model"`
}

func radians(deg float64) float64 { return deg * math.Pi / 180 }
func degrees(rad float64) float64 { return rad * 180 / math.Pi }
func sin(deg float64) float64     { return math.Sin(radians(deg)) }
func cos(deg float64) float64     { return math.Cos(radians(deg)) }

func wrapLongitude(lon float64) float64 {
	return math.Mod(math.Mod(lon+180, 360)+360, 360) - 180
}

func clamp(value, lower, upper float64) float64 {
	return math.Max(lower, math.Min(upper, value))
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (c Coordinates) validate() error {
	if !finite(c.Latitude) || c.Latitude < -90 || c.Latitude > 90 {
		return fmt.Errorf("latitude must be between -90 and 90 degrees")
	}
	if !finite(c.Longitude) || c.Longitude < -180 || c.Longitude > 180 {
		return fmt.Errorf("longitude must be between -180 and 180 degrees")
	}
	return nil
}

// solarReport uses a low-order solar ephemeris, Greenwich mean sidereal time
// and an approximate two-body Earth orbit. It is not a navigation ephemeris.
func solarReport(at time.Time, location Coordinates) SolarReport {
	at = at.UTC()
	n := float64(at.Unix())/86400 + float64(at.Nanosecond())/86400e9 + 2440587.5 - 2451545
	T := n / 36525
	anomaly := 357.528 + 0.9856003*n
	longitude := 280.460 + 0.9856474*n + 1.915*sin(anomaly) + 0.020*sin(2*anomaly)
	obliquity := 23.439 - 0.0000004*n

	rightAscension := degrees(math.Atan2(cos(obliquity)*sin(longitude), cos(longitude)))
	declination := degrees(math.Asin(sin(obliquity) * sin(longitude)))
	sidereal := 280.46061837 + 360.98564736629*n + 0.000387933*T*T - T*T*T/38710000
	subsolar := Coordinates{Latitude: declination, Longitude: wrapLongitude(rightAscension - sidereal)}

	distance := 1.00014 - 0.01671*cos(anomaly) - 0.00014*cos(2*anomaly)
	return SolarReport{
		CalculatedAt:       at,
		Location:           location,
		SubsolarPoint:      subsolar,
		DistanceAU:         distance,
		DistanceKM:         distance * astronomicalUnitKM,
		OrbitalSpeedKMPS:   29.7847 * math.Sqrt(2/distance-1),
		LightTravelSeconds: distance * astronomicalUnitKM / 299792.458,
		SolarElevationDeg:  solarElevation(location, subsolar),
		DaylightHours:      daylightHours(location.Latitude, declination),
		Model:              "Approximate solar ephemeris; geometric horizon without refraction",
	}
}

func solarElevation(location, subsolar Coordinates) float64 {
	altitude := sin(location.Latitude)*sin(subsolar.Latitude) +
		cos(location.Latitude)*cos(subsolar.Latitude)*cos(location.Longitude-subsolar.Longitude)
	return degrees(math.Asin(clamp(altitude, -1, 1)))
}

// Day length at the geometric horizon, including polar day and polar night.
func daylightHours(latitude, declination float64) float64 {
	k := -math.Tan(radians(latitude)) * math.Tan(radians(declination))
	return math.Acos(clamp(k, -1, 1)) * 24 / math.Pi
}
