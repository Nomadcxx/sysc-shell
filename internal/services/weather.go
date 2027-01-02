package services

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-shell/weather"
)

// Unit is the temperature unit the API is asked for. The shell does not
// convert; it requests the unit the user configured.
type Unit = weather.Unit

// Day is one forecast day decoded by the wire package.
type Day = weather.Day

// Hour is one forecast hour decoded by the wire package.
type Hour = weather.Hour

const (
	UnitCelsius    = weather.UnitCelsius
	UnitFahrenheit = weather.UnitFahrenheit
)

// Reading is the newest observation and the state of the fetch that produced
// it.
//
// Observed is false until the first success. A failure after that leaves the
// observation intact and only advances FailedSince, which is what makes a
// stale reading distinguishable from no reading at all: a reading with an age
// is still information, an empty widget is not.
type Reading struct {
	Observed bool
	// Temperature is in Unit, not always Celsius: the request asks the API for
	// the configured unit rather than converting here, so the reading has to
	// carry which one it is.
	Temperature float64
	Unit        Unit
	Code        int // WMO weather code
	// Apparent through Elevation mirror the wire model's optional fields and
	// are nil when the body did not carry them; the timezone names are nil for
	// the same reason. The UI renders a dash, never a silent zero.
	Apparent      *float64
	IsDay         *bool
	Humidity      *float64
	WindSpeed     *float64
	WindDirection *float64
	UVIndex       *float64
	Elevation     *float64
	Timezone      *string
	// TimezoneAbbreviation is the one long name Open-Meteo uses; it mirrors
	// the wire field rather than abbreviating it.
	TimezoneAbbreviation *string
	// Location is the geocoded display name for a configured city; empty on
	// the coordinates path, where the configuration carries the label.
	Location string
	Daily    []Day
	Hourly   []weather.Hour

	FetchedAt   time.Time
	FailedSince time.Time // zero while healthy
}

// Stale reports whether the reading is an observation whose fetch has since
// begun failing.
func (r Reading) Stale() bool { return r.Observed && !r.FailedSince.IsZero() }

const (
	// connectAndReadBudget bounds one whole fetch. A weather request must
	// never outlive it: the shell has to keep painting.
	connectAndReadBudget = 6 * time.Second
	// minFetchInterval throttles fetches regardless of what asks, so a
	// pathological reload loop cannot hammer the API.
	minFetchInterval = 30 * time.Second
	// retryDelay is the wait after each of the first attempts.
	retryDelay = 30 * time.Second
	// maxRetryAttempts is how many quick retries precede the backoff.
	maxRetryAttempts = 3
	// backoffBase and backoffCap bound the persistent retry schedule.
	backoffBase      = 60 * time.Second
	backoffCap       = 300 * time.Second
	maxResponseBytes = weather.MaxResponseBytes
)

// Weather fetches the current observation on one goroutine.
type Weather struct {
	mu     sync.Mutex
	leases leaseSet
	stop   chan struct{}
	done   chan struct{}
	starts int

	rearm   chan struct{}
	updates chan Reading
	// due asks the loop for a fetch as soon as the floor allows, rather than
	// at the next interval: the request changed, or someone pressed Try again.
	due bool

	latitude, longitude float64
	unit                Unit
	locationConfigured  bool
	locationLabel       string

	client *http.Client
	// endpoint is overridden by tests to point at an httptest server.
	endpoint string
	// geocodingEndpoint resolves a configured city; overridden by tests the
	// same way.
	geocodingEndpoint string
	// city, when set, names the place to geocode. The resolution is cached:
	// a stable address is stable coordinates, so one geocode serves every
	// later fetch until the city changes.
	city                     string
	cityVersion              uint64
	placeName                string
	resolvedLat, resolvedLon float64
	resolved                 bool
	// minInterval is the fetch floor. Zero disables it, which tests that need
	// two fetches in one deadline use; NewWeather sets the production floor.
	minInterval time.Duration
}

const openMeteoEndpoint = weather.DefaultEndpoint

