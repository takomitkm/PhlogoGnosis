package scoring

import "math"

// ScoreStatus is a status marker for an explanatory long-term score snapshot.
// This is an independent minimal type introduced during reconstruction; it does not
// implement the excluded EWMA algorithm.
type ScoreStatus string

const (
	ScoreStatusOK               ScoreStatus = "ok"
	ScoreStatusInsufficientData ScoreStatus = "insufficient_data"
)

// ScoreVersion identifies this reconstruction's explanatory score result shape.
const ScoreVersion = "reconstructed-explanatory-v1"

// ScoreComponents is intentionally empty. Long-term scoring is not implemented in
// this snapshot; selection only needs a place to carry an optional score value.
type ScoreComponents struct{}

// ScoreResult carries an optional explanatory score supplied by a host. It is not
// computed by this package.
type ScoreResult struct {
	Score      float64
	Status     ScoreStatus
	Version    string
	Components ScoreComponents
}

// Clamp01 clamps finite values to [0,1]. NaN remains NaN.
func Clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return v
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
