package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fsutil"
)

// DownloadOptions controls artifact caching and downloading. The URL passed to
// CachedDownload is the cache identity; RequestURL, when set, is used only for
// the network request.
type DownloadOptions struct {
	Kind               EntryKind
	ExpectedHash       string
	HashAlgorithm      HashAlgorithm
	Filename           string
	RequestURL         string
	WrapReader         func(io.Reader, int64) io.Reader
	OnCacheHit         func()
	OnResolvedFilename func(string)
	TTL                time.Duration
	FileMode           os.FileMode
	// MaxBytes rejects content larger than this many bytes on a download or a
	// cache hit. Zero accepts any size.
	MaxBytes int64
	// BypassCache downloads fresh bytes without reading or updating the shared cache.
	BypassCache bool
}

// ErrDownloadTooLarge reports content beyond a download's MaxBytes limit.
var ErrDownloadTooLarge = errors.New("download exceeds size limit")

type BytesRequestOptions struct {
	Kind          EntryKind
	Headers       http.Header
	ExpectedHash  string
	HashAlgorithm HashAlgorithm
	TTL           time.Duration
	MaxBytes      int64
}

type BytesResponse struct {
	StatusCode int
	Data       []byte
	CacheHit   bool
	// Header is the network response header, nil on a cache hit. Callers
	// retrying a failed request read Retry-After from it.
	Header http.Header
}

type DownloadResult struct {
	File     *os.File
	CacheHit bool
	Verified bool
}

// CachedDownload downloads a file from url into dir, using the cache for
// deduplication. On cache hit the indexed bytes are copied atomically into
// dir and OnCacheHit (if set) is called. On miss the response body is
// streamed once through an optional WrapReader (for progress tracking) into
// a cache stage, verified, and only then written to the destination and
// published to the cache.
func (c *Client) CachedDownload(
	ctx context.Context,
	url, dir string,
	opts DownloadOptions,
) (*DownloadResult, error) {
	c.lifetime.RLock()
	defer c.lifetime.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateDownloadURL(url); err != nil {
		return nil, err
	}
	requestURL := url
	if opts.RequestURL != "" {
		requestURL = opts.RequestURL
	}
	if err := validateDownloadURL(requestURL); err != nil {
		return nil, err
	}
	if opts.FileMode == 0 {
		opts.FileMode = 0o640
	}
	if opts.BypassCache {
		uncached := New("", Config{}, c.httpClient, c.logger)
		return uncached.downloadAndCache(ctx, url, requestURL, dir, opts)
	}
	hit, cachedReader, cachedFilename, _, err := c.cache().get(url)
	if err != nil {
		c.logger.Debug(fmt.Errorf("cache lookup failed, proceeding with download: %w", err))
	}
	if hit && cachedReader != nil {
		result, copyErr := copyCachedFile(ctx, cachedReader, cachedFilename, dir, opts)
		closeErr := cachedReader.Close()
		if copyErr == nil {
			if closeErr != nil {
				return nil, errors.Join(closeErr, result.File.Close())
			}
			return result, nil
		}
		copyErr = errors.Join(copyErr, closeErr)
		if !errors.Is(copyErr, cas.ErrCorrupt) && !errors.Is(copyErr, cas.ErrRead) {
			return nil, copyErr
		}
		c.logger.Warn(
			fmt.Errorf("cached contents unreadable, refetching %s: %w", url, copyErr),
		)
	}
	return c.downloadAndCache(ctx, url, requestURL, dir, opts)
}

