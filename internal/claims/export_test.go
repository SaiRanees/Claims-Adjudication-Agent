package claims

import (
	"time"

	"github.com/google/uuid"
)

// SetNow sets the store's clock, for tests of a lease running out.
func SetNow(s *Store, now func() time.Time) { s.now = now }

// YearLockKey is the policy year's advisory-lock key, for a test that holds the lock itself.
func YearLockKey(periodID uuid.UUID) (int32, int32) { return yearLockKey(periodID) }
