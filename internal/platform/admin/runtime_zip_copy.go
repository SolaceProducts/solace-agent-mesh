// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const (
	runtimeZipCopyInterval  = 2 * time.Second
	runtimeZipCopyOverdue   = 10 * time.Minute
	runtimeZipCopyRounds    = 5
	runtimeZipHashMetadata  = "samcontenthash"
	runtimeZipStagingFolder = "str-runtime/staging/"
	runtimeZipReplacedMsg   = "the zip in the object store was replaced by another upload; upload it again"
	runtimeZipCopyLimit     = time.Minute
	runtimeZipCopyErrMax    = 200
)

var errRuntimeZipChangedWhileCopying = errors.New("a newer upload was saved while copying; the copy job tries again")

type runtimeZipRows interface {
	RuntimeZipState(ctx context.Context, name string) (*store.RuntimeZipState, error)
	RecordBucketHash(ctx context.Context, name, contentHash string) (bool, error)
	NamesWithCopyPending(ctx context.Context) ([]string, error)
	FailLoadByName(ctx context.Context, name string, version store.BundleVersion, reason string) (bool, error)
}

type runtimeZipBundle struct {
	folder  string
	store   ResourceStore
	rows    runtimeZipRows
	liveKey func(name string) string
}

type runtimeZipCopier struct {
	namespace    string
	toolsets     runtimeZipBundle
	skills       runtimeZipBundle
	publishState func(ctx context.Context)
	copyLimit    time.Duration

	lastErrMu sync.Mutex
	lastErr   map[string]runtimeZipCopyError
}

type runtimeZipCopyError struct {
	contentHash string
	message     string
}

func (c *runtimeZipCopier) noteCopyError(b *runtimeZipBundle, name, contentHash string, err error) {
	c.lastErrMu.Lock()
	defer c.lastErrMu.Unlock()
	if c.lastErr == nil {
		c.lastErr = map[string]runtimeZipCopyError{}
	}
	c.lastErr[b.folder+"/"+name] = runtimeZipCopyError{contentHash: contentHash, message: sanitizedCopyError(err)}
}

func (c *runtimeZipCopier) forgetCopyError(b *runtimeZipBundle, name string) {
	c.lastErrMu.Lock()
	defer c.lastErrMu.Unlock()
	delete(c.lastErr, b.folder+"/"+name)
}

func (c *runtimeZipCopier) LastToolsetCopyError(ctx context.Context, name, contentHash string) string {
	if c == nil {
		return ""
	}
	return c.lastCopyError(ctx, &c.toolsets, name, contentHash)
}

func (c *runtimeZipCopier) LastSkillCopyError(ctx context.Context, name, contentHash string) string {
	if c == nil {
		return ""
	}
	return c.lastCopyError(ctx, &c.skills, name, contentHash)
}

func (c *runtimeZipCopier) lastCopyError(ctx context.Context, b *runtimeZipBundle, name, contentHash string) string {
	c.lastErrMu.Lock()
	e, ok := c.lastErr[b.folder+"/"+name]
	c.lastErrMu.Unlock()
	if !ok || e.contentHash != contentHash || b.rows == nil {
		return ""
	}
	state, err := b.rows.RuntimeZipState(ctx, name)
	if err != nil || state == nil || derefStr(state.ContentHash) != contentHash || !store.CopyPending(state.ContentHash, state.BucketHash) {
		return ""
	}
	return e.message
}

func copyFailureReason(copyErr string) string {
	return "the uploaded zip could not be copied into place: " + copyErr + ". Check the object store, then upload again."
}

var urlInError = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"']+`)

func sanitizedCopyError(err error) string {
	msg := urlInError.ReplaceAllString(err.Error(), "<address>")
	if len(msg) > runtimeZipCopyErrMax {
		msg = msg[:runtimeZipCopyErrMax]
	}
	return msg
}

func newRuntimeZipCopier(namespace string, toolsetZips, skillZips ResourceStore, toolsets *store.ToolPackageRepo, skills *store.SkillRepo) *runtimeZipCopier {
	return &runtimeZipCopier{
		namespace: namespace,
		copyLimit: runtimeZipCopyLimit,
		toolsets: runtimeZipBundle{folder: "toolsets", store: toolsetZips, rows: toolsets,
			liveKey: func(name string) string { return packageKey(namespace, name) }},
		skills: runtimeZipBundle{folder: "skills", store: skillZips, rows: skills,
			liveKey: func(name string) string { return skillRuntimeKey(namespace, name) }},
	}
}

func (c *runtimeZipCopier) SetStatePublisher(publish func(ctx context.Context)) {
	c.publishState = publish
}

func runtimeZipStagingPrefix(namespace string) string {
	if namespace != "" {
		return namespace + "/" + runtimeZipStagingFolder
	}
	return runtimeZipStagingFolder
}

func (c *runtimeZipCopier) stagingKey(b *runtimeZipBundle, name, contentHash string) string {
	return fmt.Sprintf("%s%s/%s/%s.zip", runtimeZipStagingPrefix(c.namespace), b.folder, name, contentHash)
}

