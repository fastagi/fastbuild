// Package storagetest provides an in-memory object store for tests. It enforces the same key
// rules, size check, and not-found errors as the real adapters, keeps every operation it served,
// and can be told to fail.
//
// This package is test support: production code must not import it.
package storagetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/storage"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

// DriverName is what Driver reports unless WithDriver changes it.
const DriverName = "fake"

// grantHost is the host of the grants a DirectStore issues. It never resolves.
const grantHost = "storage.fake.invalid"

// Op names one store operation.
type Op string

const (
	OpPut             Op = "put"
	OpOpen            Op = "open"
	OpStat            Op = "stat"
	OpCopy            Op = "copy"
	OpDelete          Op = "delete"
	OpPresignUpload   Op = "presign_upload"
	OpPresignDownload Op = "presign_download"
)

// Operation is one call the store served, including calls that failed.
type Operation struct {
	Op Op
	// Key is the object key; for a copy it is the destination.
	Key string
	// SourceKey is the source of a copy.
	SourceKey string
	// Err is the error the call returned, or nil.
	Err error
}

// Object is one stored object.
type Object struct {
	Key          string
	Body         []byte
	MediaType    string
	ETag         string
	LastModified time.Time
}

// Store is an in-memory storage.ObjectStore. It does not issue direct-transfer grants, like the
// local adapter; use NewDirect for a store that does. It is safe for concurrent use.
type Store struct {
	// Clock stamps LastModified and grant expiry. It never moves by itself.
	Clock *clocktest.Clock

	tb     testing.TB
	driver string

	mu         sync.Mutex
	objects    map[string]Object
	operations []Operation
	failNext   map[Op][]error
	failAlways map[Op]error
}

var _ storage.ObjectStore = (*Store)(nil)

// Option configures a store.
type Option func(*Store)

// WithClock makes the store share a clock with other fakes in the test.
func WithClock(clock *clocktest.Clock) Option {
	return func(s *Store) {
		if clock != nil {
			s.Clock = clock
		}
	}
}

// WithDriver changes what Driver reports, for code that branches on storage.DriverLocal or
// storage.DriverR2.
func WithDriver(driver string) Option {
	return func(s *Store) { s.driver = driver }
}

// New returns an empty in-memory object store.
func New(tb testing.TB, opts ...Option) *Store {
	store := &Store{
		Clock:      clocktest.New(),
		tb:         tb,
		driver:     DriverName,
		objects:    make(map[string]Object),
		failNext:   make(map[Op][]error),
		failAlways: make(map[Op]error),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(store)
		}
	}
	return store
}

// Driver implements storage.ObjectStore.
func (s *Store) Driver() string { return s.driver }

// Put implements storage.ObjectStore.
func (s *Store) Put(ctx context.Context, key string, body io.Reader, size int64, mediaType string) error {
	return s.serve(ctx, Operation{Op: OpPut, Key: key}, func() error {
		if body == nil || size < 0 {
			return storage.ErrObjectSizeMismatch
		}
		// Reading happens outside the lock: the body may be slow or call back into the store.
		content, err := io.ReadAll(io.LimitReader(body, size+1))
		if err != nil {
			return err
		}
		if int64(len(content)) != size {
			return storage.ErrObjectSizeMismatch
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.storeLocked(key, content, mediaType)
		return nil
	})
}

// Open implements storage.ObjectStore.
func (s *Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	var reader io.ReadCloser
	err := s.serve(ctx, Operation{Op: OpOpen, Key: key}, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		object, ok := s.objects[key]
		if !ok {
			return storage.ErrObjectNotFound
		}
		reader = io.NopCloser(bytes.NewReader(object.Body))
		return nil
	})
	return reader, err
}

// Stat implements storage.ObjectStore.
func (s *Store) Stat(ctx context.Context, key string) (storage.ObjectInfo, error) {
	var info storage.ObjectInfo
	err := s.serve(ctx, Operation{Op: OpStat, Key: key}, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		object, ok := s.objects[key]
		if !ok {
			return storage.ErrObjectNotFound
		}
		info = storage.ObjectInfo{
			Size:         int64(len(object.Body)),
			MediaType:    object.MediaType,
			ETag:         object.ETag,
			LastModified: object.LastModified,
		}
		return nil
	})
	return info, err
}