func NewWeather(latitude, longitude float64, unit Unit) *Weather {
	return &Weather{
		rearm:              make(chan struct{}, 1),
		updates:            make(chan Reading, 1),
		latitude:           latitude,
		longitude:          longitude,
		locationConfigured: true,
		unit:               unit,
		client:             &http.Client{Timeout: connectAndReadBudget},
		endpoint:           openMeteoEndpoint,
		geocodingEndpoint:  weather.DefaultGeocodingEndpoint,
		minInterval:        minFetchInterval,
	}
}

// SetCity points the service at a place name to geocode. A change clears the
// cached resolution and re-arms the fetch; the coordinates path resumes when
// the name is empty.
func (w *Weather) SetCity(city string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if city == w.city {
		return
	}
	w.city = city
	w.cityVersion++
	w.placeName, w.resolved = "", false
	w.fetchSoonLocked()
}

// Refresh fetches as soon as the floor allows, without waiting for the
// interval or a retry delay.
func (w *Weather) Refresh() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fetchSoonLocked()
}

func (w *Weather) fetchSoonLocked() {
	w.due = true
	select {
	case w.rearm <- struct{}{}:
	default:
	}
}

// Updates carries the newest reading. The channel is created once and never
// closed, so it survives stop and start cycles.
func (w *Weather) Updates() <-chan Reading { return w.updates }

// Acquire registers a consumer wanting a reading at least every interval.
func (w *Weather) Acquire(interval time.Duration) (*Lease, error) {
	if interval <= 0 {
		return nil, fmt.Errorf("services: weather interval %v is not positive", interval)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	lease := &Lease{weather: w, boundary: interval}
	previous, current := w.leases.add(lease)

	switch {
	case w.stop == nil:
		w.startLocked()
	case previous != 0 && current < previous:
		select {
		case w.rearm <- struct{}{}:
		default:
		}
	}
	return lease, nil
}

// Close releases every lease and stops the goroutine. It is safe to call twice.
func (w *Weather) Close() {
	w.mu.Lock()
	for _, l := range w.leases.clear() {
		l.forget()
	}
	done := w.stopIfUnusedLocked()
	w.mu.Unlock()

	if done != nil {
		<-done
	}
	w.client.CloseIdleConnections()
}

func (w *Weather) Running() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stop != nil
}

func (w *Weather) Starts() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.starts
}

func (w *Weather) startLocked() {
	w.stop, w.done = make(chan struct{}), make(chan struct{})
	w.starts++
	go w.run(w.stop, w.done)
}

func (w *Weather) stopIfUnusedLocked() chan struct{} {
	if w.leases.len() > 0 || w.stop == nil {
		return nil
	}
	close(w.stop)
	done := w.done
	w.stop, w.done = nil, nil
	return done
}

// releaseWeather drops one lease, stopping the goroutine when it was the last.
func (w *Weather) releaseWeather(l *Lease) {
	w.mu.Lock()
	if !w.leases.remove(l) {
		w.mu.Unlock()
		return
	}
	done := w.stopIfUnusedLocked()
	w.mu.Unlock()

	if done != nil {
		<-done
	}
}

// Reconfigure points the service at a different request. Coordinates and unit
// are the request itself, so unlike an interval they cannot be a lease
// concern: a reload that changes city or unit has to reach the service.
//
// The no-op path matters because every accepted reload calls this, including
// the overwhelming majority that change something else entirely.
//
// The *Weather pointer is never replaced. Live leases hold it, and swapping it
// would strand them on a service nothing fetches for.
func (w *Weather) Reconfigure(latitude, longitude float64, unit Unit) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if latitude == w.latitude && longitude == w.longitude && unit == w.unit {
		return
	}
	w.latitude, w.longitude, w.unit = latitude, longitude, unit

	// Re-arm rather than restart, so the new request is issued at the next
	// opportunity instead of up to a full interval later, and Starts() stays
	// at 1 for a service that is still in use.
	w.fetchSoonLocked()
}

// SetLocationConfigured distinguishes valid coordinates (including 0,0)
// from the zero-valued fields of an unconfigured weather block.
func (w *Weather) SetLocationConfigured(configured bool) {
	w.mu.Lock()
	w.locationConfigured = configured
	w.mu.Unlock()
}

// SetLocationLabel supplies the human-readable source used by Settings. It is
// descriptive only and never changes the coordinates sent to the forecast API.
func (w *Weather) SetLocationLabel(label string) {
	w.mu.Lock()
	w.locationLabel = label
	w.mu.Unlock()
}

