package weather

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCurrentAndGeocode(t *testing.T) {
	var gotUnit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/forecast":
			gotUnit = r.URL.Query().Get("temperature_unit")
			_, _ = w.Write([]byte(`{"current":{"temperature_2m":41.6,"weather_code":61,"is_day":1},
				"daily":{"temperature_2m_max":[47.2],"temperature_2m_min":[30.4]}}`))
		case "/search":
			if r.URL.Query().Get("name") != "Albany" {
				t.Errorf("name %q", r.URL.Query().Get("name"))
			}
			_, _ = w.Write([]byte(`{"results":[{"name":"Albany","admin1":"New York","country":"United States","latitude":42.65,"longitude":-73.75},
				{"name":"Bad","latitude":200,"longitude":0}]}`))
		case "/broken/forecast":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":true,"reason":"Latitude must be in range"}`))
		}
	}))
	defer srv.Close()
	c := Client{HTTP: srv.Client(), ForecastURL: srv.URL + "/forecast", GeocodeURL: srv.URL + "/search"}
	ctx := context.Background()

	n, err := c.Current(ctx, 42.65, -73.75, "fahrenheit")
	if err != nil {
		t.Fatal(err)
	}
	if n.Temp != 42 || n.High != 47 || n.Low != 30 || n.Condition != "Rain" || n.Unit != "F" || !n.Day || gotUnit != "fahrenheit" {
		t.Fatalf("now: %+v unit %q", n, gotUnit)
	}
	if n, _ = c.Current(ctx, 1, 1, "celsius"); n.Unit != "C" || gotUnit != "celsius" {
		t.Fatalf("celsius: %+v", n)
	}

	places, err := c.Geocode(ctx, "Albany")
	if err != nil || len(places) != 1 || places[0].Label() != "Albany, New York, United States" {
		t.Fatalf("geocode: %+v %v", places, err)
	}

	c.ForecastURL = srv.URL + "/broken/forecast"
	if _, err := c.Current(ctx, 1, 1, ""); err == nil || err.Error() != "Open-Meteo said: Latitude must be in range" {
		t.Fatalf("error: %v", err)
	}
}

func TestCondition(t *testing.T) {
	for code, want := range map[int]string{0: "Clear", 3: "Overcast", 63: "Rain", 73: "Snow", 95: "Thunderstorm", 1234: "Weather"} {
		if got := Condition(code); got != want {
			t.Errorf("%d: %q", code, got)
		}
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv("OUTPOST_OPEN_METEO_URL", "http://om.lan:8080/")
	t.Setenv("OUTPOST_OPEN_METEO_GEOCODING_URL", "")
	c := FromEnv(nil)
	if c.ForecastURL != "http://om.lan:8080/v1/forecast" || c.GeocodeURL != "" {
		t.Fatalf("%+v", c)
	}
}