// Copy implements storage.ObjectStore.
func (s *Store) Copy(ctx context.Context, sourceKey, destinationKey string) error {
	return s.serve(ctx, Operation{Op: OpCopy, Key: destinationKey, SourceKey: sourceKey}, func() error {
		if err := storage.ValidateObjectKey(sourceKey); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		source, ok := s.objects[sourceKey]
		if !ok {
			return storage.ErrObjectNotFound
		}
		s.storeLocked(destinationKey, source.Body, source.MediaType)
		return nil
	})
}

// Delete implements storage.ObjectStore. Deleting a missing object succeeds, as with the real
// adapters.
func (s *Store) Delete(ctx context.Context, key string) error {
	return s.serve(ctx, Operation{Op: OpDelete, Key: key}, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.objects, key)
		return nil
	})
}

// serve runs one operation behind the checks every adapter makes, applies a scripted failure,
// and records the call with its outcome.
func (s *Store) serve(ctx context.Context, operation Operation, run func() error) error {
	err := ctx.Err()
	if err == nil {
		err = storage.ValidateObjectKey(operation.Key)
	}
	if err == nil {
		err = s.scriptedFailure(operation.Op)
	}
	if err == nil {
		err = run()
	}
	operation.Err = err
	s.mu.Lock()
	s.operations = append(s.operations, operation)
	s.mu.Unlock()
	return err
}

func (s *Store) scriptedFailure(op Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if queued := s.failNext[op]; len(queued) > 0 {
		s.failNext[op] = queued[1:]
		return queued[0]
	}
	return s.failAlways[op]
}

func (s *Store) storeLocked(key string, content []byte, mediaType string) {
	sum := sha256.Sum256(content)
	s.objects[key] = Object{
		Key:          key,
		Body:         bytes.Clone(content),
		MediaType:    mediaType,
		ETag:         hex.EncodeToString(sum[:16]),
		LastModified: s.Clock.Now(),
	}
}

// Seed stores an object without recording an operation, to arrange a test.
func (s *Store) Seed(key string, body []byte, mediaType string) *Store {
	s.tb.Helper()
	if err := storage.ValidateObjectKey(key); err != nil {
		s.tb.Fatalf("storagetest: seed %q: %v", key, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeLocked(key, body, mediaType)
	return s
}

// FailNext makes the next call of op fail with err. Several calls queue several failures.
func (s *Store) FailNext(op Op, err error) *Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext[op] = append(s.failNext[op], err)
	return s
}

// FailAlways makes every call of op fail with err until it is called with nil.
func (s *Store) FailAlways(op Op, err error) *Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failAlways, op)
		return s
	}
	s.failAlways[op] = err
	return s
}

// Object returns a stored object and whether it exists.
func (s *Store) Object(key string) (Object, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	object, ok := s.objects[key]
	if !ok {
		return Object{}, false
	}
	object.Body = bytes.Clone(object.Body)
	return object, true
}

// Keys returns the keys of the stored objects, sorted.
func (s *Store) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.objects))
	for key := range s.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Operations returns every call the store served, in order, including failed calls.
func (s *Store) Operations() []Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.operations)
}

// DeletedKeys returns the keys of successful Delete calls, in order.
func (s *Store) DeletedKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for _, operation := range s.operations {
		if operation.Op == OpDelete && operation.Err == nil {
			keys = append(keys, operation.Key)
		}
	}
	return keys
}

// AssertStored fails the test unless an object exists at key. It returns the object.
func (s *Store) AssertStored(key string) Object {
	s.tb.Helper()
	object, ok := s.Object(key)
	if !ok {
		s.tb.Errorf("storagetest: expected an object at %q; stored keys: %v", key, s.Keys())
	}
	return object
}

