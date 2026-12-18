package store

import (
	"math"
	"time"

	"wabus/internal/domain"
)

// Thresholds for route-based direction tracking.
const (
	routeSnapTolerance  = 45.0  // m: max distance from a shape to count as on it
	routeMinMove        = 10.0  // m: movement needed before a position is recorded
	routeConfirmForward = 40.0  // m: forward progress needed to confirm a shape
	routeConfirmPoints  = 2     // recorded points needed to confirm a shape
	routeWindowBack     = 100.0 // m: search window behind last progress once confirmed
	routeWindowForward  = 600.0 // m: search window ahead of last progress once confirmed
	routeRegressMeters  = 40.0  // m: backwards progress treated as leaving the shape
	routeBackJitter     = 15.0  // m: backwards progress ignored while still a candidate
	routeOffLimit       = 2     // consecutive bad updates before dropping a shape
	routeLookMeters     = 10.0  // m: look-ahead for the shape bearing
	routeAmbiguousDeg   = 30.0  // variants whose bearings differ more than this are ambiguous
	routeAmbiguousDist  = 8.0   // m: mean snap distances closer than this are indistinguishable
	routeStaleAfter     = 3 * time.Minute
	maxRouteCands       = 6
)

type routeCand struct {
	shape    *shapeEntry
	lastProg float64
	fwd      float64 // accumulated forward progress, m
	distSum  float64
	n        int
}

func (c *routeCand) meanDist() float64 { return c.distSum / float64(c.n) }

// routeTrack is the per-vehicle shape-following state. Guarded by Store.mu.
type routeTrack struct {
	line   string
	shapes []*shapeEntry

	hasLast bool
	lastX   float64
	lastY   float64
	lastTS  time.Time // time of the last update seen, for staleness

	cands [maxRouteCands]routeCand
	nc    int

	cur     *shapeEntry // confirmed shape, nil when unconfirmed
	prog    float64
	bad     int
	bearing float64
	hasBrg  bool
}

func (t *routeTrack) reset() {
	t.hasLast = false
	t.nc = 0
	t.cur = nil
	t.bad = 0
	t.hasBrg = false
}

// SetShapeIndex installs a new shape index (nil disables route tracking) and
// discards all per-vehicle tracking state, since shape ids may have changed.
func (s *Store) SetShapeIndex(idx *ShapeIndex) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shapes = idx
	s.tracks = make(map[string]*routeTrack)
}

// updateRoute follows the vehicle along the route shapes of its line and, when
// a shape is confirmed, overrides v.Bearing and sets v.Headsign. Must be
// called with s.mu held for writing, after updateBearing.
func (s *Store) updateRoute(v *domain.Vehicle) {
	idx := s.shapes
	if idx == nil {
		return
	}
	tr := s.tracks[v.Key]
	if tr == nil || tr.line != v.Line {
		shapes := idx.byLine[v.Line]
		if len(shapes) == 0 {
			delete(s.tracks, v.Key)
			return
		}
		tr = &routeTrack{line: v.Line, shapes: shapes}
		s.tracks[v.Key] = tr
	}

	x, y := idx.project(v.Lat, v.Lon)
	if tr.hasLast {
		gap := v.Timestamp.Sub(tr.lastTS)
		tr.lastTS = v.Timestamp
		if gap > routeStaleAfter {
			tr.reset()
		} else if math.Hypot(x-tr.lastX, y-tr.lastY) < routeMinMove {
			// Stopped (or jitter): keep the last confirmed state as is.
			tr.apply(v)
			return
		}
	}
	tr.lastTS = v.Timestamp
	tr.hasLast = true
	tr.lastX, tr.lastY = x, y

	if tr.cur != nil {
		tr.follow(x, y)
	}
	if tr.cur == nil {
		tr.search(x, y)
	}
	tr.apply(v)
}

func (t *routeTrack) apply(v *domain.Vehicle) {
	if t.cur == nil || !t.hasBrg {
		return
	}
	if v.Bearing != nil {
		*v.Bearing = t.bearing
	} else {
		b := t.bearing
		v.Bearing = &b
	}
	v.Headsign = t.cur.headsign
}