// copyCachedFile materializes a cache hit under dir. cas.ErrCorrupt and
// cas.ErrRead mean the stored bytes are unusable and the caller must treat
// the hit as a miss; the atomic copy leaves the destination untouched.
func copyCachedFile(
	ctx context.Context,
	reader io.Reader,
	cachedFilename string,
	dir string,
	opts DownloadOptions,
) (*DownloadResult, error) {
	resolvedName := sanitizeFilename(cachedFilename, "artifact")
	if opts.OnResolvedFilename != nil {
		opts.OnResolvedFilename(resolvedName)
	}
	destPath := filepath.Join(dir, resolvedName)
	if !containedUnder(dir, destPath) {
		return nil, fmt.Errorf("cached filename %q escapes destination directory", resolvedName)
	}
	destFile, err := copyFileContext(
		ctx,
		limitDownloadReader(reader, opts.MaxBytes),
		destPath,
		opts.FileMode,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to copy cached file to destination: %w", err)
	}
	if opts.OnCacheHit != nil {
		opts.OnCacheHit()
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, destFile.Close())
	}
	return &DownloadResult{File: destFile, CacheHit: true}, nil
}

// limitDownloadReader fails once a stream produces more than limit bytes.
// A non-positive limit leaves the reader unbounded.
func limitDownloadReader(reader io.Reader, limit int64) io.Reader {
	if limit <= 0 {
		return reader
	}
	return &limitedDownloadReader{reader: reader, limit: limit}
}

type limitedDownloadReader struct {
	reader io.Reader
	limit  int64
	total  int64
}

func (r *limitedDownloadReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.total += int64(n)
	if r.total > r.limit {
		return n, fmt.Errorf("%w: %d bytes exceeds %d", ErrDownloadTooLarge, r.total, r.limit)
	}
	return n, err
}

// ProgressReader reports the cumulative bytes read from reader. It is the
// counting half of a DownloadOptions.WrapReader, whose size argument is the
// transfer total the response announced.
func ProgressReader(
	reader io.Reader,
	total int64,
	report func(read, total int64),
) io.Reader {
	if report == nil {
		return reader
	}
	return &progressReader{reader: reader, total: total, report: report}
}

type progressReader struct {
	reader io.Reader
	total  int64
	read   int64
	report func(read, total int64)
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.read += int64(n)
	if n > 0 {
		r.report(r.read, r.total)
	}
	return n, err
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return n, ctxErr
	}
	return n, err
}

func copyFileContext(
	ctx context.Context,
	reader io.Reader,
	path string,
	mode os.FileMode,
) (file *os.File, resultErr error) {
	dir := filepath.Dir(path)
	if err := fsutil.MkdirAllPrivate(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	if err := fsutil.WriteRoot(root, filepath.Base(path), contextReader{ctx, reader}, fsutil.WriteOptions{
		Mode: mode, Replace: true, Check: ctx.Err,
	}); err != nil {
		return nil, err
	}
	return os.Open(path)
}

// CachedGetBytes fetches bytes from url, using the cache for deduplication.
// On cache hit the bytes are returned directly. On miss the response body is
// read into memory with a size limit, staged for content addressing, verified
// against the optional upstream digest, and then cached.
func (c *Client) CachedGetBytes(
	ctx context.Context,
	url string,
	opts BytesRequestOptions,
) ([]byte, error) {
	res, err := c.CachedGetRequest(ctx, url, opts)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch failed: status %d", res.StatusCode)
	}
	return res.Data, nil
}

// CachedGetRequest fetches bytes from url. Non-2xx responses are not cached
// and retain their status and headers even if reading the body fails.
func (c *Client) CachedGetRequest(
	ctx context.Context,
	url string,
	opts BytesRequestOptions,
) (*BytesResponse, error) {
	return c.cachedBytesRequest(ctx, http.MethodGet, url, nil, url, 0, opts, nil)
}

// CachedPostRequest fetches bytes from url with a read-only POST body.
// Non-2xx responses retain their status and headers even if reading fails.
// Pass all request headers explicitly. Use provider-issued API tokens, not
// passwords. The key partitions responses by URL, body, and headers; it does
// not authenticate a caller. Only a validated 200 response is cached.
func (c *Client) CachedPostRequest(
	ctx context.Context,
	url string,
	body []byte,
	opts BytesRequestOptions,
	validate func([]byte) error,
) (*BytesResponse, error) {
	return c.cachedBytesRequest(
		ctx,
		http.MethodPost,
		url,
		body,
		postRequestCacheKey(url, body, opts.Headers),
		http.StatusOK,
		opts,
		validate,
	)
}

