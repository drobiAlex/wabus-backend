package store

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"wabus/internal/domain"
)

const metersPerDegLat = 111194.9

// geo converts metres east/north of the test origin into lat/lon.
func geo(e, n float64) (lat, lon float64) {
	lat = baseLat + n/metersPerDegLat
	lon = baseLon + e/(metersPerDegLat*math.Cos(toRadians(baseLat)))
	return
}

// shape builds a ShapeInput from metre offsets.
func shape(id, headsign string, pts ...[2]float64) ShapeInput {
	in := ShapeInput{Line: "520", ID: id, Headsign: headsign}
	for i, p := range pts {
		lat, lon := geo(p[0], p[1])
		in.Points = append(in.Points, domain.ShapePoint{Lat: lat, Lon: lon, Sequence: i})
	}
	return in
}

type rig struct {
	t  *testing.T
	s  *Store
	ts int64
}

func newRig(t *testing.T, shapes ...ShapeInput) *rig {
	s := New(time.Minute)
	s.SetShapeIndex(NewShapeIndex(shapes))
	return &rig{t: t, s: s, ts: 1000}
}

// at feeds one position (metres east/north) 10 s after the previous one.
func (r *rig) at(e, n float64) *domain.Vehicle {
	r.ts += 10
	lat, lon := geo(e, n)
	r.s.Update([]*domain.Vehicle{newTestVehicle(lat, lon, time.Unix(r.ts, 0))})
	v, ok := r.s.Get("1/100/1")
	if !ok {
		r.t.Fatal("vehicle not found")
	}
	return v
}

func (r *rig) walk(pts ...[2]float64) *domain.Vehicle {
	var v *domain.Vehicle
	for _, p := range pts {
		v = r.at(p[0], p[1])
	}
	return v
}

func wantRoute(t *testing.T, v *domain.Vehicle, bearing float64, headsign string) {
	t.Helper()
	if v.Bearing == nil {
		t.Fatalf("bearing nil, want %.0f", bearing)
	}
	if d := angleDiff(*v.Bearing, bearing); d > 2 {
		t.Fatalf("bearing = %.1f, want %.0f", *v.Bearing, bearing)
	}
	if v.Headsign != headsign {
		t.Fatalf("headsign = %q, want %q", v.Headsign, headsign)
	}
}

func TestRouteStraightBothDirections(t *testing.T) {
	// Out-and-back on the same street: one shape per direction.
	east := shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0})
	west := shape("W", "West End", [2]float64{2000, 5}, [2]float64{0, 5})

	r := newRig(t, east, west)
	v := r.walk([2]float64{200, 0}, [2]float64{260, 0}, [2]float64{320, 0})
	wantRoute(t, v, 90, "East End")

	r2 := newRig(t, east, west)
	v = r2.walk([2]float64{1200, 3}, [2]float64{1140, 3}, [2]float64{1080, 3})
	wantRoute(t, v, 270, "West End")
}

func TestRouteFirstUpdateNotConfirmed(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	v := r.at(200, 0)
	if v.Bearing != nil || v.Headsign != "" {
		t.Fatalf("single update must not confirm: %v %q", v.Bearing, v.Headsign)
	}
	v = r.at(260, 0) // two points, 60 m forward
	wantRoute(t, v, 90, "East End")
}

func TestRouteTurnFollowsShapeNotChord(t *testing.T) {
	// East for 500 m, then north.
	r := newRig(t, shape("L", "Corner", [2]float64{0, 0}, [2]float64{500, 0}, [2]float64{500, 500}))
	r.walk([2]float64{300, 0}, [2]float64{370, 0}, [2]float64{440, 0})
	v := r.at(500, 40) // GPS chord from (440,0) is ~34 degrees; the shape says north
	wantRoute(t, v, 0, "Corner")

	// Same GPS track without a shape gives the chord bearing.
	plain := New(time.Minute)
	for i, p := range [][2]float64{{300, 0}, {370, 0}, {440, 0}, {500, 40}} {
		lat, lon := geo(p[0], p[1])
		plain.Update([]*domain.Vehicle{newTestVehicle(lat, lon, time.Unix(int64(1010+10*i), 0))})
	}
	pv, _ := plain.Get("1/100/1")
	if pv.Bearing == nil || angleDiff(*pv.Bearing, 0) < 20 {
		t.Fatalf("expected GPS chord bearing away from north, got %v", pv.Bearing)
	}
}

func TestRouteStoppedKeepsState(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	r.walk([2]float64{200, 0}, [2]float64{260, 0}, [2]float64{320, 0})
	for i := 0; i < 10; i++ {
		// jitter of a few metres in any direction
		v := r.at(320+float64(i%3), float64(i%2)*4)
		wantRoute(t, v, 90, "East End")
	}
}

