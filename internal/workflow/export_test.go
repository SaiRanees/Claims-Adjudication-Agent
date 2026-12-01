package workflow

import "time"

// SetHeartbeatForTest shortens how often a model step heartbeats and how long Temporal waits
// for one, and returns what restores them. The test environment measures a heartbeat timeout
// in wall time, so a test can't skip the production two minutes; it shortens them instead.
func SetHeartbeatForTest(every, timeout time.Duration) (restore func()) {
	oldEvery, oldTimeout := modelHeartbeatEvery, modelHeartbeatTimeout
	modelHeartbeatEvery, modelHeartbeatTimeout = every, timeout
	return func() { modelHeartbeatEvery, modelHeartbeatTimeout = oldEvery, oldTimeout }
}