// postRequestCacheKey digests every request input that changes what the server
// answers. All headers participate so credentials and content negotiation are
// isolated between cache entries.
func postRequestCacheKey(url string, body []byte, headers http.Header) string {
	digest := sha256.New()
	write := func(data []byte) {
		var length [8]byte
		binary.LittleEndian.PutUint64(length[:], uint64(len(data)))
		digest.Write(length[:])
		digest.Write(data)
	}
	write([]byte(http.MethodPost))
	write([]byte(url))
	write(body)
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		write([]byte(strings.ToLower(name)))
		var count [8]byte
		binary.LittleEndian.PutUint64(count[:], uint64(len(headers[name])))
		digest.Write(count[:])
		for _, value := range headers[name] {
			write([]byte(value))
		}
	}
	return "post:" + hex.EncodeToString(digest.Sum(nil))
}

// cachedBytesRequest is the shared fetch-and-cache path for cached GET and
// opt-in read-only POST requests. cacheKey identifies the stored response;
// cacheStatus, when nonzero, admits only that response status to the cache.
func (c *Client) cachedBytesRequest(
	ctx context.Context,
	method, url string,
	body []byte,
	cacheKey string,
	cacheStatus int,
	opts BytesRequestOptions,
	validate func([]byte) error,
) (*BytesResponse, error) {
	c.lifetime.RLock()
	defer c.lifetime.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateDownloadURL(url); err != nil {
		return nil, err
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = 50 * 1024 * 1024
	}
	hit, data, digest, err := c.cache().getBytesContext(ctx, cacheKey)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		c.logger.Debug(fmt.Errorf("cache lookup failed, proceeding with fetch: %w", err))
	}
	if hit && data != nil {
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("response too large: exceeded %d bytes", maxBytes)
		}
		if verifyCachedBytes(opts, data, digest) == nil &&
			(validate == nil || validate(data) == nil) {
			return &BytesResponse{
				StatusCode: http.StatusOK,
				Data:       data,
				CacheHit:   true,
			}, nil
		}
		// Refetch when the stored response fails either integrity or validation.
	}

	var requestBody io.Reader
	if body != nil {
		requestBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, requestBody)
	if err != nil {
		return nil, fmt.Errorf("create fetch request failed: %w", err)
	}
	for key, values := range opts.Headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errorBody, err := fsutil.CopyBytes(contextReader{ctx, resp.Body}, maxBytes)
		if err == nil {
			err = ctx.Err()
		} else {
			err = fmt.Errorf("read failed: %w", err)
		}
		return &BytesResponse{
			StatusCode: resp.StatusCode,
			Data:       errorBody,
			Header:     resp.Header,
		}, err
	}

	expected := integrityOf(opts.HashAlgorithm, opts.ExpectedHash)
	limited := io.LimitReader(contextReader{ctx, resp.Body}, min(maxBytes, math.MaxInt64-1)+1)
	responseBody, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read failed: %w", err)
	}
	if int64(len(responseBody)) > maxBytes {
		return nil, fmt.Errorf("response too large: exceeded %d bytes", maxBytes)
	}
	contentDigest := cas.Digest(sha256.Sum256(responseBody))
	hasher := expected.hash()
	if hasher != nil {
		hasher.Write(responseBody)
	}
	if _, err := c.verifyIntegrity(expected, contentDigest, hasher, url); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resp.StatusCode == cacheStatus && validate != nil {
		if err := validate(responseBody); err != nil {
			return nil, err
		}
	}
	if cacheStatus == 0 || resp.StatusCode == cacheStatus {
		if err := c.cache().commitBytesContext(
			ctx, responseBody, "", cacheKey, opts.Kind, expected, opts.TTL,
		); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			c.logger.Warn(fmt.Errorf("failed to cache bytes: %w", err))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &BytesResponse{
		StatusCode: resp.StatusCode,
		Data:       responseBody,
		CacheHit:   false,
		Header:     resp.Header,
	}, nil
}

