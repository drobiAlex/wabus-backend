package store

import (
	"math"

	"wabus/internal/domain"
)

// chunkSegs is the number of consecutive shape segments covered by one
// bounding box in the spatial prefilter.
const chunkSegs = 16

// ShapeInput is the raw material for one indexed shape.
type ShapeInput struct {
	Line     string
	ID       string
	Headsign string
	Points   []domain.ShapePoint
}

type bbox32 struct {
	minX, minY, maxX, maxY float32
}

// shapeEntry is one route shape projected into local metres, with cumulative
// distances and a chunked bounding-box prefilter. Immutable after build.
type shapeEntry struct {
	id       string
	headsign string
	x, y     []float32
	cum      []float32 // cumulative metres along the shape, len == len(x)
	chunks   []bbox32  // bounding box per chunkSegs segments
	bb       bbox32
}

// ShapeIndex holds all shapes grouped by line, projected into a local metric
// plane. It is immutable once built and safe for concurrent reads.
type ShapeIndex struct {
	lat0, lon0 float64
	kx, ky     float64 // metres per degree of longitude / latitude
	byLine     map[string][]*shapeEntry
}

// NewShapeIndex projects and indexes the given shapes. Shapes with fewer than
// two points or zero length are skipped.
func NewShapeIndex(inputs []ShapeInput) *ShapeIndex {
	idx := &ShapeIndex{byLine: make(map[string][]*shapeEntry)}

	var minLat, maxLat, minLon, maxLon float64
	first := true
	for _, in := range inputs {
		for _, p := range in.Points {
			if first {
				minLat, maxLat, minLon, maxLon = p.Lat, p.Lat, p.Lon, p.Lon
				first = false
				continue
			}
			minLat = math.Min(minLat, p.Lat)
			maxLat = math.Max(maxLat, p.Lat)
			minLon = math.Min(minLon, p.Lon)
			maxLon = math.Max(maxLon, p.Lon)
		}
	}
	if first {
		return idx
	}
	idx.lat0 = (minLat + maxLat) / 2
	idx.lon0 = (minLon + maxLon) / 2
	idx.ky = earthRadiusMeters * math.Pi / 180.0
	idx.kx = idx.ky * math.Cos(toRadians(idx.lat0))

	for _, in := range inputs {
		if in.Line == "" || len(in.Points) < 2 {
			continue
		}
		if e := idx.buildEntry(in); e != nil {
			idx.byLine[in.Line] = append(idx.byLine[in.Line], e)
		}
	}
	return idx
}

func (idx *ShapeIndex) project(lat, lon float64) (x, y float64) {
	return (lon - idx.lon0) * idx.kx, (lat - idx.lat0) * idx.ky
}

func (idx *ShapeIndex) buildEntry(in ShapeInput) *shapeEntry {
	n := len(in.Points)
	e := &shapeEntry{
		id:       in.ID,
		headsign: in.Headsign,
		x:        make([]float32, n),
		y:        make([]float32, n),
		cum:      make([]float32, n),
	}
	var px, py, total float64
	for i, p := range in.Points {
		x, y := idx.project(p.Lat, p.Lon)
		if i > 0 {
			total += math.Hypot(x-px, y-py)
		}
		e.x[i], e.y[i], e.cum[i] = float32(x), float32(y), float32(total)
		px, py = x, y
	}
	if total <= 0 {
		return nil
	}

	nseg := n - 1
	e.chunks = make([]bbox32, 0, (nseg+chunkSegs-1)/chunkSegs)
	for s0 := 0; s0 < nseg; s0 += chunkSegs {
		s1 := min(s0+chunkSegs, nseg)
		b := bbox32{e.x[s0], e.y[s0], e.x[s0], e.y[s0]}
		for i := s0; i <= s1; i++ {
			b.minX = min(b.minX, e.x[i])
			b.maxX = max(b.maxX, e.x[i])
			b.minY = min(b.minY, e.y[i])
			b.maxY = max(b.maxY, e.y[i])
		}
		e.chunks = append(e.chunks, b)
	}
	e.bb = e.chunks[0]
	for _, b := range e.chunks[1:] {
		e.bb.minX = min(e.bb.minX, b.minX)
		e.bb.maxX = max(e.bb.maxX, b.maxX)
		e.bb.minY = min(e.bb.minY, b.minY)
		e.bb.maxY = max(e.bb.maxY, b.maxY)
	}
	return e
}

func (e *shapeEntry) length() float64 { return float64(e.cum[len(e.cum)-1]) }

