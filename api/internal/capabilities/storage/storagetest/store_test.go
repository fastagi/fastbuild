package storagetest_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/storage"
	"github.com/fastagi/fastbuild/api/internal/capabilities/storage/storagetest"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

type recordingTB struct {
	testing.TB
	failures []string
}

func (r *recordingTB) Helper() {}
func (r *recordingTB) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func put(t *testing.T, store storage.ObjectStore, key, body string) {
	t.Helper()
	require.NoError(t, store.Put(context.Background(), key, strings.NewReader(body), int64(len(body)), "text/plain"))
}

func TestStoreKeepsObjectsAndTheirMetadata(t *testing.T) {
	clock := clocktest.New()
	store := storagetest.New(t, storagetest.WithClock(clock))
	ctx := context.Background()

	put(t, store, "assets/1/report.txt", "hello")
	clock.Advance(time.Minute)
	require.NoError(t, store.Copy(ctx, "assets/1/report.txt", "assets/1/copy.txt"))

	reader, err := store.Open(ctx, "assets/1/copy.txt")
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Equal(t, "hello", string(body))

	original, err := store.Stat(ctx, "assets/1/report.txt")
	require.NoError(t, err)
	copied, err := store.Stat(ctx, "assets/1/copy.txt")
	require.NoError(t, err)
	assert.EqualValues(t, 5, original.Size)
	assert.Equal(t, "text/plain", original.MediaType)
	assert.Equal(t, clocktest.Epoch, original.LastModified)
	assert.Equal(t, clocktest.Epoch.Add(time.Minute), copied.LastModified)
	assert.Equal(t, original.ETag, copied.ETag, "equal content has an equal ETag")
	assert.NotEmpty(t, original.ETag)

	assert.Equal(t, storagetest.DriverName, store.Driver())
	assert.Equal(t, []string{"assets/1/copy.txt", "assets/1/report.txt"}, store.Keys())
	store.AssertCount(2)
	store.AssertContent("assets/1/copy.txt", []byte("hello"))
	assert.Equal(t, "hello", string(store.AssertStored("assets/1/report.txt").Body))
}

func TestStoreBehavesLikeARealAdapterAtItsEdges(t *testing.T) {
	store := storagetest.New(t)
	ctx := context.Background()
	put(t, store, "a.txt", "hello")

	_, err := store.Open(ctx, "missing.txt")
	assert.ErrorIs(t, err, storage.ErrObjectNotFound)
	_, err = store.Stat(ctx, "missing.txt")
	assert.ErrorIs(t, err, storage.ErrObjectNotFound)
	assert.ErrorIs(t, store.Copy(ctx, "missing.txt", "b.txt"), storage.ErrObjectNotFound)
	assert.NoError(t, store.Delete(ctx, "missing.txt"), "deleting a missing object succeeds")

	assert.ErrorIs(t, store.Put(ctx, "../escape", strings.NewReader("x"), 1, ""), storage.ErrInvalidObjectKey)
	assert.ErrorIs(t, store.Copy(ctx, "a.txt", "Bad Key"), storage.ErrInvalidObjectKey)
	assert.ErrorIs(t, store.Copy(ctx, "Bad Key", "b.txt"), storage.ErrInvalidObjectKey)
	assert.ErrorIs(t, store.Put(ctx, "short.txt", strings.NewReader("abc"), 5, ""), storage.ErrObjectSizeMismatch)
	assert.ErrorIs(t, store.Put(ctx, "long.txt", strings.NewReader("abcdef"), 5, ""), storage.ErrObjectSizeMismatch)
	assert.ErrorIs(t, store.Put(ctx, "nil.txt", nil, 0, ""), storage.ErrObjectSizeMismatch)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	assert.ErrorIs(t, store.Put(canceled, "c.txt", strings.NewReader("x"), 1, ""), context.Canceled)

	store.AssertCount(1)
	_, directTransfers := storage.ObjectStore(store).(storage.DirectTransferStore)
	assert.False(t, directTransfers, "the plain store offers no direct transfers, like the local adapter")
}

func TestStoreDoesNotAliasCallerBytes(t *testing.T) {
	store := storagetest.New(t)
	content := []byte("hello")
	require.NoError(t, store.Put(context.Background(), "a.txt", bytes.NewReader(content), 5, ""))

	object, _ := store.Object("a.txt")
	object.Body[0] = 'J'

	store.AssertContent("a.txt", []byte("hello"))
}

func TestStoreRecordsOperationsAndDeletes(t *testing.T) {
	store := storagetest.New(t).Seed("seeded.txt", []byte("seed"), "text/plain")
	ctx := context.Background()
	put(t, store, "a.txt", "hello")
	require.NoError(t, store.Copy(ctx, "a.txt", "b.txt"))
	require.NoError(t, store.Delete(ctx, "a.txt"))
	_, err := store.Open(ctx, "a.txt")
	require.ErrorIs(t, err, storage.ErrObjectNotFound)

	assert.Equal(t, []storagetest.Operation{
		{Op: storagetest.OpPut, Key: "a.txt"},
		{Op: storagetest.OpCopy, Key: "b.txt", SourceKey: "a.txt"},
		{Op: storagetest.OpDelete, Key: "a.txt"},
		{Op: storagetest.OpOpen, Key: "a.txt", Err: storage.ErrObjectNotFound},
	}, store.Operations(), "seeding is not an operation")
	assert.Equal(t, []string{"a.txt"}, store.DeletedKeys())
	store.AssertDeleted("a.txt")
	store.AssertNotStored("a.txt")
	store.AssertStored("b.txt")
	store.AssertStored("seeded.txt")
}

