package store

import (
	"context"
	"testing"
	"time"
)

// hour is a fixed point to build sample times from, so the tests describe offsets
// rather than absolute timestamps.
var metricHour = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func sampleAt(offset time.Duration, route, instance string, connections, online int64) MetricSample {
	return MetricSample{
		At:          metricHour.Add(offset),
		Route:       route,
		Instance:    instance,
		Connections: connections,
		Online:      int(online),
		Players:     int(online),
		BytesUp:     connections * 100,
		BytesDown:   connections * 200,
		Pings:       connections,
		Errors:      connections,
	}
}

func TestMetricSamplesRoundTrip(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	want := []MetricSample{
		sampleAt(0, "one", "a", 3, 2),
		sampleAt(10*time.Second, "one", "a", 4, 5),
		sampleAt(0, "two", "b", 7, 1),
	}
	if err := WriteMetricSamples(ctx, s, want); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}

	got, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{
		Since: metricHour.Add(-time.Minute),
		Until: metricHour.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d samples, want %d", len(got), len(want))
	}
	// Oldest first, and the two routes do not bleed into one another.
	if !got[0].At.Equal(metricHour) {
		t.Errorf("first sample at %v, want %v", got[0].At, metricHour)
	}
	byKey := map[string]MetricSample{}
	for _, sample := range got {
		byKey[sample.Route] = sample
	}
	if byKey["two"].Connections != 7 {
		t.Errorf("route two: Connections = %d, want 7", byKey["two"].Connections)
	}
	if byKey["one"].Online != 5 {
		t.Errorf("route one: Online = %d, want the later sample's 5", byKey["one"].Online)
	}
}

func TestWritingTheSameIntervalTwiceReplacesIt(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	first := sampleAt(0, "one", "a", 3, 2)
	if err := WriteMetricSamples(ctx, s, []MetricSample{first}); err != nil {
		t.Fatalf("first write: %v", err)
	}

	// A retry, or a corrected interval, must not double the numbers.
	corrected := sampleAt(0, "one", "a", 9, 4)
	if err := WriteMetricSamples(ctx, s, []MetricSample{corrected}); err != nil {
		t.Fatalf("second write: %v", err)
	}

	got, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1", len(got))
	}
	if got[0].Connections != 9 {
		t.Errorf("Connections = %d, want the corrected 9", got[0].Connections)
	}
}

func TestQueryNarrowsByRouteAndWindow(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	rows := []MetricSample{
		sampleAt(0, "one", "a", 1, 1),
		sampleAt(0, "two", "a", 1, 1),
		sampleAt(time.Hour, "one", "a", 1, 1),
	}
	if err := WriteMetricSamples(ctx, s, rows); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}

	byRoute, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{Route: "one"})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(byRoute) != 2 {
		t.Errorf("got %d rows for route one, want 2", len(byRoute))
	}

	byWindow, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{
		Since: metricHour.Add(-time.Minute),
		Until: metricHour.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(byWindow) != 2 {
		t.Errorf("got %d rows in the first hour, want 2", len(byWindow))
	}
}

func TestRollupFoldsIntoHoursAndRemovesTheRawRows(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// Three raw samples inside one hour, plus one in the next hour.
	rows := []MetricSample{
		sampleAt(0, "one", "a", 3, 2),
		sampleAt(10*time.Second, "one", "a", 4, 7),
		sampleAt(20*time.Second, "one", "a", 5, 3),
		sampleAt(time.Hour, "one", "a", 1, 9),
	}
	for i := range rows {
		// Give each row distinct byte counts so the sum is checkable.
		rows[i].BytesUp = 100
		rows[i].BytesDown = 200
	}
	if err := WriteMetricSamples(ctx, s, rows); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}

	// Fold everything before the second hour.
	consumed, err := RollupMetricSamples(ctx, s, metricHour.Add(time.Hour))
	if err != nil {
		t.Fatalf("RollupMetricSamples: %v", err)
	}
	if consumed != 3 {
		t.Errorf("consumed %d raw rows, want 3", consumed)
	}

	// The raw table keeps only what was not folded.
	raw, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(raw) != 1 {
		t.Fatalf("got %d raw rows, want the 1 unfurled one", len(raw))
	}

	hourly, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{Hourly: true})
	if err != nil {
		t.Fatalf("QueryMetricSamples hourly: %v", err)
	}
	if len(hourly) != 1 {
		t.Fatalf("got %d hourly rows, want 1", len(hourly))
	}
	got := hourly[0]
	if !got.At.Equal(metricHour) {
		t.Errorf("hourly row is at %v, want the start of the hour %v", got.At, metricHour)
	}
	// Sums add up across the hour...
	if got.Connections != 12 {
		t.Errorf("Connections = %d, want 3+4+5 = 12", got.Connections)
	}
	if got.BytesUp != 300 || got.BytesDown != 600 {
		t.Errorf("bytes = %d/%d, want 300/600", got.BytesUp, got.BytesDown)
	}
	// ...but a concurrent count is a peak, not a total. Summing these would report
	// twelve players online at once when at most seven ever were.
	if got.Online != 7 {
		t.Errorf("Online = %d, want the peak 7 rather than the sum", got.Online)
	}
}