// follow advances a confirmed shape; after routeOffLimit consecutive bad
// updates (off the shape or going backwards along it) the shape is dropped.
func (t *routeTrack) follow(x, y float64) {
	_, prog, ok := t.cur.snapWindow(x, y, t.prog-routeWindowBack, t.prog+routeWindowForward, routeSnapTolerance)
	if ok && prog >= t.prog-routeRegressMeters {
		t.bad = 0
		t.prog = prog
		if b, bok := t.cur.bearingAt(prog); bok {
			t.bearing, t.hasBrg = b, true
		}
		return
	}
	t.bad++
	if t.bad >= routeOffLimit {
		t.cur = nil
		t.nc = 0
		t.bad = 0
		t.hasBrg = false
	}
}

// search updates the candidate shapes with the new position and confirms one
// when it shows consistent forward progress.
func (t *routeTrack) search(x, y float64) {
	var next [maxRouteCands]routeCand
	nn := 0

	for _, sh := range t.shapes {
		var old *routeCand
		for i := 0; i < t.nc; i++ {
			if t.cands[i].shape == sh {
				old = &t.cands[i]
				break
			}
		}

		var c routeCand
		matched := false
		if old != nil {
			// Prefer continuity: look near the last progress first.
			if d, p, ok := sh.snapWindow(x, y, old.lastProg-routeWindowBack, old.lastProg+routeWindowForward, routeSnapTolerance); ok {
				c = *old
				switch delta := p - old.lastProg; {
				case delta >= 0:
					c.fwd += delta
				case delta < -routeBackJitter:
					c.fwd = 0
				}
				c.lastProg = p
				c.distSum += d
				c.n++
				matched = true
			}
		}
		if !matched {
			d, p, ok := sh.snapFull(x, y, routeSnapTolerance)
			if !ok {
				continue
			}
			c = routeCand{shape: sh, lastProg: p, distSum: d, n: 1}
		}

		if nn < maxRouteCands {
			next[nn] = c
			nn++
		} else {
			// Keep the closest candidates when many shapes overlap.
			worst := 0
			for i := 1; i < nn; i++ {
				if next[i].meanDist() > next[worst].meanDist() {
					worst = i
				}
			}
			if c.meanDist() < next[worst].meanDist() {
				next[worst] = c
			}
		}
	}
	t.cands = next
	t.nc = nn

	t.tryConfirm()
}

func (t *routeTrack) tryConfirm() {
	best := -1
	count := 0
	for i := 0; i < t.nc; i++ {
		c := &t.cands[i]
		if c.n < routeConfirmPoints || c.fwd < routeConfirmForward {
			continue
		}
		count++
		if best < 0 || c.meanDist() < t.cands[best].meanDist() ||
			(c.meanDist() == t.cands[best].meanDist() && c.fwd > t.cands[best].fwd) {
			best = i
		}
	}
	if best < 0 {
		return
	}
	b := &t.cands[best]
	bb, bok := b.shape.bearingAt(b.lastProg)
	if !bok {
		return
	}
	if count > 1 {
		// Variants that agree on direction are interchangeable; variants that
		// disagree and cannot be told apart by distance stay ambiguous.
		for i := 0; i < t.nc; i++ {
			c := &t.cands[i]
			if i == best || c.n < routeConfirmPoints || c.fwd < routeConfirmForward {
				continue
			}
			if c.meanDist()-b.meanDist() >= routeAmbiguousDist {
				continue
			}
			if cb, ok := c.shape.bearingAt(c.lastProg); ok && angleDelta(cb, bb) > routeAmbiguousDeg {
				return
			}
		}
	}
	t.cur = b.shape
	t.prog = b.lastProg
	t.bearing, t.hasBrg = bb, true
	t.bad = 0
	t.nc = 0
}

// angleDelta returns the smallest absolute difference between two bearings.
func angleDelta(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360.0)
	if d > 180.0 {
		d = 360.0 - d
	}
	return d
}