func usesStaging(rs ResourceStore) bool {
	local, ok := rs.(interface{ IsFilesystem() bool })
	return rs != nil && (!ok || !local.IsFilesystem())
}

func (c *runtimeZipCopier) copyCurrent(ctx context.Context, b *runtimeZipBundle, name string) error {
	overwritten := false
	for range runtimeZipCopyRounds {
		state, err := b.rows.RuntimeZipState(ctx, name)
		if err != nil {
			return err
		}
		if state == nil || state.ContentHash == nil || *state.ContentHash == "" {
			return nil
		}
		if !overwritten && !store.CopyPending(state.ContentHash, state.BucketHash) {
			return nil
		}
		contentHash := *state.ContentHash
		if copyErr := copyRuntimeZip(ctx, b.store, c.stagingKey(b, name, contentHash), b.liveKey(name), contentHash); copyErr != nil {
			if !objectstore.IsNotFound(copyErr) {
				c.noteCopyError(b, name, contentHash, copyErr)
				return copyErr
			}
			holds, holdsErr := liveZipHolds(ctx, b.store, b.liveKey(name), contentHash)
			if holdsErr != nil {
				c.noteCopyError(b, name, contentHash, holdsErr)
				return fmt.Errorf("no staging file for %s %s: %w", b.folder, name, holdsErr)
			}
			if !holds {
				_, failErr := b.rows.FailLoadByName(ctx, name, store.BundleVersion{ContentHash: contentHash, UploadNumber: state.UploadNumber}, runtimeZipReplacedMsg)
				return failErr
			}
		}
		recorded, err := b.rows.RecordBucketHash(ctx, name, contentHash)
		if err != nil {
			return err
		}
		if !recorded {
			overwritten = true
			continue
		}
		c.forgetCopyError(b, name)
		if c.publishState != nil {
			c.publishState(ctx)
		}
		return nil
	}
	return errRuntimeZipChangedWhileCopying
}

func (c *runtimeZipCopier) copyOrSettle(ctx context.Context, b *runtimeZipBundle, name string) error {
	if usesStaging(b.store) {
		return c.copyCurrent(ctx, b, name)
	}
	state, err := b.rows.RuntimeZipState(ctx, name)
	if err != nil || state == nil || state.ContentHash == nil {
		return err
	}
	_, err = b.rows.RecordBucketHash(ctx, name, *state.ContentHash)
	return err
}

func liveZipHolds(ctx context.Context, rs ResourceStore, key, contentHash string) (bool, error) {
	metadata, err := rs.Head(ctx, key)
	if objectstore.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if recorded, ok := metadata[runtimeZipHashMetadata]; ok {
		return recorded == contentHash, nil
	}
	rc, err := rs.Get(ctx, key)
	if err != nil {
		return false, err
	}
	sum := sha256.New()
	_, copyErr := io.Copy(sum, rc)
	if closeErr := rc.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return false, copyErr
	}
	return hex.EncodeToString(sum.Sum(nil)) == contentHash, nil
}

func copyRuntimeZip(ctx context.Context, rs ResourceStore, from, to, contentHash string) error {
	metadata := map[string]string{runtimeZipHashMetadata: contentHash}
	if copier, ok := rs.(interface {
		Copy(ctx context.Context, from, to string, metadata map[string]string) error
	}); ok {
		return copier.Copy(ctx, from, to, metadata)
	}
	rc, err := rs.Get(ctx, from)
	if err != nil {
		return err
	}
	putErr := rs.PutWithMetadata(ctx, to, rc, metadata)
	if closeErr := rc.Close(); putErr == nil && closeErr != nil {
		return closeErr
	}
	return putErr
}

func (c *runtimeZipCopier) currentKey(ctx context.Context, b *runtimeZipBundle, name string) (string, error) {
	state, err := b.rows.RuntimeZipState(ctx, name)
	if err != nil {
		return "", err
	}
	if state == nil || !usesStaging(b.store) || !store.CopyPending(state.ContentHash, state.BucketHash) {
		return b.liveKey(name), nil
	}
	staging := c.stagingKey(b, name, *state.ContentHash)
	if _, err := b.store.Head(ctx, staging); objectstore.IsNotFound(err) {
		return b.liveKey(name), nil
	} else if err != nil {
		return "", err
	}
	return staging, nil
}

func (c *runtimeZipCopier) LeaderJob() leader.Job {
	return leader.Job{
		Name:         leader.JobPlatformRuntimeZipCopy,
		Every:        runtimeZipCopyInterval,
		OverdueAfter: runtimeZipCopyOverdue,
		Run:          func(ctx context.Context, _ leader.Term) error { return c.copyPending(ctx) },
	}
}

func (c *runtimeZipCopier) copyPending(ctx context.Context) error {
	var errs []error
	for _, b := range []*runtimeZipBundle{&c.toolsets, &c.skills} {
		if b.store == nil {
			continue
		}
		names, err := b.rows.NamesWithCopyPending(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, name := range names {
			copyCtx, cancel := context.WithTimeout(ctx, c.copyLimit)
			err := c.copyOrSettle(copyCtx, b, name)
			cancel()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", b.folder, name, err))
			}
		}
	}
	return errors.Join(errs...)
}