func TestRollupIsSafeToRunAgain(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	rows := []MetricSample{
		sampleAt(0, "one", "a", 3, 2),
		sampleAt(10*time.Second, "one", "a", 4, 7),
	}
	if err := WriteMetricSamples(ctx, s, rows); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}

	cutoff := metricHour.Add(time.Hour)
	if _, err := RollupMetricSamples(ctx, s, cutoff); err != nil {
		t.Fatalf("first rollup: %v", err)
	}
	// Running again must not double anything: there is nothing left to fold.
	consumed, err := RollupMetricSamples(ctx, s, cutoff)
	if err != nil {
		t.Fatalf("second rollup: %v", err)
	}
	if consumed != 0 {
		t.Errorf("second rollup consumed %d rows, want 0", consumed)
	}

	hourly, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{Hourly: true})
	if err != nil {
		t.Fatalf("QueryMetricSamples hourly: %v", err)
	}
	if len(hourly) != 1 || hourly[0].Connections != 7 {
		t.Errorf("hourly = %+v, want one row with 7 connections", hourly)
	}
}

func TestRollupLeavesTheCurrentHourAlone(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// A cutoff inside the hour: the partial hour must not be folded, because more
	// samples for it are still being written.
	rows := []MetricSample{
		sampleAt(0, "one", "a", 3, 2),
		sampleAt(30*time.Minute, "one", "a", 4, 7),
	}
	if err := WriteMetricSamples(ctx, s, rows); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}

	consumed, err := RollupMetricSamples(ctx, s, metricHour.Add(45*time.Minute))
	if err != nil {
		t.Fatalf("RollupMetricSamples: %v", err)
	}
	if consumed != 0 {
		t.Errorf("consumed %d rows from a partial hour, want 0", consumed)
	}

	raw, err := QueryMetricSamples(ctx, s.DB(), MetricQuery{})
	if err != nil {
		t.Fatalf("QueryMetricSamples: %v", err)
	}
	if len(raw) != 2 {
		t.Errorf("got %d raw rows, want both kept", len(raw))
	}
}

func TestPruneRemovesOldRowsFromBothTables(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	rows := []MetricSample{
		sampleAt(0, "one", "a", 1, 1),
		sampleAt(time.Hour, "one", "a", 1, 1),
	}
	if err := WriteMetricSamples(ctx, s, rows); err != nil {
		t.Fatalf("WriteMetricSamples: %v", err)
	}
	// Fold the first hour so there is something in the hourly table to prune.
	if _, err := RollupMetricSamples(ctx, s, metricHour.Add(time.Hour)); err != nil {
		t.Fatalf("RollupMetricSamples: %v", err)
	}

	raw, hourly, err := DeleteMetricSamplesBefore(ctx, s, metricHour.Add(-time.Hour), metricHour.Add(time.Hour))
	if err != nil {
		t.Fatalf("DeleteMetricSamplesBefore: %v", err)
	}
	if raw != 0 {
		t.Errorf("pruned %d raw rows that were still inside the window", raw)
	}
	if hourly != 1 {
		t.Errorf("pruned %d hourly rows, want 1", hourly)
	}
}
