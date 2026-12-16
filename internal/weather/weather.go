// Package weather reads the current weather and today's high and low
// from Open-Meteo (https://open-meteo.com), which needs no API key, and
// looks places up with its geocoding API.
package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Open-Meteo's endpoints. Tests point them at fakes.
const (
	ForecastURL  = "https://api.open-meteo.com/v1/forecast"
	GeocodingURL = "https://geocoding-api.open-meteo.com/v1/search"
	Timeout      = 8 * time.Second
	maxBody      = 256 << 10
)

// Client asks Open-Meteo. Empty URLs use the public ones.
type Client struct {
	HTTP        *http.Client
	ForecastURL string
	GeocodeURL  string
}

// FromEnv is a Client for the public Open-Meteo, or a self-hosted one:
// OUTPOST_OPEN_METEO_URL and OUTPOST_OPEN_METEO_GEOCODING_URL are base
// addresses (like http://open-meteo.lan:8080) that /v1/forecast and
// /v1/search are added to.
func FromEnv(hc *http.Client) Client {
	c := Client{HTTP: hc}
	if b := strings.TrimRight(strings.TrimSpace(os.Getenv("OUTPOST_OPEN_METEO_URL")), "/"); b != "" {
		c.ForecastURL = b + "/v1/forecast"
	}
	if b := strings.TrimRight(strings.TrimSpace(os.Getenv("OUTPOST_OPEN_METEO_GEOCODING_URL")), "/"); b != "" {
		c.GeocodeURL = b + "/v1/search"
	}
	return c
}

// Now is the weather right now and today's range.
type Now struct {
	Temp      int    `json:"temp"`
	High      int    `json:"high"`
	Low       int    `json:"low"`
	Code      int    `json:"code"`
	Condition string `json:"condition"`
	// Unit is "F" or "C".
	Unit string `json:"unit"`
	Day  bool   `json:"day"`
}

// Place is a geocoding result.
type Place struct {
	Name    string  `json:"name"`
	Region  string  `json:"region,omitempty"`
	Country string  `json:"country,omitempty"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
}

// Label is "Albany, New York, United States".
func (p Place) Label() string {
	parts := []string{p.Name}
	for _, s := range []string{p.Region, p.Country} {
		if s != "" && s != p.Name {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

func (c Client) get(ctx context.Context, u string, out any) error {
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: Timeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach Open-Meteo: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return fmt.Errorf("couldn't read Open-Meteo's answer: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(b, &e) == nil && e.Reason != "" {
			return fmt.Errorf("Open-Meteo said: %s", e.Reason)
		}
		return fmt.Errorf("Open-Meteo answered %s", res.Status)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.New("Open-Meteo's answer wasn't the JSON expected")
	}
	return nil
}

func round(f float64) int { return int(math.Round(f)) }

// Current reads the weather at lat, lon; unit is "fahrenheit" or
// "celsius".
func (c Client) Current(ctx context.Context, lat, lon float64, unit string) (Now, error) {
	if unit != "celsius" {
		unit = "fahrenheit"
	}
	base := c.ForecastURL
	if base == "" {
		base = ForecastURL
	}
	q := url.Values{}
	q.Set("latitude", strconv.FormatFloat(lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(lon, 'f', 4, 64))
	q.Set("current", "temperature_2m,weather_code,is_day")
	q.Set("daily", "temperature_2m_max,temperature_2m_min")
	q.Set("forecast_days", "1")
	q.Set("timezone", "auto")
	q.Set("temperature_unit", unit)
	var res struct {
		Current *struct {
			Temp  *float64 `json:"temperature_2m"`
			Code  int      `json:"weather_code"`
			IsDay int      `json:"is_day"`
		} `json:"current"`
		Daily struct {
			Max []*float64 `json:"temperature_2m_max"`
			Min []*float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	if err := c.get(ctx, base+"?"+q.Encode(), &res); err != nil {
		return Now{}, err
	}
	if res.Current == nil || res.Current.Temp == nil {
		return Now{}, errors.New("Open-Meteo sent no current temperature")
	}
	n := Now{Temp: round(*res.Current.Temp), Code: res.Current.Code, Condition: Condition(res.Current.Code),
		Unit: "F", Day: res.Current.IsDay != 0}
	if unit == "celsius" {
		n.Unit = "C"
	}
	n.High, n.Low = n.Temp, n.Temp
	if len(res.Daily.Max) > 0 && res.Daily.Max[0] != nil {
		n.High = round(*res.Daily.Max[0])
	}
	if len(res.Daily.Min) > 0 && res.Daily.Min[0] != nil {
		n.Low = round(*res.Daily.Min[0])
	}
	return n, nil
}

// Geocode looks a place name up (at most 5 results).
func (c Client) Geocode(ctx context.Context, name string) ([]Place, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("type a town or city")
	}
	base := c.GeocodeURL
	if base == "" {
		base = GeocodingURL
	}
	q := url.Values{}
	q.Set("name", name)
	q.Set("count", "5")
	q.Set("language", "en")
	q.Set("format", "json")
	var res struct {
		Results []struct {
			Name    string  `json:"name"`
			Admin1  string  `json:"admin1"`
			Country string  `json:"country"`
			Lat     float64 `json:"latitude"`
			Lon     float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := c.get(ctx, base+"?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	out := make([]Place, 0, len(res.Results))
	for _, r := range res.Results {
		if r.Name == "" || r.Lat < -90 || r.Lat > 90 || r.Lon < -180 || r.Lon > 180 {
			continue
		}
		out = append(out, Place{Name: r.Name, Region: r.Admin1, Country: r.Country, Lat: r.Lat, Lon: r.Lon})
	}
	return out, nil
}

// Condition names a WMO weather code in a word or two.
func Condition(code int) string {
	switch {
	case code == 0:
		return "Clear"
	case code == 1:
		return "Mostly clear"
	case code == 2:
		return "Partly cloudy"
	case code == 3:
		return "Overcast"
	case code == 45 || code == 48:
		return "Fog"
	case code >= 51 && code <= 57:
		return "Drizzle"
	case code >= 61 && code <= 67:
		return "Rain"
	case code >= 71 && code <= 77:
		return "Snow"
	case code >= 80 && code <= 82:
		return "Showers"
	case code == 85 || code == 86:
		return "Snow showers"
	case code >= 95 && code <= 99:
		return "Thunderstorm"
	}
	return "Weather"
}