func verifyCachedBytes(opts BytesRequestOptions, data []byte, digest cas.Digest) error {
	expected := integrityOf(opts.HashAlgorithm, opts.ExpectedHash)
	if _, unverified := expected.(Unverified); unverified {
		return nil
	}
	hasher := expected.hash()
	if hasher != nil {
		hasher.Write(data)
	}
	return expected.verify(digest, hasher)
}

// downloadAndCache streams requestURL into dir. The destination write and
// the cache commit happen only after the staged SHA-256 digest and any
// upstream integrity check pass, so a rejected response reaches neither.
func (c *Client) downloadAndCache(
	ctx context.Context,
	url, requestURL, dir string,
	opts DownloadOptions,
) (*DownloadResult, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	resp, err := c.Do(request)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download failed: status %d", resp.StatusCode)
	}

	filename := opts.Filename
	if filename == "" {
		filename = speculateFilename(resp)
	}
	if opts.OnResolvedFilename != nil && filename != "" {
		opts.OnResolvedFilename(filename)
	}

	stage, err := c.newStage()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := stage.Close(); err != nil {
			c.logger.Debug(fmt.Errorf("could not remove the download stage: %w", err))
		}
	}()
	expected := integrityOf(opts.HashAlgorithm, opts.ExpectedHash)
	hasher := expected.hash()
	writers := []io.Writer{stage}
	if hasher != nil {
		writers = append(writers, hasher)
	}
	var reader io.Reader = resp.Body
	if opts.WrapReader != nil {
		reader = opts.WrapReader(reader, resp.ContentLength)
	}
	if opts.MaxBytes > 0 && resp.ContentLength > opts.MaxBytes {
		return nil, fmt.Errorf(
			"%w: %d bytes exceeds %d",
			ErrDownloadTooLarge, resp.ContentLength, opts.MaxBytes,
		)
	}
	reader = limitDownloadReader(reader, opts.MaxBytes)
	if _, err := io.Copy(io.MultiWriter(writers...), contextReader{ctx, reader}); err != nil {
		return nil, fmt.Errorf("download stream failed: %w", err)
	}
	object, err := stage.Seal()
	if err != nil {
		return nil, err
	}
	contentDigest := object.Digest
	verified, err := c.verifyIntegrity(expected, contentDigest, hasher, url)
	if err != nil {
		return nil, err
	}

	filename = sanitizeFilename(filename, contentDigest.Hex())
	destPath := filepath.Join(dir, filename)
	if !containedUnder(dir, destPath) {
		return nil, fmt.Errorf("downloaded filename %q escapes destination directory", filename)
	}
	if err := stage.Rewind(); err != nil {
		return nil, fmt.Errorf("rewind staged download: %w", err)
	}
	destFile, err := copyFileContext(ctx, stage.Reader(), destPath, opts.FileMode)
	if err != nil {
		return nil, fmt.Errorf("write downloaded file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, destFile.Close())
	}
	if stage.cacheable() {
		if err := c.cache().commitEntryContext(
			ctx,
			stage.writer, filename, url, opts.Kind, expected, opts.TTL,
		); err != nil {
			if ctx.Err() != nil {
				return nil, errors.Join(ctx.Err(), destFile.Close())
			}
			c.logger.Warn(fmt.Errorf("failed to cache downloaded file: %w", err))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, destFile.Close())
	}
	return &DownloadResult{
		File:     destFile,
		CacheHit: false,
		Verified: verified,
	}, nil
}

func (c *Client) verifyIntegrity(
	expected Integrity,
	content cas.Digest,
	hasher hash.Hash,
	url string,
) (bool, error) {
	if _, unverified := expected.(Unverified); unverified {
		return false, nil
	}
	if err := expected.verify(content, hasher); err != nil {
		return false, err
	}
	c.logger.Debug(fmt.Sprintf("integrity verified: %s", url))
	return true, nil
}

func validateDownloadURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid download URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q (only http/https)", u.Scheme)
	}
	return nil
}
