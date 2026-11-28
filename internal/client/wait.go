package client

import (
	"context"
	"time"
)

// NotFoundWaits are the pauses between reads of an object a data source does
// not find yet: about 30 seconds in all. A data source often reads an object
// created earlier in the same apply, through another session that may use
// another domain controller, which can lag: a role group was still not found
// after 15 s on a lab, so the same 30 s as Wait-BridgeConsistent.
var NotFoundWaits = []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second, 8 * time.Second, 10 * time.Second}

// WaitUntilFound calls found, then again after each pause of NotFoundWaits,
// until it returns true. found returns true to stop: the object was read, or
// the read failed with an error to report. WaitUntilFound returns false when
// every pause is spent or ctx ends first.
//
// Only data sources wait: a resource refresh must see a deleted object at once,
// so that Terraform plans to create it again.
func WaitUntilFound(ctx context.Context, found func() bool) bool {
	if found() {
		return true
	}
	for _, wait := range NotFoundWaits {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		if found() {
			return true
		}
	}
	return false
}