func TestStoreFailsOnDemand(t *testing.T) {
	store := storagetest.New(t)
	ctx := context.Background()
	outage := fmt.Errorf("%w: bucket offline", storage.ErrObjectStoreUnavailable)

	store.FailNext(storagetest.OpPut, outage)
	assert.ErrorIs(t, store.Put(ctx, "a.txt", strings.NewReader("x"), 1, ""), storage.ErrObjectStoreUnavailable)
	put(t, store, "a.txt", "x")

	store.FailAlways(storagetest.OpDelete, outage)
	assert.ErrorIs(t, store.Delete(ctx, "a.txt"), outage)
	assert.ErrorIs(t, store.Delete(ctx, "a.txt"), outage)
	store.AssertStored("a.txt")
	assert.Empty(t, store.DeletedKeys(), "a failed delete deleted nothing")

	store.FailAlways(storagetest.OpDelete, nil)
	require.NoError(t, store.Delete(ctx, "a.txt"))
	store.AssertDeleted("a.txt")
}

func TestDirectStoreIssuesDeterministicGrants(t *testing.T) {
	store := storagetest.NewDirect(t, storagetest.WithDriver(storage.DriverR2))
	ctx := context.Background()

	upload, err := store.PresignUpload(ctx, storage.UploadGrantOptions{Key: "staging/1/a.pdf", MediaType: "application/pdf", TTL: 5 * time.Minute})
	require.NoError(t, err)
	download, err := store.PresignDownload(ctx, storage.DownloadGrantOptions{Key: "assets/1/a.pdf", MediaType: "application/pdf", DownloadName: "a b.pdf", TTL: time.Minute})
	require.NoError(t, err)

	assert.Equal(t, storage.TransferGrant{
		Method:    "PUT",
		URL:       "https://storage.fake.invalid/upload/staging/1/a.pdf",
		Headers:   map[string]string{"content-type": "application/pdf"},
		ExpiresAt: clocktest.Epoch.Add(5 * time.Minute),
	}, upload)
	assert.Equal(t, "GET", download.Method)
	assert.Equal(t, "https://storage.fake.invalid/download/assets/1/a.pdf?download_name=a+b.pdf&media_type=application%2Fpdf", download.URL)
	assert.Equal(t, storage.DriverR2, store.Driver())

	_, err = store.PresignUpload(ctx, storage.UploadGrantOptions{Key: "staging/1/a.pdf", MediaType: "application/pdf"})
	assert.ErrorIs(t, err, storage.ErrDirectTransferUnsupported)
	_, err = store.PresignUpload(ctx, storage.UploadGrantOptions{Key: "staging/1/a.pdf", TTL: time.Minute})
	assert.ErrorIs(t, err, storage.ErrDirectTransferUnsupported)
	_, err = store.PresignDownload(ctx, storage.DownloadGrantOptions{Key: "assets/1/a.pdf", TTL: 2 * time.Hour})
	assert.ErrorIs(t, err, storage.ErrDirectTransferUnsupported)
	_, err = store.PresignDownload(ctx, storage.DownloadGrantOptions{Key: "Bad Key", TTL: time.Minute})
	assert.ErrorIs(t, err, storage.ErrInvalidObjectKey)

	store.FailNext(storagetest.OpPresignUpload, storage.ErrObjectStoreUnavailable)
	_, err = store.PresignUpload(ctx, storage.UploadGrantOptions{Key: "staging/1/a.pdf", MediaType: "application/pdf", TTL: time.Minute})
	assert.ErrorIs(t, err, storage.ErrObjectStoreUnavailable)
	store.AssertCount(0)
}

func TestAssertionsReportFailures(t *testing.T) {
	recorder := &recordingTB{TB: t}
	store := storagetest.New(recorder).Seed("a.txt", []byte("hello"), "")
	require.NoError(t, store.Delete(context.Background(), "gone.txt"))
	store.Seed("gone.txt", []byte("back"), "")

	store.AssertStored("missing.txt")
	store.AssertContent("missing.txt", nil)
	store.AssertContent("a.txt", []byte("other"))
	store.AssertNotStored("a.txt")
	store.AssertDeleted("a.txt")
	store.AssertDeleted("gone.txt")
	store.AssertCount(5)

	require.Len(t, recorder.failures, 7)
	assert.Contains(t, recorder.failures[0], `expected an object at "missing.txt"; stored keys: [a.txt gone.txt]`)
	assert.Contains(t, recorder.failures[5], "deleted and then stored again")
}

func TestStoreIsSafeForConcurrentUse(t *testing.T) {
	store := storagetest.New(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for index := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("objects/%d.txt", index)
			assert.NoError(t, store.Put(ctx, key, strings.NewReader("x"), 1, ""))
			_, err := store.Stat(ctx, key)
			assert.NoError(t, err)
			if index%2 == 0 {
				assert.NoError(t, store.Delete(ctx, key))
			}
			_ = store.Operations()
		}()
	}
	wg.Wait()
	store.AssertCount(20)
}
