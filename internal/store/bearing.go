package store

import "math"

// minMoveMeters is the minimum distance a vehicle must move before its
// position is recorded for bearing calculation. Smaller moves are GPS jitter.
const minMoveMeters = 15.0

const earthRadiusMeters = 6371000.0

// ringSize is the number of recent positions kept per vehicle.
const ringSize = 3

type ringPoint struct {
	lat float64
	lon float64
}

// posRing keeps up to ringSize recent positions, oldest first.
type posRing struct {
	pts   [ringSize]ringPoint
	count int
}

// push appends a point, dropping the oldest one when the ring is full.
func (r *posRing) push(lat, lon float64) {
	if r.count == ringSize {
		for i := 0; i < ringSize-1; i++ {
			r.pts[i] = r.pts[i+1]
		}
		r.pts[ringSize-1] = ringPoint{lat: lat, lon: lon}
		return
	}
	r.pts[r.count] = ringPoint{lat: lat, lon: lon}
	r.count++
}

// last returns the newest point. Only valid when count > 0.
func (r *posRing) last() ringPoint {
	return r.pts[r.count-1]
}

// first returns the oldest point. Only valid when count > 0.
func (r *posRing) first() ringPoint {
	return r.pts[0]
}

func toRadians(deg float64) float64 {
	return deg * math.Pi / 180.0
}

// distanceMeters returns the approximate distance between two points
// using an equirectangular projection (accurate enough for short distances).
func distanceMeters(lat1, lon1, lat2, lon2 float64) float64 {
	meanLat := toRadians((lat1 + lat2) / 2.0)
	x := toRadians(lon2-lon1) * math.Cos(meanLat)
	y := toRadians(lat2 - lat1)
	return math.Sqrt(x*x+y*y) * earthRadiusMeters
}

// bearingDegrees returns the initial bearing from point 1 to point 2 in
// degrees clockwise from north, normalised to [0, 360).
func bearingDegrees(lat1, lon1, lat2, lon2 float64) float64 {
	phi1 := toRadians(lat1)
	phi2 := toRadians(lat2)
	dLon := toRadians(lon2 - lon1)

	y := math.Sin(dLon) * math.Cos(phi2)
	x := math.Cos(phi1)*math.Sin(phi2) - math.Sin(phi1)*math.Cos(phi2)*math.Cos(dLon)

	deg := math.Atan2(y, x) * 180.0 / math.Pi
	deg = math.Mod(deg+360.0, 360.0)
	return deg
}

// roundBearing rounds to 1 decimal and maps 360.0 back to 0.
func roundBearing(deg float64) float64 {
	r := math.Round(deg*10.0) / 10.0
	if r >= 360.0 {
		r = 0
	}
	return r
}
