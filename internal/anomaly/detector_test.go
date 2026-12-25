package anomaly

import (
	"encoding/csv"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

type loggedEvent struct {
	time time.Time
	kind string
}

// The detector needs two weeks to learn what is normal
var evaluationStart = time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func parseTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func loadDataset(t *testing.T) (start time.Time, weights map[string][]float64, events map[string][]loggedEvent) {
	t.Helper()
	rows := readCSV(t, "testdata/weights.csv")
	start = parseTime(t, rows[1][0])
	weights = map[string][]float64{}
	for column, hive := range rows[0][1:] {
		for _, row := range rows[1:] {
			value := math.NaN()
			if cell := row[column+1]; cell != "" {
				parsed, err := strconv.ParseFloat(cell, 64)
				if err != nil {
					t.Fatal(err)
				}
				value = parsed
			}
			weights[hive] = append(weights[hive], value)
		}
	}
	events = map[string][]loggedEvent{}
	for _, row := range readCSV(t, "testdata/events.csv")[1:] {
		events[row[0]] = append(events[row[0]], loggedEvent{parseTime(t, row[1]), row[2]})
	}
	return start, weights, events
}

func isLogged(anomaly Anomaly, events []loggedEvent) bool {
	return slices.ContainsFunc(events, func(e loggedEvent) bool {
		return anomaly.StartedAt.Sub(e.time).Abs() <= 12*time.Hour
	})
}

func TestRealHivesMatchBeekeeperLog(t *testing.T) {
	start, weights, events := loadDataset(t)

	logged, unexplained := 0, 0
	for hive, series := range weights {
		for _, a := range DetectWeight(start, series) {
			if a.StartedAt.Before(evaluationStart) {
				continue
			}
			t.Logf("%s %s %s %+.1f kg, score %.0f, logged %v", hive, a.StartedAt.Format("01-02 15h"), a.Kind, a.ChangeKg, a.Score, isLogged(a, events[hive]))
			switch {
			case isLogged(a, events[hive]):
				logged++
			case a.Kind == KindSuddenLoss || a.Kind == KindGradualLoss:
				t.Errorf("hive %s: false loss of %.1f kg at %s", hive, a.ChangeKg, a.StartedAt)
			default:
				unexplained++
			}
		}
	}
	if logged < 29 {
		t.Errorf("expected at least 29 anomalies confirmed by the log, got %d", logged)
	}
	if unexplained > 5 {
		t.Errorf("expected at most 5 unexplained anomalies, got %d", unexplained)
	}
}

func TestHarvestIsReportedOnceWithItsWeight(t *testing.T) {
	start, weights, _ := loadDataset(t)
	harvest := time.Date(2024, 6, 30, 15, 0, 0, 0, time.UTC)

	var found []Anomaly
	for _, a := range DetectWeight(start, weights["224"]) {
		if a.StartedAt.Sub(harvest).Abs() < 48*time.Hour {
			found = append(found, a)
		}
	}
	if len(found) != 1 || found[0].Kind != KindSuddenLoss {
		t.Fatalf("expected one sudden loss, got %+v", found)
	}
	if found[0].ChangeKg > -20 || found[0].ChangeKg < -32 { // the beekeeper wrote down 28.8 kg
		t.Errorf("unexpected change %.1f kg", found[0].ChangeKg)
	}
}

// The dataset has no swarms and robbing, so they are simulated on top of the real readings.
func TestSimulatedLosses(t *testing.T) {
	start, weights, events := loadDataset(t)

	testCases := []struct {
		name      string
		kind      Kind
		lossKg    float64
		hours     int
		minRecall float64
	}{
		{"swarm", KindSuddenLoss, 2, 1, 0.9},
		{"robbing", KindGradualLoss, 4, 8, 0.8},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			total, found, classified := 0, 0, 0
			for hive, series := range weights {
				for day := 20; day < 115; day += 5 {
					hour := day*24 + 12
					at := start.Add(time.Duration(hour) * time.Hour)
					nearEvent := slices.ContainsFunc(events[hive], func(e loggedEvent) bool { return e.time.Sub(at).Abs() < 72*time.Hour })
					if nearEvent || slices.ContainsFunc(series[hour-6:hour+12], math.IsNaN) {
						continue
					}
					simulated := slices.Clone(series)
					for i := hour; i < len(simulated); i++ {
						simulated[i] -= tc.lossKg * math.Min(1, float64(i-hour+1)/float64(tc.hours))
					}
					total++
					for _, a := range DetectWeight(start, simulated) {
						if delay := a.StartedAt.Sub(at); a.ChangeKg < 0 && delay >= 0 && delay <= 12*time.Hour {
							found++
							if a.Kind == tc.kind {
								classified++
							}
							break
						}
					}
				}
			}
			t.Logf("found %d of %d, right kind %d", found, total, classified)
			if total < 50 {
				t.Fatalf("too few simulations: %d", total)
			}
			if recall := float64(found) / float64(total); recall < tc.minRecall {
				t.Errorf("found %.0f%%, expected at least %.0f%%", recall*100, tc.minRecall*100)
			}
			if share := float64(classified) / float64(max(found, 1)); share < 0.8 {
				t.Errorf("only %.0f%% of found losses have kind %s", share*100, tc.kind)
			}
		})
	}
}

func TestIgnoresNoiseAndMissingData(t *testing.T) {
	steady := func() []float64 {
		series := make([]float64, 30*24)
		for i := range series {
			series[i] = 40 + 0.5*math.Sin(float64(i%24)/24*2*math.Pi)
		}
		return series
	}
	start := evaluationStart

	testCases := map[string]func([]float64) []float64{
		"daily rhythm":       func(s []float64) []float64 { return s },
		"empty":              func([]float64) []float64 { return nil },
		"one reading":        func(s []float64) []float64 { return s[:1] },
		"single wrong value": func(s []float64) []float64 { s[500] = 10; return s },
		"long gap": func(s []float64) []float64 {
			for i := 400; i < 450; i++ {
				s[i] = math.NaN()
			}
			return s
		},
		"not enough history": func(s []float64) []float64 {
			s = s[:5*24]
			for i := 100; i < len(s); i++ {
				s[i] -= 5
			}
			return s
		},
		"no readings at all": func(s []float64) []float64 {
			for i := range s {
				s[i] = math.NaN()
			}
			return s
		},
	}
	for name, change := range testCases {
		t.Run(name, func(t *testing.T) {
			if found := DetectWeight(start, change(steady())); len(found) != 0 {
				t.Errorf("expected no anomalies, got %+v", found)
			}
		})
	}
}
