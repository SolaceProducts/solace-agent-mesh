// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"google.golang.org/api/googleapi"

	gcsstorage "cloud.google.com/go/storage"
)

var ErrAlreadyExists = errors.New("object already exists")

func IsAlreadyExists(err error) bool {
	return errors.Is(err, ErrAlreadyExists)
}

func (r *Store) PutIfAbsent(ctx context.Context, key string, rd io.Reader) error {
	switch r.client.storageType {
	case "s3":
		return r.putIfAbsentS3(ctx, key, rd)
	case "gcs":
		return r.putIfAbsentGCS(ctx, key, rd)
	case "azure":
		return r.putIfAbsentAzure(ctx, key, rd)
	case "filesystem":
		return r.putIfAbsentFilesystem(key, rd)
	case "memory":
		return r.putIfAbsentMemory(key, rd)
	default:
		return r.unsupportedTypeErr()
	}
}

func alreadyExistsError(key string) error {
	return fmt.Errorf("%w: %s", ErrAlreadyExists, key)
}

func (r *Store) putIfAbsentS3(ctx context.Context, key string, rd io.Reader) error {
	_, err := r.client.s3Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(r.client.bucketName),
		Key:         aws.String(key),
		Body:        rd,
		ContentType: aws.String(detectContentType(key)),
		IfNoneMatch: aws.String("*"),
	})
	if err == nil {
		return nil
	}
	if respErr, ok := errors.AsType[*awshttp.ResponseError](err); ok && respErr.HTTPStatusCode() == http.StatusPreconditionFailed {
		return alreadyExistsError(key)
	}
	return fmt.Errorf("put S3 object %q if absent: %w", key, err)
}

func (r *Store) putIfAbsentGCS(ctx context.Context, key string, rd io.Reader) error {
	writeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := r.client.gcsBucket.Object(key).If(gcsstorage.Conditions{DoesNotExist: true}).NewWriter(writeCtx)
	w.ContentType = detectContentType(key)
	_, err := io.Copy(w, rd)
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		if apiErr, ok := errors.AsType[*googleapi.Error](err); ok && apiErr.Code == http.StatusPreconditionFailed {
			return alreadyExistsError(key)
		}
		return fmt.Errorf("put GCS object %q if absent: %w", key, err)
	}
	return nil
}

func (r *Store) putIfAbsentAzure(ctx context.Context, key string, rd io.Reader) error {
	anyETag := azcore.ETagAny
	opts := &azblob.UploadStreamOptions{
		AccessConditions: &blob.AccessConditions{
			ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfNoneMatch: &anyETag},
		},
	}
	_, err := r.client.azContainer.NewBlockBlobClient(key).UploadStream(ctx, rd, opts)
	if err == nil {
		return nil
	}
	if bloberror.HasCode(err, bloberror.BlobAlreadyExists, bloberror.ConditionNotMet) {
		return alreadyExistsError(key)
	}
	return fmt.Errorf("put Azure blob %q if absent: %w", key, err)
}

func (r *Store) putIfAbsentFilesystem(key string, rd io.Reader) error {
	path, err := r.fsSafePath(key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if mkErr := os.MkdirAll(dir, 0o750); mkErr != nil {
		return fmt.Errorf("create dirs for %q: %w", key, mkErr)
	}
	tmp, err := os.CreateTemp(dir, filesystemTempPattern(path))
	if err != nil {
		return fmt.Errorf("create temp file for %q: %w", key, err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, copyErr := io.Copy(tmp, rd); copyErr != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %q: %w", key, copyErr)
	}
	if syncErr := tmp.Sync(); syncErr != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file for %q: %w", key, syncErr)
	}
	if closeErr := tmp.Close(); closeErr != nil {
		return fmt.Errorf("close temp file for %q: %w", key, closeErr)
	}
	if chmodErr := os.Chmod(tmpPath, 0o640); chmodErr != nil {
		return fmt.Errorf("chmod temp file for %q: %w", key, chmodErr)
	}
	if linkErr := os.Link(tmpPath, path); linkErr != nil {
		if errors.Is(linkErr, os.ErrExist) {
			return alreadyExistsError(key)
		}
		return fmt.Errorf("publish %q: %w", key, linkErr)
	}
	return nil
}

func (r *Store) putIfAbsentMemory(key string, rd io.Reader) error {
	data, err := io.ReadAll(rd)
	if err != nil {
		return fmt.Errorf("read data for memory put %q: %w", key, err)
	}
	r.client.memStore.mu.Lock()
	defer r.client.memStore.mu.Unlock()
	if _, exists := r.client.memStore.data[key]; exists {
		return alreadyExistsError(key)
	}
	r.client.memStore.data[key] = data
	r.client.memStore.modified[key] = time.Now()
	return nil
}
