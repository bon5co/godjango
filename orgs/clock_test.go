package orgs

import "time"

// nowForTest is a fixed creation time for tests that build organizations
// directly.
func nowForTest() time.Time { return time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC) }
