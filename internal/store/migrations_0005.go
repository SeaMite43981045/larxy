package store

// migration0005MetricSamples adds the metric history.
//
// Two tables rather than one, because they answer different questions. The raw table
// is what a chart of the last few hours is drawn from; the hourly table is what
// makes a month-long chart possible without keeping a month of ten-second rows.
var migration0005MetricSamples = migration{
	name: "0005_metric_samples",
	stmts: []string{
		// The primary key is what makes a repeated write idempotent, and what lets the
		// roll-up use an upsert instead of checking first.
		`CREATE TABLE metric_samples (
			at          INTEGER NOT NULL,
			route       TEXT    NOT NULL,
			instance    TEXT    NOT NULL,
			connections INTEGER NOT NULL DEFAULT 0,
			online      INTEGER NOT NULL DEFAULT 0,
			players     INTEGER NOT NULL DEFAULT 0,
			bytes_up    INTEGER NOT NULL DEFAULT 0,
			bytes_down  INTEGER NOT NULL DEFAULT 0,
			pings       INTEGER NOT NULL DEFAULT 0,
			errors      INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (at, route, instance)
		) WITHOUT ROWID`,
		// Every read is bounded by time, and the primary key leads with the route, so
		// it cannot serve a range scan on its own.
		`CREATE INDEX idx_metric_samples_at ON metric_samples(at)`,

		`CREATE TABLE metric_hours (
			at          INTEGER NOT NULL,
			route       TEXT    NOT NULL,
			instance    TEXT    NOT NULL,
			connections INTEGER NOT NULL DEFAULT 0,
			online      INTEGER NOT NULL DEFAULT 0,
			players     INTEGER NOT NULL DEFAULT 0,
			bytes_up    INTEGER NOT NULL DEFAULT 0,
			bytes_down  INTEGER NOT NULL DEFAULT 0,
			pings       INTEGER NOT NULL DEFAULT 0,
			errors      INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (at, route, instance)
		) WITHOUT ROWID`,
		`CREATE INDEX idx_metric_hours_at ON metric_hours(at)`,
	},
}