// LocationPending reports whether a configured city is still being resolved.
func (w *Weather) LocationPending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.city != "" && !w.resolved
}

// LocationSource names the place used by sunrise/sunset schedules.
func (w *Weather) LocationSource() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.city != "" {
		if w.resolved && w.placeName != "" {
			return w.placeName
		}
		return w.city
	}
	if !w.locationConfigured {
		return ""
	}
	if w.locationLabel != "" {
		return w.locationLabel
	}
	return fmt.Sprintf("%.4f, %.4f", w.latitude, w.longitude)
}

func (w *Weather) requestURL() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requestURLLocked()
}

// RequestURL is the current Open-Meteo request. Reload tests assert it moved
// without restarting the service; coordinates never surface any other way.
func (w *Weather) RequestURL() string { return w.requestURL() }

func (w *Weather) requestURLLocked() string {
	return weather.RequestURL(w.endpoint, weather.Query{
		Latitude: w.latitude, Longitude: w.longitude, Unit: w.unit, Daily: true, Hourly: true,
	})
}

// retryAfter is the wait before the next attempt. The first few failures
// retry quickly; beyond that the delay doubles to a cap, so a permanently
// unreachable API costs one request every five minutes rather than one every
// thirty seconds forever.
func retryAfter(consecutiveFailures int) time.Duration {
	if consecutiveFailures < maxRetryAttempts {
		return retryDelay
	}
	delay := backoffBase << (consecutiveFailures - maxRetryAttempts)
	if delay > backoffCap || delay <= 0 {
		return backoffCap
	}
	return delay
}

func (w *Weather) run(stop, done chan struct{}) {
	defer close(done)

	var (
		reading  Reading
		failures int
		lastAt   time.Time
		failing  bool
	)

	for {
		w.mu.Lock()
		interval := w.leases.finest()
		floor := w.minInterval
		due := w.due
		w.mu.Unlock()
		if interval <= 0 {
			return
		}

		wait := time.Duration(0)
		if !lastAt.IsZero() {
			wait = interval
		}
		if failures > 0 {
			wait = retryAfter(failures)
		}
		if due {
			wait = 0
		}
		// The floor applies regardless of what asks, so a short lease interval
		// or a reload loop cannot hammer the API.
		if since := time.Since(lastAt); !lastAt.IsZero() && floor > 0 && since < floor {
			if remaining := floor - since; remaining > wait {
				wait = remaining
			}
		}

		timer := time.NewTimer(wait)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-w.rearm:
			timer.Stop()
			continue
		case <-timer.C:
		}

		lastAt = time.Now()
		// Cleared before the fetch reads the request, so a change made while it
		// is out asks for another.
		w.mu.Lock()
		w.due = false
		w.mu.Unlock()
		observation, err := w.fetch()
		if err != nil {
			failures++
			if !failing {
				failing = true
				fmt.Fprintf(os.Stderr, "sysc-shell: weather unavailable: %v\n", err)
			}
			if reading.FailedSince.IsZero() {
				reading.FailedSince = time.Now()
			}
		} else {
			if failing {
				failing = false
				fmt.Fprintln(os.Stderr, "sysc-shell: weather recovered")
			}
			failures = 0
			observation.FailedSince = time.Time{}
			reading = observation
		}
		sendReading(w.updates, reading)
	}
}