func TestRouteOffRouteFallsBackToGPS(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	// 300 m north of the shape, heading north-east on a different street.
	v := r.walk([2]float64{200, 300}, [2]float64{260, 340}, [2]float64{320, 380})
	if v.Headsign != "" {
		t.Fatalf("headsign must be empty off route, got %q", v.Headsign)
	}
	if v.Bearing == nil || angleDiff(*v.Bearing, 56) > 3 {
		t.Fatalf("expected GPS bearing ~56, got %v", v.Bearing)
	}
}

func TestRouteLeavingShapeDropsState(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	v := r.walk([2]float64{200, 0}, [2]float64{260, 0}, [2]float64{320, 0})
	wantRoute(t, v, 90, "East End")

	// Turn off the route heading north: first bad update keeps the state...
	v = r.at(330, 80)
	if v.Headsign == "" {
		t.Fatal("one bad update must not drop the shape")
	}
	// ...the second drops it and the GPS bearing takes over.
	v = r.at(335, 160)
	if v.Headsign != "" {
		t.Fatalf("headsign must be dropped, got %q", v.Headsign)
	}
	if v.Bearing == nil || angleDiff(*v.Bearing, 0) > 10 {
		t.Fatalf("expected GPS bearing ~north, got %v", v.Bearing)
	}
}

func TestRouteVariantsSameDirection(t *testing.T) {
	full := shape("full", "Terminal", [2]float64{0, 0}, [2]float64{1000, 0})
	short := shape("short", "Depot", [2]float64{0, 0}, [2]float64{600, 0}, [2]float64{600, 500})

	r := newRig(t, full, short)
	v := r.walk([2]float64{100, 0}, [2]float64{170, 0}, [2]float64{240, 0})
	if v.Bearing == nil || angleDiff(*v.Bearing, 90) > 2 {
		t.Fatalf("variants agree on bearing, got %v", v.Bearing)
	}
	if v.Headsign != "Terminal" && v.Headsign != "Depot" {
		t.Fatalf("headsign = %q", v.Headsign)
	}

	// Vehicle takes the short variant: the confirmed state must follow.
	r2 := newRig(t, full, short)
	r2.walk([2]float64{400, 0}, [2]float64{470, 0}, [2]float64{540, 0}, [2]float64{600, 40})
	r2.walk([2]float64{600, 120}, [2]float64{600, 200})
	v = r2.walk([2]float64{600, 280})
	wantRoute(t, v, 0, "Depot")
}

func TestRouteVariantsDivergingStayAmbiguous(t *testing.T) {
	a := shape("a", "North", [2]float64{0, 0}, [2]float64{300, 0}, [2]float64{300, 800})
	b := shape("b", "South", [2]float64{0, 0}, [2]float64{300, 0}, [2]float64{300, -800})
	r := newRig(t, a, b)
	// At the fork both shapes fit and disagree on direction: no confirmation
	// until one wins by snap distance.
	r.walk([2]float64{200, 0}, [2]float64{300, 0})
	v := r.at(300, 20)
	if v.Headsign != "" {
		t.Fatalf("diverging variants at the fork must stay ambiguous, got %q", v.Headsign)
	}
	v = r.walk([2]float64{300, 120}, [2]float64{300, 200})
	wantRoute(t, v, 0, "North")
}

func TestRouteLoopRestrictsToProgressWindow(t *testing.T) {
	// Revisits (200,0): east along y=0, then down the x=200 leg.
	loop := shape("loop", "Loop",
		[2]float64{0, 0}, [2]float64{400, 0}, [2]float64{400, 300},
		[2]float64{200, 300}, [2]float64{200, -300}, [2]float64{0, -300})
	r := newRig(t, loop)
	// Second pass heading south through the crossing at (200,0).
	r.walk([2]float64{200, 200}, [2]float64{200, 130}, [2]float64{200, 60})
	v := r.at(200, -5)
	wantRoute(t, v, 180, "Loop")
	v = r.at(200, -70)
	wantRoute(t, v, 180, "Loop")
}

