package selection

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// ---------------------------------------------------------------------------
// Pareto candidate prototypes (test-only; production files are untouched).
//
// All helpers are prefixed with "cand" so this file is self-contained and
// cannot collide with helpers in other test files in package selection.
//
// Reference semantics (verbatim from selection/pareto.go):
//   a dominates b iff for EVERY configured metric both sides are present and no
//   worse, and for AT LEAST ONE metric a is strictly better. Every candidate
//   dominated by >= 1 other candidate is excluded with one reason per dominator
//   in input order. If len(kept) == 0 the original returns (items, nil).
//
// Prototypes intentionally emit a single reason (the first dominator witness)
// instead of one reason per dominator; that explanation change is under
// evaluation. Differential tests verify excluded sets and that every witness
// is a true dominator, while ignoring the all-dominators reason count.
// ---------------------------------------------------------------------------

const candReasonPrefix = "dominated by path "
const candReasonSuffix = " on the configured Pareto metrics"

func candReason(id domain.PathID) string {
	return candReasonPrefix + string(id) + candReasonSuffix
}

// candFilterOriginal is a verbatim copy of the body of pareto.go's paretoFilter
// (with dominates -> candDominatesOriginal), kept as a local frozen reference
// baseline. The name is prefixed to avoid colliding with the reference copy in
// pareto_bench_test.go.
func candFilterOriginal(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	dominatedBy := make([][]domain.PathID, len(items))
	for i := range items {
		for j := range items {
			if i == j {
				continue
			}
			if candDominatesOriginal(items[j], items[i], metrics) {
				dominatedBy[i] = append(dominatedBy[i], items[j].cand.Path.ID)
			}
		}
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i, item := range items {
		if len(dominatedBy[i]) > 0 {
			reasons := make([]string, 0, len(dominatedBy[i]))
			for _, id := range dominatedBy[i] {
				reasons = append(reasons, "dominated by path "+string(id)+" on the configured Pareto metrics")
			}
			excluded = append(excluded, ExcludedPath{
				PathID:      item.cand.Path.ID,
				DisplayName: item.cand.Path.DisplayName,
				Reasons:     reasons,
			})
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 {
		return items, nil
	}
	return kept, excluded
}

func candDominatesOriginal(a, b evaluated, metrics []ParetoMetric) bool {
	strict := false
	for _, metric := range metrics {
		av, aok := a.metrics[metric.Metric]
		bv, bok := b.metrics[metric.Metric]
		if !aok || !bok || !av.Present || !bv.Present {
			return false
		}
		switch metric.Direction {
		case LowerIsBetter:
			if av.Value > bv.Value {
				return false
			}
			if av.Value < bv.Value {
				strict = true
			}
		case HigherIsBetter:
			if av.Value < bv.Value {
				return false
			}
			if av.Value > bv.Value {
				strict = true
			}
		default:
			return false
		}
	}
	return strict
}

// ---------------------------------------------------------------------------
// Shared compact representation and output assembly.
// ---------------------------------------------------------------------------

// candCompact holds a pre-extracted flat float64 matrix normalized so that
// smaller is always better. All items in orig are "complete": every configured
// metric is present and every configured direction is valid.
//
// Normalization uses IEEE-754 negation (-Value) for HigherIsBetter. For all
// finite float64 values (including +/-0 and +/-Inf) negation is exact and
// cannot overflow (the exponent range is symmetric), and -(-x) == x; for NaN,
// both < and > remain false, matching the original comparison behavior. On
// integer domains negation would overflow at MinInt, so a direct comparison
// for HigherIsBetter would be required there; that is why the comparison
// helper operates on the original direction semantics via an exact transform.
type candCompact struct {
	items    []evaluated
	metrics  []ParetoMetric
	orig     []int     // original item index for each compact point
	vals     []float64 // flat orig_count * m, normalized to lower-is-better
	complete []bool    // len(items): true if item participates in dominance
	m        int
	valid    bool // false if any configured direction is invalid
}

func (c *candCompact) vec(p int) []float64 {
	return c.vals[p*c.m : (p+1)*c.m]
}

func (c *candCompact) hasNaN() bool {
	for _, v := range c.vals {
		if math.IsNaN(v) {
			return true
		}
	}
	return false
}

func candExtractCompact(items []evaluated, metrics []ParetoMetric) candCompact {
	c := candCompact{
		items:    items,
		metrics:  metrics,
		complete: make([]bool, len(items)),
		m:        len(metrics),
		valid:    true,
	}
	// An invalid direction makes dominates() return false for every pair, so
	// no candidate can ever be dominated; treat all items as non-participating.
	for _, pm := range metrics {
		if pm.Direction != LowerIsBetter && pm.Direction != HigherIsBetter {
			c.valid = false
			return c
		}
	}
	for i := range items {
		ok := true
		for _, pm := range metrics {
			rv, exists := items[i].metrics[pm.Metric]
			if !exists || !rv.Present {
				ok = false
				break
			}
		}
		c.complete[i] = ok
		if !ok {
			continue
		}
		c.orig = append(c.orig, i)
		for _, pm := range metrics {
			v := items[i].metrics[pm.Metric].Value
			if pm.Direction == HigherIsBetter {
				v = -v
			}
			c.vals = append(c.vals, v)
		}
	}
	return c
}

// candDominatesVec is dominates() on normalized (lower-is-better) vectors.
// NaN comparison behavior matches candDominatesOriginal: NaN is neither worse
// nor strictly better on that axis.
func candDominatesVec(a, b []float64) bool {
	strict := false
	for i := range a {
		if a[i] > b[i] {
			return false
		}
		if a[i] < b[i] {
			strict = true
		}
	}
	return strict
}

// candInitialSurvivor marks every incomplete item (non-participating, always
// kept) as a survivor. Complete items start false and become true only when a
// dominance algorithm proves them non-dominated.
func candInitialSurvivor(c *candCompact) []bool {
	survivor := make([]bool, len(c.items))
	for i := range c.items {
		survivor[i] = !c.complete[i]
	}
	return survivor
}

// candAssemble rebuilds the kept and excluded slices in input order.
// Incomplete items always have survivor[i] == true (they never dominate and
// are never dominated). Any excluded item must carry a valid witness index.
func candAssemble(items []evaluated, survivor []bool, witness []int) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 {
		return items, nil
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i := range items {
		if survivor[i] || witness[i] < 0 {
			kept = append(kept, items[i])
			continue
		}
		excluded = append(excluded, ExcludedPath{
			PathID:      items[i].cand.Path.ID,
			DisplayName: items[i].cand.Path.DisplayName,
			Reasons:     []string{candReason(items[witness[i]].cand.Path.ID)},
		})
	}
	// Original fallback: an empty front disables the Pareto exclusion entirely.
	// Strict dominance is acyclic so this is unreachable for normal inputs, but
	// it is retained for byte-level semantic parity.
	if len(kept) == 0 {
		return items, nil
	}
	return kept, excluded
}

func candSortedCompact(c *candCompact) candCompact {
	out := *c
	out.orig = make([]int, len(c.orig))
	out.vals = make([]float64, len(c.vals))
	order := make([]int, len(c.orig))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		for k := 0; k < c.m; k++ {
			if c.vals[a*c.m+k] != c.vals[b*c.m+k] {
				return c.vals[a*c.m+k] < c.vals[b*c.m+k]
			}
		}
		return false
	})
	for dst, src := range order {
		out.orig[dst] = c.orig[src]
		copy(out.vals[dst*c.m:(dst+1)*c.m], c.vals[src*c.m:(src+1)*c.m])
	}
	return out
}

// ---------------------------------------------------------------------------
// 1. Pairwise with early exit on first dominator.
// ---------------------------------------------------------------------------

// paretoFilterEarlyExit scans pairs in input order and stops at the first
// dominator for each candidate. Memory is O(n) instead of the original's
// O(n^2) per-dominator slices; reasons are a single witness instead of one per
// dominator. Kept and excluded order both follow input order.
func paretoFilterEarlyExit(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i := range items {
		witness := -1
		for j := range items {
			if j == i {
				continue
			}
			if candDominatesOriginal(items[j], items[i], metrics) {
				witness = j
				break
			}
		}
		if witness >= 0 {
			excluded = append(excluded, ExcludedPath{
				PathID:      items[i].cand.Path.ID,
				DisplayName: items[i].cand.Path.DisplayName,
				Reasons:     []string{candReason(items[witness].cand.Path.ID)},
			})
			continue
		}
		kept = append(kept, items[i])
	}
	if len(kept) == 0 {
		return items, nil
	}
	return kept, excluded
}

// ---------------------------------------------------------------------------
// 2. Compact pre-extracted matrix + incremental skyline.
// ---------------------------------------------------------------------------

// paretoFilterCompact pre-extracts one normalized float64 matrix (O(n*m) map
// lookups instead of O(n^2*m)) and partitions complete vs incomplete
// candidates. Incomplete candidates never participate in dominance and are
// always kept. Complete candidates are processed in input order against the
// current skyline: the first skyline member that dominates a newcomer is its
// witness; otherwise the newcomer evicts every skyline member it dominates.
//
// Reason parity: incremental skyline emits the earliest dominator *among
// surviving front members*, which can differ from the earliest dominator in
// the full input order if an earlier dominator was itself dominated. Under
// finite coordinates strict dominance is transitive, so the witness is always
// a true dominator; with NaN inputs this may not hold, so NaN falls back to
// the exact pairwise early-exit path.
func paretoFilterCompact(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	c := candExtractCompact(items, metrics)
	if !c.valid {
		return items, nil
	}
	if c.hasNaN() {
		return paretoFilterEarlyExit(items, metrics)
	}
	survivor := candInitialSurvivor(&c)
	witness := make([]int, len(items))
	skyline := make([]int, 0, len(c.orig))
	for p := 0; p < len(c.orig); p++ {
		vp := c.vec(p)
		dominating := -1
		for _, s := range skyline {
			if candDominatesVec(c.vec(s), vp) {
				dominating = c.orig[s]
				break
			}
		}
		if dominating >= 0 {
			witness[c.orig[p]] = dominating
			continue
		}
		out := skyline[:0]
		for _, s := range skyline {
			if candDominatesVec(vp, c.vec(s)) {
				witness[c.orig[s]] = c.orig[p]
				continue
			}
			out = append(out, s)
		}
		skyline = append(out, p)
	}
	for _, s := range skyline {
		survivor[c.orig[s]] = true
	}
	return candAssemble(items, survivor, witness)
}

// ---------------------------------------------------------------------------
// 2b. Dimension-wise (SoA) prototype of the same incremental skyline.
// ---------------------------------------------------------------------------

// paretoFilterSoA keeps the same algorithm and semantics as the production
// compact skyline, but stores normalized values in a structure-of-arrays layout
// (byDim[dim][point]) after an explicit O(n*m) transpose. It exists only to
// measure whether a dimension-wise layout helps in portable Go; it is not used
// in production.
func paretoFilterSoA(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	m := len(metrics)
	for _, pm := range metrics {
		if pm.Direction != LowerIsBetter && pm.Direction != HigherIsBetter {
			return items, nil
		}
	}
	orig := make([]int, 0, len(items))
	byDim := make([][]float64, m)
	for i := range items {
		ok := true
		for _, pm := range metrics {
			rv, exists := items[i].metrics[pm.Metric]
			if !exists || !rv.Present || math.IsNaN(rv.Value) || math.IsInf(rv.Value, 0) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		p := len(orig)
		orig = append(orig, i)
		for j, pm := range metrics {
			v := items[i].metrics[pm.Metric].Value
			if pm.Direction == HigherIsBetter {
				v = -v
			}
			byDim[j] = append(byDim[j], v)
		}
		_ = p
	}
	survivor := make([]bool, len(items))
	witness := make([]int, len(items))
	for i := range witness {
		witness[i] = -1
	}
	participates := make([]bool, len(items))
	for _, o := range orig {
		participates[o] = true
	}
	for i := range items {
		if !participates[i] {
			survivor[i] = true
		}
	}
	skyline := make([]int, 0, len(orig))
	for p := 0; p < len(orig); p++ {
		dominating := -1
		for _, s := range skyline {
			if candDominatesSoA(byDim, s, p) {
				dominating = orig[s]
				break
			}
		}
		if dominating >= 0 {
			witness[orig[p]] = dominating
			continue
		}
		out := skyline[:0]
		for _, s := range skyline {
			if candDominatesSoA(byDim, p, s) {
				witness[orig[s]] = orig[p]
				continue
			}
			out = append(out, s)
		}
		skyline = append(out, p)
	}
	for _, s := range skyline {
		survivor[orig[s]] = true
	}
	return candAssemble(items, survivor, witness)
}

func candDominatesSoA(d [][]float64, a, b int) bool {
	strict := false
	for j := range d {
		av, bv := d[j][a], d[j][b]
		if av > bv {
			return false
		}
		if av < bv {
			strict = true
		}
	}
	return strict
}

// ---------------------------------------------------------------------------
// 3 & 4. 2D sort & sweep, and reuse-sorted variant.
// ---------------------------------------------------------------------------

type candPoint2D struct {
	x, y float64 // normalized to lower-is-better
	orig int     // original item index
}

// candSweep2DComplete is the shared O(k) sweep for complete 2D points sorted
// by (x asc, y asc, orig asc). Processing order is increasing normalized
// coordinate: earlier points can dominate later ones on x (strictly) or on
// equal x with strictly smaller y.
//
// For each x group (all sharing x):
//   - priorBestY is the minimum y over all points in strictly earlier x groups,
//     with priorWitness a survivor attaining it. Any point in this group with
//     y >= priorBestY is dominated (strict improvement on x from priorWitness).
//   - groupMinY is the minimum y in this group. Any point with y > groupMinY
//     is dominated by the groupMinY witness (same x, strict improvement on y).
//   - Points with y == groupMinY and groupMinY > priorBestY are NOT dominated:
//     equal vectors never dominate each other, so ALL duplicate points survive.
func candSweep2DComplete(n int, complete []bool, pts []candPoint2D) ([]bool, []int) {
	survivor := make([]bool, n)
	for i := range complete {
		survivor[i] = !complete[i]
	}
	witness := make([]int, n)
	priorBestY := math.Inf(1)
	priorWitness := -1
	for start := 0; start < len(pts); {
		end := start + 1
		for end < len(pts) && pts[end].x == pts[start].x {
			end++
		}
		groupMinY := pts[start].y
		groupWitness := pts[start].orig
		for k := start; k < end; k++ {
			p := pts[k]
			switch {
			case priorBestY <= p.y:
				witness[p.orig] = priorWitness
			case p.y > groupMinY:
				witness[p.orig] = groupWitness
			default:
				survivor[p.orig] = true
			}
		}
		// Only a strictly smaller groupMinY produces a new survivor witness,
		// keeping priorWitness a genuine front point for subsequent groups.
		if groupMinY < priorBestY {
			priorBestY = groupMinY
			priorWitness = groupWitness
		}
		start = end
	}
	return survivor, witness
}

// paretoFilter2DSweep is the specialized 2D (m == 2) sort-and-sweep skyline:
// O(n log n + n*m) time and O(n) extra space, vs O(n^2*m) pairwise. Other
// dimensions fall back to paretoFilterCompact; NaN coordinates fall back to
// paretoFilterEarlyExit because NaN breaks the sort's total order.
func paretoFilter2DSweep(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	if len(metrics) != 2 {
		return paretoFilterCompact(items, metrics)
	}
	c := candExtractCompact(items, metrics)
	if !c.valid {
		return items, nil
	}
	if c.hasNaN() {
		return paretoFilterEarlyExit(items, metrics)
	}
	pts := make([]candPoint2D, 0, len(c.orig))
	for p, orig := range c.orig {
		pts = append(pts, candPoint2D{x: c.vals[p*2], y: c.vals[p*2+1], orig: orig})
	}
	sort.Slice(pts, func(i, j int) bool {
		if pts[i].x != pts[j].x {
			return pts[i].x < pts[j].x
		}
		if pts[i].y != pts[j].y {
			return pts[i].y < pts[j].y
		}
		return pts[i].orig < pts[j].orig
	})
	survivor, witness := candSweep2DComplete(len(items), c.complete, pts)
	return candAssemble(items, survivor, witness)
}

// paretoFilter2DReuseSorted skips the O(n log n) sort of paretoFilter2DSweep
// and runs the identical linear sweep on an already-sorted input.
//
// Exact precondition: len(metrics) == 2, every configured direction is valid,
// no NaN values, and the COMPLETE subset of items in input order is already
// sorted lexicographically by (normalized(metric0), normalized(metric1))
// ascending, where normalized(v) = v for LowerIsBetter and -v for
// HigherIsBetter (smaller normalized coordinate = better value). Ties are
// broken by input order. Items with a missing metric may appear anywhere and
// are ignored by the scan. In short: better-first on both normalized axes.
//
// Sortedness is verified in O(n) before the scan; on violation (or m != 2)
// the function falls back to paretoFilter2DSweep / paretoFilterCompact so the
// result is always correct. Callers must still verify the sortedness upstream
// to actually obtain the no-sort fast path.
func paretoFilter2DReuseSorted(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	if len(metrics) != 2 {
		return paretoFilterCompact(items, metrics)
	}
	c := candExtractCompact(items, metrics)
	if !c.valid {
		return items, nil
	}
	if c.hasNaN() {
		return paretoFilterEarlyExit(items, metrics)
	}
	pts := make([]candPoint2D, 0, len(c.orig))
	for p, orig := range c.orig {
		x, y := c.vals[p*2], c.vals[p*2+1]
		if len(pts) > 0 {
			prev := pts[len(pts)-1]
			if x < prev.x || (x == prev.x && y < prev.y) {
				return paretoFilter2DSweep(items, metrics)
			}
		}
		pts = append(pts, candPoint2D{x: x, y: y, orig: orig})
	}
	survivor, witness := candSweep2DComplete(len(items), c.complete, pts)
	return candAssemble(items, survivor, witness)
}

// ---------------------------------------------------------------------------
// 5. Divide & conquer (Kung-Luccio-Preparata style).
// ---------------------------------------------------------------------------

type candDC struct {
	c        *candCompact
	survivor []bool
	witness  []int
}

// solve computes the skyline of compact point range [lo, hi), which is sorted
// lexicographically by all normalized coordinates. Returned indices are into
// the compact arrays, in ascending (hence sorted) order.
//
// The split is placed at a strict increase of coordinate 0 so that EVERY left
// point has coord0 < EVERY right point. Consequently dominance only flows
// left -> right (a right point can never dominate a left one), which keeps the
// merge one-sided and avoids equal-coordinate cross-half edge cases.
func (d *candDC) solve(lo, hi int) []int {
	n := hi - lo
	if n == 0 {
		return nil
	}
	if n == 1 {
		return []int{lo}
	}
	m := d.c.m
	mid := -1
	for k := lo + 1; k < hi; k++ {
		if d.c.vals[k*m] > d.c.vals[(k-1)*m] {
			mid = k
			break
		}
	}
	if mid < 0 {
		// All points in this range share coordinate 0; dominance reduces to
		// the remaining dimensions, handled by the incremental skyline.
		return d.solveFallback(lo, hi)
	}
	left := d.solve(lo, mid)
	right := d.solve(mid, hi)
	merged := make([]int, 0, len(left)+len(right))
	merged = append(merged, left...)
	if m == 2 {
		// Kung's 2D merge: left coord0 < right coord0 for every pair, so the
		// left point with the smallest y dominates a right point iff minY <= y.
		// Because left is a 2D skyline sorted by x asc, y is strictly
		// decreasing and minY is simply the last member; scanning is equally
		// O(|left|) and also selects the earliest-input-index witness on ties.
		minY := math.Inf(1)
		minOrig := -1
		for _, p := range left {
			y := d.c.vals[p*2+1]
			if y < minY || (y == minY && (minOrig < 0 || d.c.orig[p] < minOrig)) {
				minY, minOrig = y, d.c.orig[p]
			}
		}
		for _, p := range right {
			if minY <= d.c.vals[p*2+1] {
				d.witness[d.c.orig[p]] = minOrig
				continue
			}
			merged = append(merged, p)
		}
		return merged
	}
	// General m >= 3: linear scan of the left skyline per right skyline point.
	// This is a simplified Kung-Luccio-Preparata merge: exact for any fixed m,
	// O(n log n) for m == 2, and O(n * s * m) worst case for m >= 3 where s
	// is the front size (full KLP needs dimension-specific auxiliary
	// structures for O(n log^(m-2)) n).
	for _, p := range right {
		vp := d.c.vec(p)
		bestOrig := -1
		for _, l := range left {
			if candDominatesVec(d.c.vec(l), vp) {
				o := d.c.orig[l]
				if bestOrig < 0 || o < bestOrig {
					bestOrig = o
				}
			}
		}
		if bestOrig >= 0 {
			d.witness[d.c.orig[p]] = bestOrig
			continue
		}
		merged = append(merged, p)
	}
	return merged
}

func (d *candDC) solveFallback(lo, hi int) []int {
	skyline := make([]int, 0, hi-lo)
	for p := lo; p < hi; p++ {
		vp := d.c.vec(p)
		dominating := -1
		for _, s := range skyline {
			if candDominatesVec(d.c.vec(s), vp) {
				dominating = d.c.orig[s]
				break
			}
		}
		if dominating >= 0 {
			d.witness[d.c.orig[p]] = dominating
			continue
		}
		out := skyline[:0]
		for _, s := range skyline {
			if candDominatesVec(vp, d.c.vec(s)) {
				d.witness[d.c.orig[s]] = d.c.orig[p]
				continue
			}
			out = append(out, s)
		}
		skyline = append(out, p)
	}
	return skyline
}

// paretoFilterDivideConquer computes the first Pareto front by recursive
// divide & conquer on the sorted-by-all-axes compact matrix.
//
// Equality handling: identical vectors never dominate each other (strict
// improvement required), so all duplicates of a minimal vector survive. The
// strict-coordinate-0 split ensures no equal-coordinate pair is split across
// halves, so duplicate vectors stay inside the same base/fallback group.
func paretoFilterDivideConquer(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	c := candExtractCompact(items, metrics)
	if !c.valid {
		return items, nil
	}
	if c.hasNaN() {
		return paretoFilterEarlyExit(items, metrics)
	}
	sorted := candSortedCompact(&c)
	d := candDC{
		c:        &sorted,
		survivor: candInitialSurvivor(&c),
		witness:  make([]int, len(items)),
	}
	for _, p := range d.solve(0, len(sorted.orig)) {
		d.survivor[sorted.orig[p]] = true
	}
	return candAssemble(items, d.survivor, d.witness)
}

// ---------------------------------------------------------------------------
// Self-contained deterministic data generator (cand-prefixed helpers only).
// ---------------------------------------------------------------------------

type candSpec struct {
	n         int
	m         int
	dist      string
	missing   float64
	seed      int64
	dupValues bool // quantize quality coordinates to force duplicate vectors
}

func candSeed(n, m int, dist string, missing float64) int64 {
	h := int64(20261223)
	h = h*31 + int64(n)
	h = h*31 + int64(m)
	for _, r := range dist {
		h = h*31 + int64(r)
	}
	h = h*31 + int64(math.Round(missing*1000))
	return h
}

func candClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// candBuildData constructs n evaluated items with m configured metrics from a
// deterministic seed. q is a normalized quality coordinate in [0, 1] where
// smaller is better; value = q (LowerIsBetter) or 1 - q (HigherIsBetter), so
// the normalized lower-is-better coordinate is q or q - 1 respectively (both
// monotonic in q). Direction mix is randomized per metric from the seed.
func candBuildData(spec candSpec) ([]evaluated, []ParetoMetric) {
	rng := rand.New(rand.NewSource(spec.seed))
	metrics := make([]ParetoMetric, spec.m)
	for j := range metrics {
		dir := LowerIsBetter
		if rng.Intn(2) == 1 {
			dir = HigherIsBetter
		}
		metrics[j] = ParetoMetric{Metric: fmt.Sprintf("cand.m%d", j), Direction: dir}
	}
	var pool [][]float64
	if spec.dist == "duplicate" {
		k := min(8, spec.n)
		pool = make([][]float64, max(1, k))
		for i := range pool {
			pool[i] = make([]float64, spec.m)
			for j := range pool[i] {
				pool[i][j] = rng.Float64()
			}
		}
	}
	items := make([]evaluated, spec.n)
	for i := 0; i < spec.n; i++ {
		q := make([]float64, spec.m)
		present := make([]bool, spec.m)
		t := float64(i) / float64(max(1, spec.n))
		base := rng.Float64()
		for j := 0; j < spec.m; j++ {
			var v float64
			switch spec.dist {
			case "correlated":
				v = candClamp01(base + 0.06*(rng.Float64()-0.5))
			case "anti-correlated":
				if j%2 == 0 {
					v = base
				} else {
					v = 1 - base
				}
				v = candClamp01(v + 0.02*(rng.Float64()-0.5))
			case "sorted":
				v = candClamp01(t + 0.001*float64(j))
			case "duplicate":
				v = pool[i%len(pool)][j]
			case "chain":
				v = math.Mod(t+float64(j)/float64(spec.m), 1.0)
			default:
				v = rng.Float64()
			}
			// Coarsen values to force exact vector and coordinate ties.
			if spec.dupValues {
				v = math.Round(v*4) / 4
			}
			q[j] = v
			present[j] = rng.Float64() >= spec.missing
		}
		vals := make(map[string]RankValue, spec.m)
		for j, pm := range metrics {
			value := q[j]
			if pm.Direction == HigherIsBetter {
				value = 1 - value
			}
			vals[pm.Metric] = RankValue{
				Metric:    pm.Metric,
				Direction: pm.Direction,
				Value:     value,
				Present:   present[j],
			}
		}
		items[i] = evaluated{
			cand: PathCandidate{Path: domain.PathInstance{
				ID:          domain.PathID(fmt.Sprintf("cand-path-%04d", i)),
				DisplayName: fmt.Sprintf("cand display %04d", i),
			}},
			metrics:    vals,
			confidence: 1,
		}
	}
	return items, metrics
}

// candSortedBetterFirst reorders items so that all complete items (every
// configured metric present) precede incomplete ones and are sorted
// lexicographically by normalized (lower-is-better) coordinates ascending,
// with ties broken by input order. This satisfies the precondition of
// paretoFilter2DReuseSorted for m == 2.
func candSortedBetterFirst(items []evaluated, metrics []ParetoMetric) []evaluated {
	c := candExtractCompact(items, metrics)
	complete := make([]evaluated, 0, len(c.orig))
	incomplete := make([]evaluated, 0, len(items)-len(c.orig))
	for i := range items {
		if c.complete[i] {
			complete = append(complete, items[i])
		} else {
			incomplete = append(incomplete, items[i])
		}
	}
	if len(metrics) > 0 {
		sort.SliceStable(complete, func(i, j int) bool {
			for _, pm := range metrics {
				av, bv := complete[i].metrics[pm.Metric].Value, complete[j].metrics[pm.Metric].Value
				if pm.Direction == HigherIsBetter {
					av, bv = -av, -bv
				}
				if av != bv {
					return av < bv
				}
			}
			return false
		})
	}
	return append(complete, incomplete...)
}

// candReportShape reports dataset-level metrics once per benchmark case.
func candReportShape(b *testing.B, items []evaluated, metrics []ParetoMetric) {
	kept, _, pairs, cmps := candCountWork(items, metrics)
	b.ReportMetric(float64(len(kept)), "front-size")
	b.ReportMetric(float64(len(items)), "items")
	b.ReportMetric(float64(pairs), "orig-dominates-calls/op")
	b.ReportMetric(float64(cmps), "orig-metric-cmps/op")
}

func candCountWork(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath, int, int) {
	kept, excluded := candFilterOriginal(items, metrics)
	pairs, cmps := 0, 0
	for i := range items {
		for j := range items {
			if i == j {
				continue
			}
			pairs++
			for _, pm := range metrics {
				cmps++
				av, aok := items[j].metrics[pm.Metric]
				bv, bok := items[i].metrics[pm.Metric]
				if !aok || !bok || !av.Present || !bv.Present {
					break
				}
			}
		}
	}
	return kept, excluded, pairs, cmps
}

// ---------------------------------------------------------------------------
// Differential correctness test against the frozen reference baseline.
// ---------------------------------------------------------------------------

func TestParetoCandidatesMatchReference(t *testing.T) {
	algorithms := []struct {
		name string
		fn   func([]evaluated, []ParetoMetric) ([]evaluated, []ExcludedPath)
	}{
		{"early-exit", paretoFilterEarlyExit},
		{"compact", paretoFilterCompact},
		{"soa", paretoFilterSoA},
		{"2d-sweep", paretoFilter2DSweep},
		{"2d-reuse-sorted", paretoFilter2DReuseSorted},
		{"divide-conquer", paretoFilterDivideConquer},
	}
	dists := []string{"correlated", "anti-correlated", "random", "sorted", "duplicate", "chain"}
	missingRates := []float64{0, 0.1, 0.25, 0.5}
	rng := rand.New(rand.NewSource(987654321))

	check := func(t *testing.T, name string, items []evaluated, metrics []ParetoMetric,
		gotKept []evaluated, gotExcluded []ExcludedPath,
		wantKept []evaluated, wantExcluded []ExcludedPath) {
		t.Helper()
		// Kept and excluded sets (PathIDs are unique per item) and order.
		if len(gotKept) != len(wantKept) {
			t.Fatalf("%s: kept len = %d, want %d", name, len(gotKept), len(wantKept))
		}
		for i := range wantKept {
			if gotKept[i].cand.Path.ID != wantKept[i].cand.Path.ID {
				t.Fatalf("%s: kept[%d] = %s, want %s", name, i,
					gotKept[i].cand.Path.ID, wantKept[i].cand.Path.ID)
			}
		}
		if len(gotExcluded) != len(wantExcluded) {
			t.Fatalf("%s: excluded len = %d, want %d", name, len(gotExcluded), len(wantExcluded))
		}
		byID := make(map[domain.PathID]int, len(items))
		for i := range items {
			byID[items[i].cand.Path.ID] = i
		}
		for i := range wantExcluded {
			g, w := gotExcluded[i], wantExcluded[i]
			if g.PathID != w.PathID || g.DisplayName != w.DisplayName {
				t.Fatalf("%s: excluded[%d] = (%s,%s), want (%s,%s)", name, i,
					g.PathID, g.DisplayName, w.PathID, w.DisplayName)
			}
			// Intentional explanation change: single witness vs one reason per
			// dominator. Only check prefix and that every reason is a true
			// dominator (and that no reason list is empty).
			if len(g.Reasons) == 0 {
				t.Fatalf("%s: excluded %s has no reasons", name, g.PathID)
			}
			idx, ok := byID[g.PathID]
			if !ok {
				t.Fatalf("%s: unknown excluded id %s", name, g.PathID)
			}
			for _, reason := range g.Reasons {
				if !strings.HasPrefix(reason, candReasonPrefix) {
					t.Fatalf("%s: reason %q lacks prefix %q", name, reason, candReasonPrefix)
				}
				rest := strings.TrimSuffix(strings.TrimPrefix(reason, candReasonPrefix), candReasonSuffix)
				wid, exists := byID[domain.PathID(rest)]
				if !exists || wid == idx {
					t.Fatalf("%s: witness %q is not another candidate", name, rest)
				}
				if !candDominatesOriginal(items[wid], items[idx], metrics) {
					t.Fatalf("%s: claimed witness %s does not dominate %s", name,
						items[wid].cand.Path.ID, g.PathID)
				}
			}
		}
	}

	cases := 0
	// Exhaustive n sweep for the most common 2D and 3D shapes.
	for n := 0; n <= 40; n++ {
		for _, m := range []int{2, 3} {
			for _, dist := range []string{"random", "duplicate", "chain"} {
				for _, missing := range []float64{0, 0.1, 0.5} {
					spec := candSpec{n: n, m: m, dist: dist, missing: missing,
						seed: candSeed(n, m, dist, missing), dupValues: (n+m)%3 == 0}
					items, metrics := candBuildData(spec)
					wantKept, wantExcluded := candFilterOriginal(items, metrics)
					for _, alg := range algorithms {
						gotKept, gotExcluded := alg.fn(items, metrics)
						check(t, fmt.Sprintf("%s n=%d m=%d dist=%s miss=%.2f dup=%v",
							alg.name, n, m, dist, missing, spec.dupValues),
							items, metrics, gotKept, gotExcluded, wantKept, wantExcluded)
					}
					cases++
				}
			}
		}
	}
	// Randomized sweep over m=1..5, random directions, missing rates, and dists.
	for iter := 0; iter < 600; iter++ {
		n := rng.Intn(41)
		m := 1 + rng.Intn(5)
		dist := dists[rng.Intn(len(dists))]
		missing := missingRates[rng.Intn(len(missingRates))]
		spec := candSpec{
			n: n, m: m, dist: dist, missing: missing,
			seed: rng.Int63(), dupValues: rng.Intn(2) == 0,
		}
		items, metrics := candBuildData(spec)
		wantKept, wantExcluded := candFilterOriginal(items, metrics)
		for _, alg := range algorithms {
			gotKept, gotExcluded := alg.fn(items, metrics)
			check(t, fmt.Sprintf("%s iter=%d n=%d m=%d dist=%s miss=%.2f dup=%v",
				alg.name, iter, n, m, dist, missing, spec.dupValues),
				items, metrics, gotKept, gotExcluded, wantKept, wantExcluded)
		}
		// Also exercise the reuse-sorted fast path on a pre-sorted input.
		sorted := candSortedBetterFirst(items, metrics)
		swantKept, swantExcluded := candFilterOriginal(sorted, metrics)
		gotKept, gotExcluded := paretoFilter2DReuseSorted(sorted, metrics)
		check(t, fmt.Sprintf("2d-reuse-sorted(pre-sorted) iter=%d", iter),
			sorted, metrics, gotKept, gotExcluded, swantKept, swantExcluded)
		cases++
	}
	t.Logf("verified %d differential cases x %d algorithms", cases, len(algorithms)+1)
}

// ---------------------------------------------------------------------------
// Benchmarks: all candidate implementations on identical deterministic data.
// ---------------------------------------------------------------------------

func candShort() bool {
	return testing.Short() || strings.TrimSpace(os.Getenv("PARETO_CAND_SHORT")) != ""
}

// ---------------------------------------------------------------------------
// Benchmarks
// ---------------------------------------------------------------------------

// BenchmarkParetoCandidateAlgorithms compares all candidate implementations
// on identical deterministic datasets.
func BenchmarkParetoCandidateAlgorithms(b *testing.B) {
	ns := []int{16, 64, 256, 1024}
	ms := []int{2, 3, 4, 8}
	dists := []string{"correlated", "anti-correlated", "random", "sorted", "duplicate", "chain"}
	misses := []float64{0, 0.1}
	if candShort() {
		ns = []int{16, 64}
		ms = []int{2, 4}
		dists = []string{"random", "duplicate", "chain"}
	}
	impls := []struct {
		name string
		fn   func([]evaluated, []ParetoMetric) ([]evaluated, []ExcludedPath)
	}{
		{"original", candFilterOriginal},
		{"early-exit", paretoFilterEarlyExit},
		{"compact", paretoFilterCompact},
		{"soa", paretoFilterSoA},
		{"2d-sweep", paretoFilter2DSweep},
		{"2d-reuse-sorted", paretoFilter2DReuseSorted},
		{"divide-conquer", paretoFilterDivideConquer},
	}
	for _, n := range ns {
		for _, m := range ms {
			for _, dist := range dists {
				for _, miss := range misses {
					seed := candSeed(n, m, dist, miss)
					items, metrics := candBuildData(candSpec{n: n, m: m, dist: dist, missing: miss, seed: seed})
					sorted := candSortedBetterFirst(items, metrics)
					caseName := fmt.Sprintf("n%d_m%d_%s_miss%03d", n, m, dist, int(math.Round(miss*100)))
					for _, impl := range impls {
						b.Run(caseName+"/"+impl.name, func(b *testing.B) {
							data := items
							if impl.name == "2d-reuse-sorted" {
								data = sorted
							}
							candReportShape(b, data, metrics)
							b.ResetTimer()
							for i := 0; i < b.N; i++ {
								_, _ = impl.fn(data, metrics)
							}
						})
					}
				}
			}
		}
	}
}

// BenchmarkParetoAoSvsSoA compares the production-style AoS compact matrix
// with the dimension-wise SoA prototype on identical deterministic data,
// including the SoA transpose cost inside each measured call.
func BenchmarkParetoAoSvsSoA(b *testing.B) {
	ns := []int{256, 1024}
	ms := []int{4, 8}
	dists := []string{"random", "correlated", "anti-correlated"}
	impls := []struct {
		name string
		fn   func([]evaluated, []ParetoMetric) ([]evaluated, []ExcludedPath)
	}{
		{"aos-compact", paretoFilterCompact},
		{"soa", paretoFilterSoA},
	}
	for _, n := range ns {
		for _, m := range ms {
			for _, dist := range dists {
				seed := candSeed(n, m, dist, 0)
				items, metrics := candBuildData(candSpec{n: n, m: m, dist: dist, missing: 0, seed: seed})
				name := fmt.Sprintf("n%d_m%d_%s", n, m, dist)
				for _, impl := range impls {
					b.Run(name+"/"+impl.name, func(b *testing.B) {
						b.ResetTimer()
						for i := 0; i < b.N; i++ {
							_, _ = impl.fn(items, metrics)
						}
					})
				}
			}
		}
	}
}