func (w *Weather) fetch() (Reading, error) {
	ctx, cancel := context.WithTimeout(context.Background(), connectAndReadBudget)
	defer cancel()

	for {
		w.mu.Lock()
		q := weather.Query{Latitude: w.latitude, Longitude: w.longitude, Unit: w.unit, Daily: true, Hourly: true, Endpoint: w.endpoint}
		city, cityVersion := w.city, w.cityVersion
		name, lat, lon, resolved := w.placeName, w.resolvedLat, w.resolvedLon, w.resolved
		w.mu.Unlock()

		location := ""
		if city != "" {
			if !resolved {
				var current bool
				var err error
				name, lat, lon, current, err = w.geocode(ctx, city, cityVersion)
				if !current {
					continue
				}
				if err != nil {
					return Reading{}, err
				}
			}
			q.Latitude, q.Longitude = lat, lon
			location = name
		}

		fc, err := weather.Fetch(ctx, w.client, q)
		if err != nil {
			w.mu.Lock()
			changed := w.cityVersion != cityVersion
			w.mu.Unlock()
			if changed {
				continue
			}
			return Reading{}, err
		}
		w.mu.Lock()
		if w.cityVersion != cityVersion {
			w.mu.Unlock()
			continue
		}
		unit := w.unit
		w.mu.Unlock()
		return Reading{
			Observed:             true,
			Temperature:          fc.Current.Temperature,
			Unit:                 unit,
			Code:                 fc.Current.Code,
			Apparent:             fc.Current.Apparent,
			IsDay:                fc.Current.IsDay,
			Humidity:             fc.Current.Humidity,
			WindSpeed:            fc.Current.WindSpeed,
			WindDirection:        fc.Current.WindDirection,
			UVIndex:              fc.Current.UVIndex,
			Elevation:            fc.Elevation,
			Timezone:             fc.Timezone,
			TimezoneAbbreviation: fc.TimezoneAbbreviation,
			Daily:                append([]Day(nil), fc.Daily...),
			Hourly:               append([]weather.Hour(nil), fc.Hourly...),
			Location:             location,
			FetchedAt:            time.Now(),
		}, nil
	}

}

// sendReading publishes the newest reading, replacing one the consumer has not
// read. This goroutine is the only sender, so the retry always finds room.
func sendReading(updates chan Reading, reading Reading) {
	select {
	case updates <- reading:
		return
	default:
	}
	select {
	case <-updates:
	default:
	}
	select {
	case updates <- reading:
	default:
	}
}

// geocode resolves city and caches the result. current is false when the city
// changed while the request was out, in which case the caller starts over and
// neither the result nor the error applies.
func (w *Weather) geocode(ctx context.Context, city string, cityVersion uint64) (name string, lat, lon float64, current bool, err error) {
	place, err := weather.Geocode(ctx, w.client, w.geocodingEndpoint, city)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.city != city || w.cityVersion != cityVersion {
		return "", 0, 0, false, nil
	}
	if err != nil {
		return "", 0, 0, true, err
	}
	w.placeName, w.resolvedLat, w.resolvedLon, w.resolved = place.Name, place.Latitude, place.Longitude, true
	return place.Name, place.Latitude, place.Longitude, true, nil
}

// Place is the configured location resolved to coordinates, for consumers
// other than the forecast. A configured city is geocoded here if the forecast
// has not done it yet, so the answer does not depend on a weather widget
// being on screen; the resolution is shared with the forecast either way.
func (w *Weather) Place(ctx context.Context) (Place, error) {
	for {
		w.mu.Lock()
		city, cityVersion := w.city, w.cityVersion
		place := Place{Configured: w.locationConfigured, Latitude: w.latitude, Longitude: w.longitude, Label: w.locationLabel}
		if city != "" {
			place = Place{Configured: true, Latitude: w.resolvedLat, Longitude: w.resolvedLon, Label: w.placeName}
		}
		resolved := w.resolved
		w.mu.Unlock()
		if city == "" || resolved {
			if !place.Configured {
				return Place{}, nil
			}
			return place, nil
		}
		name, lat, lon, current, err := w.geocode(ctx, city, cityVersion)
		if !current {
			continue
		}
		if err != nil {
			return Place{Configured: true, Pending: true, Label: city}, err
		}
		return Place{Configured: true, Latitude: lat, Longitude: lon, Label: name}, nil
	}
}

// Place is a location in decimal degrees with an optional display name.
// Pending marks a configured city that could not be geocoded yet.
type Place struct {
	Configured          bool
	Pending             bool
	Latitude, Longitude float64
	Label               string
}

// ResolvedLocation reports the coordinates the weather service is actually
// using. It is false until a configured city has been geocoded, which is how
// a caller tells "no location configured" from "a city is still resolving".
func (w *Weather) ResolvedLocation() (lat, lon float64, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.resolved {
		return w.resolvedLat, w.resolvedLon, true
	}
	if w.city == "" {
		return w.latitude, w.longitude, w.locationConfigured
	}
	return 0, 0, false
}
