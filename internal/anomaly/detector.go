// Package anomaly finds changes of hive weight that are unusual for that hive.
//
// The method and its evaluation are described in web-app/docs/timeseries-anomaly-detection.md.
package anomaly

import (
	"math"
	"slices"
	"time"
)

// DetectorName is stored with every anomaly. Change it together with the algorithm,
// so results of different versions are not mixed.
const DetectorName = "robust-v1"

type Kind string

const (
	KindSuddenLoss  Kind = "SUDDEN_LOSS"
	KindGradualLoss Kind = "GRADUAL_LOSS"
	KindGain        Kind = "GAIN"
	// KindTemporary means that the weight came back, for example after an inspection or a storm.
	KindTemporary Kind = "TEMPORARY"
)

const (
	// Threshold is the score at which a shift becomes an anomaly. It was chosen on the dataset in testdata.
	Threshold = 8.0
	// MergeGap joins hits that are close in time into one anomaly.
	MergeGap = 12 * time.Hour
	// History is needed before a moment to score it reliably.
	History = (baselineDays*24 + 16) * time.Hour

	baselineDays    = 14
	minBaselineDays = 7
	maxGapHours     = 3
	baseReadings    = 4
	madToSigma      = 1.4826
	// Swarms and thefts lose most of the weight within 2 hours, robbing takes longer
	suddenShare = 0.6
	// A smaller part of the largest shift remaining at the end means that the weight came back
	remainingShare = 0.5
)

// Shifts are measured over two distances: the short one sees sudden changes, the long one gradual ones.
// noiseKg keeps very stable hives from reporting negligible changes.
var windows = []struct {
	hours   int
	noiseKg float64
}{{2, 0.15}, {8, 0.35}}

type Anomaly struct {
	Kind      Kind
	StartedAt time.Time
	EndedAt   time.Time
	Score     float64
	ChangeKg  float64
}

// DetectWeight expects consecutive hourly weights, the first one measured at start. NaN means no reading.
// Every hour is judged only by the hours before it.
func DetectWeight(start time.Time, hourly []float64) []Anomaly {
	weights := fillGaps(hourly)
	shifts := make([][]float64, len(windows))
	bases := make([][]float64, len(windows))
	for i, window := range windows {
		shifts[i], bases[i] = persistentShifts(weights, window.hours)
	}

	type hits struct {
		first, last       int
		base, score, peak float64
	}
	var groups []hits
	for t := range weights {
		score, base, shift := 0.0, math.NaN(), 0.0
		for i, window := range windows {
			if s := deviation(shifts[i], t, window.noiseKg); s > score {
				score, base, shift = s, bases[i][t], math.Abs(shifts[i][t])
			}
		}
		if score < Threshold {
			continue
		}
		if n := len(groups); n > 0 && time.Duration(t-groups[n-1].last)*time.Hour <= MergeGap {
			groups[n-1].last = t
			groups[n-1].score = max(groups[n-1].score, score)
			groups[n-1].peak = max(groups[n-1].peak, shift)
			continue
		}
		groups = append(groups, hits{first: t, last: t, base: base, score: score, peak: shift})
	}

	anomalies := make([]Anomaly, 0, len(groups))
	for _, g := range groups {
		change := median(weights[g.last-1:g.last+1]) - g.base
		anomalies = append(anomalies, Anomaly{
			Kind:      classify(weights, g.first, g.last, change, g.peak),
			StartedAt: start.Add(time.Duration(g.first) * time.Hour),
			EndedAt:   start.Add(time.Duration(g.last) * time.Hour),
			Score:     g.score,
			ChangeKg:  change,
		})
	}
	return anomalies
}

func classify(weights []float64, first, last int, change, peak float64) Kind {
	if math.Abs(change) < remainingShare*peak {
		return KindTemporary
	}
	if change >= 0 {
		return KindGain
	}
	drop := 0.0
	for t := max(2, first-windows[len(windows)-1].hours); t <= last; t++ {
		if d := weights[t-2] - weights[t]; d > drop { // false for NaN
			drop = d
		}
	}
	if drop >= suddenShare*-change {
		return KindSuddenLoss
	}
	return KindGradualLoss
}

// fillGaps repeats the last reading over short gaps.
func fillGaps(hourly []float64) []float64 {
	filled := slices.Clone(hourly)
	missing := 0
	for i := 1; i < len(filled); i++ {
		if !math.IsNaN(hourly[i]) {
			missing = 0
			continue
		}
		missing++
		if missing <= maxGapHours {
			filled[i] = filled[i-1]
		}
	}
	return filled
}

// persistentShifts returns for every hour how far the weight moved from its level `distance` hours earlier.
// Both the current and the previous hour must have moved, which filters out wind and hive lifting.
func persistentShifts(weights []float64, distance int) (shifts, bases []float64) {
	shifts = make([]float64, len(weights))
	bases = make([]float64, len(weights))
	for t := range weights {
		shifts[t], bases[t] = math.NaN(), math.NaN()
		end := t - distance + 1
		if end < 2 {
			continue
		}
		before := present(weights[max(0, end-baseReadings):end])
		if len(before) < 2 {
			continue
		}
		base := median(before)
		now, previous := weights[t]-base, weights[t-1]-base
		if math.IsNaN(now) || math.IsNaN(previous) {
			continue
		}
		bases[t] = base
		shifts[t] = 0
		if now*previous > 0 {
			shifts[t] = math.Copysign(math.Min(math.Abs(now), math.Abs(previous)), now)
		}
	}
	return shifts, bases
}

// deviation compares a shift with the shifts at the same hour of the previous days,
// as foragers leave every morning and nectar is dried every night.
func deviation(shifts []float64, t int, noise float64) float64 {
	if math.IsNaN(shifts[t]) {
		return 0
	}
	usual := make([]float64, 0, baselineDays)
	for day := 1; day <= baselineDays && t-24*day >= 0; day++ {
		if s := shifts[t-24*day]; !math.IsNaN(s) {
			usual = append(usual, s)
		}
	}
	if len(usual) < minBaselineDays {
		return 0
	}
	center := median(usual)
	for i := range usual {
		usual[i] = math.Abs(usual[i] - center)
	}
	return math.Abs(shifts[t]-center) / math.Max(median(usual)*madToSigma, noise)
}

func present(values []float64) []float64 {
	result := make([]float64, 0, len(values))
	for _, v := range values {
		if !math.IsNaN(v) {
			result = append(result, v)
		}
	}
	return result
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}