func TestRouteReload(t *testing.T) {
	r := newRig(t, shape("old", "Old Name", [2]float64{0, 0}, [2]float64{2000, 0}))
	v := r.walk([2]float64{200, 0}, [2]float64{260, 0}, [2]float64{320, 0})
	wantRoute(t, v, 90, "Old Name")

	// Reload with a different shape id and headsign: state is reset.
	r.s.SetShapeIndex(NewShapeIndex([]ShapeInput{
		shape("new", "New Name", [2]float64{0, 0}, [2]float64{2000, 0}),
	}))
	v = r.at(380, 0)
	if v.Headsign != "" {
		t.Fatalf("state must be reset after reload, got %q", v.Headsign)
	}
	v = r.at(440, 0)
	wantRoute(t, v, 90, "New Name")

	// Releasing the index (nil) disables tracking and falls back to GPS.
	r.s.SetShapeIndex(nil)
	v = r.at(500, 0)
	if v.Headsign != "" {
		t.Fatalf("headsign must be empty without an index, got %q", v.Headsign)
	}
}

func TestRouteStaleDataResets(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	r.walk([2]float64{200, 0}, [2]float64{260, 0}, [2]float64{320, 0})
	r.ts += int64((routeStaleAfter + time.Minute).Seconds())
	v := r.at(380, 0)
	if v.Headsign != "" {
		t.Fatalf("state must reset after a data gap, got %q", v.Headsign)
	}
	v = r.at(440, 0)
	wantRoute(t, v, 90, "East End")
}

func TestRouteUnknownLineUsesGPS(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	var v *domain.Vehicle
	for i := 0; i < 3; i++ {
		lat, lon := geo(200+float64(i)*60, 0)
		veh := newTestVehicle(lat, lon, time.Unix(int64(2000+10*i), 0))
		veh.Line = "999"
		r.s.Update([]*domain.Vehicle{veh})
		v, _ = r.s.Get("1/100/1")
	}
	if v.Headsign != "" || v.Bearing == nil || angleDiff(*v.Bearing, 90) > 2 {
		t.Fatalf("unknown line must keep GPS bearing, got %v %q", v.Bearing, v.Headsign)
	}
}

func TestRouteHeadsignJSON(t *testing.T) {
	b, _ := json.Marshal(domain.Vehicle{Key: "k"})
	if strings.Contains(string(b), "headsign") {
		t.Fatalf("headsign must be omitted when empty: %s", b)
	}
	b, _ = json.Marshal(domain.Vehicle{Key: "k", Headsign: "Metro Młociny"})
	if !strings.Contains(string(b), `"headsign":"Metro Młociny"`) {
		t.Fatalf("headsign missing: %s", b)
	}
}

func TestPruneStaleDropsTracks(t *testing.T) {
	r := newRig(t, shape("E", "East End", [2]float64{0, 0}, [2]float64{2000, 0}))
	r.s.staleAfter = -time.Second
	r.walk([2]float64{200, 0}, [2]float64{260, 0})
	r.s.PruneStale()
	if len(r.s.tracks) != 0 {
		t.Fatalf("tracks not pruned: %d", len(r.s.tracks))
	}
}

// BenchmarkUpdateRoute measures one 10 s feed cycle for 4000 vehicles on 60
// lines with 8 long shape variants each (~3.8M shape points would be extreme;
// this uses 480 shapes of 600 points, ~290k points).
func BenchmarkUpdateRoute(b *testing.B) {
	const lines, variants, ptsPerShape, nVeh = 60, 8, 600, 4000
	var inputs []ShapeInput
	for l := 0; l < lines; l++ {
		for v := 0; v < variants; v++ {
			in := ShapeInput{Line: fmt.Sprint(l), ID: fmt.Sprintf("%d-%d", l, v), Headsign: "x"}
			// Parallel-ish routes crossing the city, ~10 m between points.
			for i := 0; i < ptsPerShape; i++ {
				lat, lon := geo(float64(i)*10, float64(l)*400+float64(v)*3+float64(i%7))
				in.Points = append(in.Points, domain.ShapePoint{Lat: lat, Lon: lon, Sequence: i})
			}
			inputs = append(inputs, in)
		}
	}
	s := New(time.Minute)
	s.SetShapeIndex(NewShapeIndex(inputs))

	vehicles := func(step int) []*domain.Vehicle {
		out := make([]*domain.Vehicle, nVeh)
		for i := range out {
			l := i % lines
			e := float64((i*37+step*150)%5500) + 100
			lat, lon := geo(e, float64(l)*400)
			out[i] = &domain.Vehicle{
				Key: fmt.Sprint("k", i), Line: fmt.Sprint(l), Brigade: "1",
				Lat: lat, Lon: lon, Timestamp: time.Unix(int64(1000+10*step), 0), TileID: "14/1/1",
			}
		}
		return out
	}
	for step := 0; step < 3; step++ {
		s.Update(vehicles(step))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		b.StopTimer()
		batch := vehicles(3 + n)
		b.StartTimer()
		s.Update(batch)
	}
}
