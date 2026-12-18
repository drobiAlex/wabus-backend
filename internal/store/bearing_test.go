package store

import (
	"math"
	"testing"
	"time"

	"wabus/internal/domain"
)

const (
	baseLat = 52.23
	baseLon = 21.01
)

func newTestVehicle(lat, lon float64, ts time.Time) *domain.Vehicle {
	return &domain.Vehicle{
		Key:       "1/100/1",
		Line:      "520",
		Brigade:   "1",
		Type:      domain.VehicleTypeBus,
		Lat:       lat,
		Lon:       lon,
		Timestamp: ts,
		TileID:    "14/1/1",
	}
}

// angleDiff returns the smallest absolute difference between two angles.
func angleDiff(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360.0)
	if d > 180.0 {
		d = 360.0 - d
	}
	return d
}

func TestBearingFirstPositionIsNil(t *testing.T) {
	s := New(time.Minute)
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon, time.Unix(1000, 0))})

	got, ok := s.Get("1/100/1")
	if !ok {
		t.Fatal("vehicle not found")
	}
	if got.Bearing != nil {
		t.Fatalf("expected nil bearing, got %v", *got.Bearing)
	}
}

func TestBearingNorth(t *testing.T) {
	s := New(time.Minute)
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon, time.Unix(1000, 0))})
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat+0.001, baseLon, time.Unix(1010, 0))})

	got, _ := s.Get("1/100/1")
	if got.Bearing == nil {
		t.Fatal("expected bearing, got nil")
	}
	if angleDiff(*got.Bearing, 0) > 1.0 {
		t.Fatalf("expected bearing near 0, got %v", *got.Bearing)
	}
}

func TestBearingEast(t *testing.T) {
	s := New(time.Minute)
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon, time.Unix(1000, 0))})
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon+0.001, time.Unix(1010, 0))})

	got, _ := s.Get("1/100/1")
	if got.Bearing == nil {
		t.Fatal("expected bearing, got nil")
	}
	if angleDiff(*got.Bearing, 90) > 1.0 {
		t.Fatalf("expected bearing near 90, got %v", *got.Bearing)
	}
}

func TestBearingJitterKeepsPrevious(t *testing.T) {
	s := New(time.Minute)
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon, time.Unix(1000, 0))})
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat+0.001, baseLon, time.Unix(1010, 0))})

	// About 5 m east: below the threshold.
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat+0.001, baseLon+0.00007, time.Unix(1020, 0))})

	got, _ := s.Get("1/100/1")
	if got.Bearing == nil {
		t.Fatal("expected bearing to be kept, got nil")
	}
	if angleDiff(*got.Bearing, 0) > 1.0 {
		t.Fatalf("expected bearing near 0, got %v", *got.Bearing)
	}
	if s.rings["1/100/1"].count != 2 {
		t.Fatalf("expected ring count 2, got %d", s.rings["1/100/1"].count)
	}
}

func TestBearingRingCapsAtThree(t *testing.T) {
	s := New(time.Minute)
	for i := 0; i < 6; i++ {
		lat := baseLat + 0.001*float64(i)
		s.Update([]*domain.Vehicle{newTestVehicle(lat, baseLon, time.Unix(int64(1000+10*i), 0))})
	}
	if s.rings["1/100/1"].count != 3 {
		t.Fatalf("expected ring count 3, got %d", s.rings["1/100/1"].count)
	}
}

func TestBearingPruneRemovesState(t *testing.T) {
	s := New(time.Millisecond)
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat, baseLon, time.Unix(1000, 0))})
	s.Update([]*domain.Vehicle{newTestVehicle(baseLat+0.001, baseLon, time.Unix(1010, 0))})

	time.Sleep(20 * time.Millisecond)
	s.PruneStale()

	if len(s.rings) != 0 {
		t.Fatalf("expected no rings, got %d", len(s.rings))
	}
	if len(s.bearings) != 0 {
		t.Fatalf("expected no bearings, got %d", len(s.bearings))
	}
}

func TestBearingDegreesWest(t *testing.T) {
	b := bearingDegrees(baseLat, baseLon, baseLat, baseLon-0.001)
	if angleDiff(b, 270) > 1.0 {
		t.Fatalf("expected near 270, got %v", b)
	}
	if b < 0 || b >= 360 {
		t.Fatalf("bearing out of range: %v", b)
	}
}

func TestDistanceMeters(t *testing.T) {
	d := distanceMeters(baseLat, baseLon, baseLat+0.001, baseLon)
	if d < 105 || d > 118 {
		t.Fatalf("expected about 111 m, got %v", d)
	}
}