// AssertContent fails the test unless the object at key holds exactly body.
func (s *Store) AssertContent(key string, body []byte) {
	s.tb.Helper()
	object, ok := s.Object(key)
	switch {
	case !ok:
		s.tb.Errorf("storagetest: expected an object at %q; stored keys: %v", key, s.Keys())
	case !bytes.Equal(object.Body, body):
		s.tb.Errorf("storagetest: object %q holds %d byte(s) that differ from the expected %d byte(s)", key, len(object.Body), len(body))
	}
}

// AssertNotStored fails the test if an object exists at key.
func (s *Store) AssertNotStored(key string) {
	s.tb.Helper()
	if _, ok := s.Object(key); ok {
		s.tb.Errorf("storagetest: expected no object at %q", key)
	}
}

// AssertDeleted fails the test unless key was deleted through Delete and holds no object now.
func (s *Store) AssertDeleted(key string) {
	s.tb.Helper()
	if !slices.Contains(s.DeletedKeys(), key) {
		s.tb.Errorf("storagetest: expected %q to be deleted; deleted keys: %v", key, s.DeletedKeys())
		return
	}
	if _, ok := s.Object(key); ok {
		s.tb.Errorf("storagetest: %q was deleted and then stored again", key)
	}
}

// AssertCount fails the test unless exactly count objects are stored.
func (s *Store) AssertCount(count int) {
	s.tb.Helper()
	if keys := s.Keys(); len(keys) != count {
		s.tb.Errorf("storagetest: expected %d stored object(s), found %d: %v", count, len(keys), keys)
	}
}

// DirectStore is a Store that also issues direct-transfer grants, like the R2 adapter. A grant
// URL points at a host that never resolves; complete an upload in a test with Seed or Put.
type DirectStore struct {
	*Store
}

var _ storage.DirectTransferStore = (*DirectStore)(nil)

// NewDirect returns an empty in-memory store that supports direct transfers.
func NewDirect(tb testing.TB, opts ...Option) *DirectStore {
	return &DirectStore{Store: New(tb, opts...)}
}

// PresignUpload implements storage.DirectTransferStore.
func (s *DirectStore) PresignUpload(ctx context.Context, options storage.UploadGrantOptions) (storage.TransferGrant, error) {
	var grant storage.TransferGrant
	err := s.serve(ctx, Operation{Op: OpPresignUpload, Key: options.Key}, func() error {
		if !validGrantTTL(options.TTL) || options.MediaType == "" {
			return storage.ErrDirectTransferUnsupported
		}
		grant = storage.TransferGrant{
			Method:    http.MethodPut,
			URL:       grantURL("upload", options.Key, nil),
			Headers:   map[string]string{"content-type": options.MediaType},
			ExpiresAt: s.Clock.Now().Add(options.TTL),
		}
		return nil
	})
	return grant, err
}

// PresignDownload implements storage.DirectTransferStore. Like a real provider it signs a
// download without checking that the object exists.
func (s *DirectStore) PresignDownload(ctx context.Context, options storage.DownloadGrantOptions) (storage.TransferGrant, error) {
	var grant storage.TransferGrant
	err := s.serve(ctx, Operation{Op: OpPresignDownload, Key: options.Key}, func() error {
		if !validGrantTTL(options.TTL) {
			return storage.ErrDirectTransferUnsupported
		}
		query := url.Values{}
		if options.DownloadName != "" {
			query.Set("download_name", options.DownloadName)
		}
		if options.MediaType != "" {
			query.Set("media_type", options.MediaType)
		}
		grant = storage.TransferGrant{
			Method:    http.MethodGet,
			URL:       grantURL("download", options.Key, query),
			Headers:   map[string]string{},
			ExpiresAt: s.Clock.Now().Add(options.TTL),
		}
		return nil
	})
	return grant, err
}

func validGrantTTL(ttl time.Duration) bool {
	return ttl > 0 && ttl <= time.Hour
}

func grantURL(kind, key string, query url.Values) string {
	target := url.URL{Scheme: "https", Host: grantHost, Path: "/" + kind + "/" + key, RawQuery: query.Encode()}
	return target.String()
}
