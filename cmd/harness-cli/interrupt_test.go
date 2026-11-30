//go:build !js

package main

import (
	"context"
	"sync"
	"testing"
)

func TestInterruptCleanupMayRunFromErrorAndDefer(t *testing.T) {
	ctx, stop := interruptContext("test", context.Background())
	defer stop()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(stop)
	}
	wg.Wait()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("cleanup did not cancel the operation")
	}
}
