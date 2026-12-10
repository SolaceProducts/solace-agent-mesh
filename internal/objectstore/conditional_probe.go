// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
)

const (
	conditionalWriteProbePrefix  = artifact.ReservedKeyPrefix + "/volumes/probe/conditional-write-"
	conditionalWriteProbeWriters = 4
)

var ErrConditionalWriteUnsupported = errors.New("object store overwrote an existing object on a write that asked to create it only if absent")

func (r *Store) ProbeConditionalWrite(ctx context.Context) error {
	if err := r.probeSequentialWrites(ctx); err != nil {
		return err
	}
	return r.probeConcurrentWrites(ctx)
}

func (r *Store) probeSequentialWrites(ctx context.Context) (err error) {
	key := conditionalWriteProbePrefix + rand.Text()
	if firstErr := r.PutIfAbsent(ctx, key, strings.NewReader("first")); firstErr != nil {
		return fmt.Errorf("conditional-write probe: first write: %w", firstErr)
	}
	defer r.removeProbeKey(ctx, key, &err)
	secondErr := r.PutIfAbsent(ctx, key, strings.NewReader("second"))
	switch {
	case IsAlreadyExists(secondErr):
		return nil
	case secondErr == nil:
		return fmt.Errorf("conditional-write probe: %w", ErrConditionalWriteUnsupported)
	default:
		return fmt.Errorf("conditional-write probe: second write: %w", secondErr)
	}
}

func (r *Store) probeConcurrentWrites(ctx context.Context) (err error) {
	key := conditionalWriteProbePrefix + rand.Text()
	results := make([]error, conditionalWriteProbeWriters)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			<-start
			results[i] = r.PutIfAbsent(ctx, key, strings.NewReader("writer "+strconv.Itoa(i)))
		})
	}
	close(start)
	wg.Wait()
	winners := 0
	var failures []error
	for _, writeErr := range results {
		switch {
		case writeErr == nil:
			winners++
		case IsAlreadyExists(writeErr), isConcurrentWriteConflict(writeErr):
		default:
			failures = append(failures, writeErr)
		}
	}
	if winners > 0 {
		defer r.removeProbeKey(ctx, key, &err)
	}
	switch {
	case winners > 1:
		return fmt.Errorf("conditional-write probe: %d of %d concurrent writers created the same object: %w", winners, conditionalWriteProbeWriters, ErrConditionalWriteUnsupported)
	case len(failures) > 0:
		return fmt.Errorf("conditional-write probe: concurrent write: %w", errors.Join(failures...))
	case winners == 0:
		return errors.New("conditional-write probe: every concurrent writer was refused, so none created the object")
	default:
		return nil
	}
}

func (r *Store) removeProbeKey(ctx context.Context, key string, err *error) {
	if deleteErr := r.Delete(ctx, key); deleteErr != nil {
		*err = errors.Join(*err, fmt.Errorf("conditional-write probe: remove %q: %w", key, deleteErr))
	}
}

func isConcurrentWriteConflict(err error) bool {
	respErr, ok := errors.AsType[*awshttp.ResponseError](err)
	return ok && respErr.HTTPStatusCode() == http.StatusConflict
}