func (b *bbox32) near(x, y, tol float64) bool {
	return x >= float64(b.minX)-tol && x <= float64(b.maxX)+tol &&
		y >= float64(b.minY)-tol && y <= float64(b.maxY)+tol
}

// segProj returns the squared distance from p to segment a-b and the
// fractional position t in [0,1] of the closest point.
func segProj(ax, ay, bx, by, px, py float64) (d2, t float64) {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 > 0 {
		t = ((px-ax)*dx + (py-ay)*dy) / l2
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	cx, cy := ax+t*dx, ay+t*dy
	ex, ey := px-cx, py-cy
	return ex*ex + ey*ey, t
}

// snapFull projects (x,y) onto the whole shape and returns the nearest point
// within tol, as distance and progress (metres from the shape start).
func (e *shapeEntry) snapFull(x, y, tol float64) (dist, prog float64, ok bool) {
	if !e.bb.near(x, y, tol) {
		return 0, 0, false
	}
	nseg := len(e.x) - 1
	best := tol * tol
	bs, bt := -1, 0.0
	for c := range e.chunks {
		if !e.chunks[c].near(x, y, tol) {
			continue
		}
		s0 := c * chunkSegs
		s1 := min(s0+chunkSegs, nseg)
		for s := s0; s < s1; s++ {
			d2, t := segProj(float64(e.x[s]), float64(e.y[s]), float64(e.x[s+1]), float64(e.y[s+1]), x, y)
			if d2 <= best {
				best, bs, bt = d2, s, t
			}
		}
	}
	if bs < 0 {
		return 0, 0, false
	}
	c0, c1 := float64(e.cum[bs]), float64(e.cum[bs+1])
	return math.Sqrt(best), c0 + bt*(c1-c0), true
}

// snapWindow is like snapFull but only considers progress in [lo, hi].
func (e *shapeEntry) snapWindow(x, y, lo, hi, tol float64) (dist, prog float64, ok bool) {
	nseg := len(e.x) - 1
	s0, s1 := e.segFor(lo), e.segFor(hi)
	best := tol * tol
	bs, bt := -1, 0.0
	for s := s0; s <= s1 && s < nseg; s++ {
		d2, t := segProj(float64(e.x[s]), float64(e.y[s]), float64(e.x[s+1]), float64(e.y[s+1]), x, y)
		if d2 <= best {
			best, bs, bt = d2, s, t
		}
	}
	if bs < 0 {
		return 0, 0, false
	}
	c0, c1 := float64(e.cum[bs]), float64(e.cum[bs+1])
	return math.Sqrt(best), c0 + bt*(c1-c0), true
}

// segFor returns the index of the segment containing progress p, clamped to
// the valid segment range.
func (e *shapeEntry) segFor(p float64) int {
	nseg := len(e.x) - 1
	lo, hi := 0, nseg // find last i in [0,nseg) with cum[i] <= p
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if float64(e.cum[mid]) <= p {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo > nseg-1 {
		lo = nseg - 1
	}
	return lo
}

func (e *shapeEntry) pointAt(p float64) (x, y float64) {
	if p <= 0 {
		return float64(e.x[0]), float64(e.y[0])
	}
	if p >= e.length() {
		n := len(e.x) - 1
		return float64(e.x[n]), float64(e.y[n])
	}
	s := e.segFor(p)
	c0, c1 := float64(e.cum[s]), float64(e.cum[s+1])
	t := 0.0
	if c1 > c0 {
		t = (p - c0) / (c1 - c0)
	}
	x = float64(e.x[s]) + t*float64(e.x[s+1]-e.x[s])
	y = float64(e.y[s]) + t*float64(e.y[s+1]-e.y[s])
	return x, y
}

// bearingAt returns the direction of travel along the shape at progress p,
// looking routeLookMeters ahead (or back from the end of the shape).
func (e *shapeEntry) bearingAt(p float64) (deg float64, ok bool) {
	p0, p1 := p, p+routeLookMeters
	if total := e.length(); p1 > total {
		p1 = total
		p0 = math.Max(0, total-routeLookMeters)
	}
	ax, ay := e.pointAt(p0)
	bx, by := e.pointAt(p1)
	dx, dy := bx-ax, by-ay
	if dx*dx+dy*dy < 1 {
		return 0, false
	}
	deg = math.Mod(math.Atan2(dx, dy)*180.0/math.Pi+360.0, 360.0)
	return roundBearing(deg), true
}
