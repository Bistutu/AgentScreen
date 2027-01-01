//go:build !race

package evidence

import "time"

const journal1000Budget = 500 * time.Millisecond
