package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"
)

const (
	// pipeWireSettle gathers the burst PipeWire sends for one change, so a link
	// is never judged before the node it joins has arrived.
	pipeWireSettle = 100 * time.Millisecond
	// pipeWireRetryMax caps the wait between launches of a monitor that fails.
	pipeWireRetryMax = 10 * time.Second
)

// watchPipeWire keeps one `pw-dump --monitor` running until ctx ends and hands
// each batch of changed objects to batch. The first batch of every launch
// (first is true) is the complete graph. down is called when a launch fails
// before delivering one, or its stream stops making sense.
//
// PipeWire reports removals as an object with a null info and no type.
func watchPipeWire(ctx context.Context, bin string, retry time.Duration, batch func(objects []pipeWireObject, first bool), down func()) {
	wait := retry
	for ctx.Err() == nil {
		delivered, err := streamPipeWire(ctx, bin, batch)
		if ctx.Err() != nil {
			return
		}
		if delivered && errors.Is(err, io.EOF) {
			wait = retry
		} else {
			down()
			if !delivered {
				wait = min(wait*2, pipeWireRetryMax)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func streamPipeWire(parent context.Context, bin string, batch func([]pipeWireObject, bool)) (delivered bool, err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--monitor", "--no-colors")
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, fmt.Errorf("services: pw-dump monitor: stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("services: pw-dump monitor: start: %w", err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	// The graph has to arrive promptly; after that silence is normal.
	first := time.AfterFunc(execTimeout, cancel)
	defer first.Stop()
	limited := &io.LimitedReader{R: stdout}
	decoder := json.NewDecoder(limited)
	for {
		limited.N = maxPipeWireBatchBytes
		var objects []pipeWireObject
		if err := decoder.Decode(&objects); err != nil {
			if limited.N <= 0 {
				err = fmt.Errorf("services: pw-dump monitor exceeds %d bytes", maxPipeWireBatchBytes)
			}
			return delivered, err
		}
		if objects == nil {
			return delivered, fmt.Errorf("services: pw-dump monitor: expected an object array")
		}
		first.Stop()
		batch(objects, !delivered)
		delivered = true
	}
}
