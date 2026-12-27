package search

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/index"
)

const (
	metaEmbedProvider = "embed_provider"
	metaEmbedModel    = "embed_model"
	metaEmbedDims     = "embed_dims"
	// metaEmbedLease holds "<unix-millis-expiry>:<owner>" for the process currently embedding pending chunks.
	metaEmbedLease = "embed_lease"
	embedLeaseTTL  = 5 * time.Minute

	defaultOpenAIBaseURL    = "https://api.openai.com/v1"
	defaultOllamaBaseURL    = "http://127.0.0.1:11434"
	defaultEmbedBatchSize   = 32
	defaultEmbedConcurrency = 4
	defaultHTTPTimeout      = 60 * time.Second
	maxErrorBodyBytes       = 4096
)

// ErrEmbedBusy is returned by EmbedPending when another process sharing the index holds the embedding lease.
var ErrEmbedBusy = errors.New("another kernmd process is embedding pending chunks")

type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Provider() string
	Model() string
	IsLocal() bool
}

type VecHit struct {
	Path      string
	Score     float64
	ChunkText string
	StartLine int
}

type vecEntry struct {
	chunkID   int64
	notePath  string
	rawText   string
	startLine int
	offset    int
}

type httpEmbedder struct {
	provider   string
	baseURL    string
	apiKey     string
	model      string
	dimensions int
	isLocal    bool
	client     *http.Client
}

// NewEmbedder constructs a configured embedding provider client, returning (nil, nil)
// when provider is empty or "none".
func NewEmbedder(cfg config.EmbeddingConfig) (Embedder, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch provider {
	case "", "none":
		return nil, nil
	case "openai":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			baseURL = defaultOpenAIBaseURL
		}
		return &httpEmbedder{
			provider:   "openai",
			baseURL:    baseURL,
			apiKey:     strings.TrimSpace(cfg.APIKey),
			model:      strings.TrimSpace(cfg.Model),
			dimensions: cfg.Dimensions,
			isLocal:    cfg.IsLocal,
			client:     &http.Client{Timeout: defaultHTTPTimeout},
		}, nil
	case "ollama":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			baseURL = defaultOllamaBaseURL
		}
		return &httpEmbedder{
			provider:   "ollama",
			baseURL:    baseURL,
			model:      strings.TrimSpace(cfg.Model),
			dimensions: cfg.Dimensions,
			isLocal:    cfg.IsLocal,
			client:     &http.Client{Timeout: defaultHTTPTimeout},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported embedding provider %q", cfg.Provider)
	}
}

func (e *httpEmbedder) Provider() string { return e.provider }
func (e *httpEmbedder) Model() string    { return e.model }
func (e *httpEmbedder) IsLocal() bool    { return e.isLocal }

func (e *httpEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	switch e.provider {
	case "openai":
		return e.embedOpenAI(ctx, texts)
	case "ollama":
		return e.embedOllama(ctx, texts)
	default:
		return nil, fmt.Errorf("unsupported embedding provider %q", e.provider)
	}
}

func (e *httpEmbedder) embedOpenAI(ctx context.Context, texts []string) ([][]float32, error) {
	reqBody := struct {
		Model      string   `json:"model"`
		Input      []string `json:"input"`
		Dimensions int      `json:"dimensions,omitzero"`
	}{
		Model:      e.model,
		Input:      texts,
		Dimensions: e.dimensions,
	}
	var respBody struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := e.postJSON(ctx, e.baseURL+"/embeddings", e.apiKey, reqBody, &respBody); err != nil {
		return nil, err
	}
	if len(respBody.Data) != len(texts) {
		return nil, fmt.Errorf("openai embeddings: got %d vectors for %d inputs", len(respBody.Data), len(texts))
	}

	out := make([][]float32, len(texts))
	seen := make([]bool, len(texts))
	for i, item := range respBody.Data {
		idx := i
		if item.Index != nil {
			idx = *item.Index
		}
		if idx < 0 || idx >= len(texts) {
			return nil, fmt.Errorf("openai embeddings: index %d out of range [0, %d)", idx, len(texts))
		}
		if seen[idx] {
			return nil, fmt.Errorf("openai embeddings: duplicate index %d", idx)
		}
		if len(item.Embedding) == 0 {
			return nil, fmt.Errorf("openai embeddings: empty vector at index %d", idx)
		}
		seen[idx] = true
		out[idx] = item.Embedding
	}
	for i, vec := range out {
		if len(vec) == 0 {
			return nil, fmt.Errorf("openai embeddings: missing vector for index %d", i)
		}
	}
	return out, nil
}

func (e *httpEmbedder) embedOllama(ctx context.Context, texts []string) ([][]float32, error) {
	reqBody := struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{
		Model: e.model,
		Input: texts,
	}
	var respBody struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := e.postJSON(ctx, e.baseURL+"/api/embed", "", reqBody, &respBody); err != nil {
		return nil, err
	}
	if len(respBody.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama embeddings: got %d vectors for %d inputs", len(respBody.Embeddings), len(texts))
	}
	for i, vec := range respBody.Embeddings {
		if len(vec) == 0 {
			return nil, fmt.Errorf("ollama embeddings: empty vector at index %d", i)
		}
	}
	return respBody.Embeddings, nil
}

func (e *httpEmbedder) postJSON(ctx context.Context, endpoint, bearer string, reqPayload, respPayload any) error {
	raw, err := json.Marshal(reqPayload)
	if err != nil {
		return fmt.Errorf("marshal embedding request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build embedding request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("embedding request to %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return fmt.Errorf("embedding request to %s returned %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(errSnippet)))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read embedding response: %w", err)
	}
	if err := json.Unmarshal(body, respPayload); err != nil {
		return fmt.Errorf("decode embedding response: %w", err)
	}
	return nil
}

type VectorIndex struct {
	db       *index.DB
	embedder Embedder
	cfg      config.EmbeddingConfig
	// leaseOwner identifies this VectorIndex in the cross-process embedding lease.
	leaseOwner string
	leaseTTL   time.Duration

	writeMu sync.Mutex

	mu           sync.RWMutex
	vectors      []float32
	entries      []vecEntry
	dims         int
	loaded       bool
	observedDims int
	blobDims     int
}

func NewVectorIndex(db *index.DB, embedder Embedder, cfg config.EmbeddingConfig) (*VectorIndex, error) {
	if db == nil || db.SQL() == nil {
		return nil, errors.New("vector index requires non-nil index db")
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = defaultEmbedBatchSize
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = defaultEmbedConcurrency
	}
	return &VectorIndex{
		db:         db,
		embedder:   embedder,
		cfg:        cfg,
		leaseOwner: rand.Text(),
		leaseTTL:   embedLeaseTTL,
	}, nil
}

func (v *VectorIndex) Embedder() Embedder {
	if v == nil {
		return nil
	}
	return v.embedder
}

func (v *VectorIndex) DimensionMismatch() (bool, string) {
	if v == nil || v.embedder == nil {
		return false, ""
	}

	metaProvider, err := v.db.GetMeta(metaEmbedProvider)
	if err != nil {
		return true, fmt.Sprintf("read %s metadata: %v", metaEmbedProvider, err)
	}
	metaModel, err := v.db.GetMeta(metaEmbedModel)
	if err != nil {
		return true, fmt.Sprintf("read %s metadata: %v", metaEmbedModel, err)
	}
	metaDimsStr, err := v.db.GetMeta(metaEmbedDims)
	if err != nil {
		return true, fmt.Sprintf("read %s metadata: %v", metaEmbedDims, err)
	}

	if metaProvider != "" && metaProvider != v.embedder.Provider() {
		return true, fmt.Sprintf("embedding provider mismatch: index=%q, configured=%q (run reindex --embeddings)", metaProvider, v.embedder.Provider())
	}
	if metaModel != "" && metaModel != v.embedder.Model() {
		return true, fmt.Sprintf("embedding model mismatch: index=%q, configured=%q (run reindex --embeddings)", metaModel, v.embedder.Model())
	}

	v.mu.RLock()
	observedDims := v.observedDims
	blobDims := v.blobDims
	v.mu.RUnlock()

	var minLen, maxLen sql.NullInt64
	if err := v.db.SQL().QueryRow(`SELECT MIN(LENGTH(embedding)), MAX(LENGTH(embedding)) FROM chunks WHERE embedding IS NOT NULL`).Scan(&minLen, &maxLen); err != nil {
		return true, fmt.Sprintf("inspect stored embeddings: %v", err)
	}

	storedDims := 0
	if minLen.Valid && maxLen.Valid {
		if minLen.Int64 <= 0 || minLen.Int64%4 != 0 || maxLen.Int64%4 != 0 {
			return true, fmt.Sprintf("corrupted embedding blob byte lengths [%d, %d] (run reindex --embeddings)", minLen.Int64, maxLen.Int64)
		}
		minDims := int(minLen.Int64 / 4)
		maxDims := int(maxLen.Int64 / 4)
		if minDims != maxDims {
			return true, fmt.Sprintf("mixed embedding blob dimensions in index: %d and %d (run reindex --embeddings)", minDims, maxDims)
		}
		storedDims = minDims
	}

	if metaDimsStr != "" {
		metaDims, convErr := strconv.Atoi(metaDimsStr)
		if convErr != nil || metaDims <= 0 {
			return true, fmt.Sprintf("invalid index embedding dimensions metadata %q (run reindex --embeddings)", metaDimsStr)
		}
		if v.cfg.Dimensions > 0 && metaDims != v.cfg.Dimensions {
			return true, fmt.Sprintf("embedding dimension mismatch: index=%d, configured=%d (run reindex --embeddings)", metaDims, v.cfg.Dimensions)
		}
		if observedDims > 0 && observedDims != metaDims {
			return true, fmt.Sprintf("embedding dimension mismatch: index=%d, embedder=%d (run reindex --embeddings)", metaDims, observedDims)
		}
		if storedDims > 0 && storedDims != metaDims {
			return true, fmt.Sprintf("embedding blob dimension mismatch: index=%d, stored=%d (run reindex --embeddings)", metaDims, storedDims)
		}
		if blobDims > 0 && blobDims != metaDims {
			return true, fmt.Sprintf("embedding blob dimension mismatch: index=%d, stored=%d (run reindex --embeddings)", metaDims, blobDims)
		}
	} else {
		effectiveStored := storedDims
		if effectiveStored == 0 {
			effectiveStored = blobDims
		}
		if v.cfg.Dimensions > 0 && effectiveStored > 0 && v.cfg.Dimensions != effectiveStored {
			return true, fmt.Sprintf("embedding dimension mismatch: stored=%d, configured=%d (run reindex --embeddings)", effectiveStored, v.cfg.Dimensions)
		}
		if observedDims > 0 && effectiveStored > 0 && observedDims != effectiveStored {
			return true, fmt.Sprintf("embedding dimension mismatch: stored=%d, embedder=%d (run reindex --embeddings)", effectiveStored, observedDims)
		}
	}

	return false, ""
}

func (v *VectorIndex) Load(ctx context.Context) error {
	if v == nil {
		return errors.New("vector index is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	metaDimsStr, err := v.db.GetMeta(metaEmbedDims)
	if err != nil {
		return err
	}
	metaDims := 0
	if metaDimsStr != "" {
		if parsed, convErr := strconv.Atoi(metaDimsStr); convErr == nil && parsed > 0 {
			metaDims = parsed
		}
	}

	rows, err := v.db.SQL().QueryContext(ctx, `
		SELECT id, note_path, raw_text, start_line, embedding
		FROM chunks
		WHERE embedding IS NOT NULL
		ORDER BY id ASC
	`)
	if err != nil {
		return fmt.Errorf("load embeddings: %w", err)
	}
	defer rows.Close()

	var (
		entries  []vecEntry
		vectors  []float32
		dims     = metaDims
		blobDims int
	)

	for rows.Next() {
		var (
			id        int64
			notePath  string
			rawText   string
			startLine int
			blob      []byte
		)
		if err := rows.Scan(&id, &notePath, &rawText, &startLine, &blob); err != nil {
			return fmt.Errorf("scan embedding chunk: %w", err)
		}
		vec, decErr := decodeVector(blob)
		if decErr != nil {
			continue
		}
		if metaDims > 0 && len(vec) != metaDims {
			if blobDims == 0 {
				blobDims = len(vec)
			}
			continue
		}
		if dims == 0 {
			dims = len(vec)
		}
		if len(vec) != dims {
			if blobDims == 0 {
				blobDims = len(vec)
			}
			continue
		}
		normed := normalizeVec(vec)
		offset := len(vectors)
		vectors = append(vectors, normed...)
		entries = append(entries, vecEntry{
			chunkID:   id,
			notePath:  notePath,
			rawText:   rawText,
			startLine: startLine,
			offset:    offset,
		})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate embedding chunks: %w", err)
	}
	if blobDims == 0 && dims > 0 && len(entries) > 0 {
		blobDims = dims
	}

	v.mu.Lock()
	v.vectors = vectors
	v.entries = entries
	v.dims = dims
	v.blobDims = blobDims
	v.loaded = true
	v.mu.Unlock()
	return nil
}

func (v *VectorIndex) EmbedPending(ctx context.Context) (embedded int, skippedPrivate int, err error) {
	if v == nil {
		return 0, 0, errors.New("vector index is nil")
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	return v.embedPendingLocked(ctx)
}

func (v *VectorIndex) embedPendingLocked(ctx context.Context) (embedded int, skippedPrivate int, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if v.embedder == nil {
		return 0, 0, nil
	}
	if mismatch, diag := v.DimensionMismatch(); mismatch {
		return 0, 0, fmt.Errorf("refusing to embed pending chunks: %s", diag)
	}

	metaDims, existingBlobDims, err := v.currentExpectedDims(ctx)
	if err != nil {
		return 0, 0, err
	}

	var hasPending bool
	if err := v.db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunks WHERE embedding IS NULL)`).Scan(&hasPending); err != nil {
		return 0, 0, fmt.Errorf("check pending chunks: %w", err)
	}
	if !hasPending {
		if v.isLoaded() {
			// Refresh in-memory vectors so deleted notes or private transitions evict stale entries.
			if err := v.Load(ctx); err != nil {
				return 0, 0, err
			}
		}
		return 0, 0, nil
	}

	// Only one process sharing this index embeds at a time; others would repeat the same provider calls.
	acquired, err := v.renewEmbedLease(ctx, v.db.SQL())
	if err != nil {
		return 0, 0, err
	}
	if !acquired {
		return 0, 0, ErrEmbedBusy
	}
	defer v.releaseEmbedLease(context.WithoutCancel(ctx))

	rows, err := v.db.SQL().QueryContext(ctx, `
		SELECT c.id, c.raw_text, c.embed_text, n.visibility
		FROM chunks c
		JOIN notes n ON n.path = c.note_path
		WHERE c.embedding IS NULL
		ORDER BY c.id ASC
	`)
	if err != nil {
		return 0, 0, fmt.Errorf("query pending chunks: %w", err)
	}
	defer rows.Close()

	var pending []pendingChunk
	isLocal := v.embedder.IsLocal()
	for rows.Next() {
		var (
			id         int64
			rawText    string
			embedText  string
			visibility string
		)
		if err := rows.Scan(&id, &rawText, &embedText, &visibility); err != nil {
			return 0, 0, fmt.Errorf("scan pending chunk: %w", err)
		}
		// Never send private notes (including sensitive-directory notes) to a remote provider.
		if !isLocal && strings.EqualFold(strings.TrimSpace(visibility), "private") {
			skippedPrivate++
			continue
		}
		text := strings.TrimSpace(embedText)
		if text == "" {
			text = strings.TrimSpace(rawText)
		}
		if text == "" {
			continue
		}
		pending = append(pending, pendingChunk{id: id, text: text})
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("iterate pending chunks: %w", err)
	}
	if len(pending) == 0 {
		if v.isLoaded() {
			// Refresh in-memory vectors so deleted notes or private transitions evict stale entries.
			if err := v.Load(ctx); err != nil {
				return 0, skippedPrivate, err
			}
		}
		return 0, skippedPrivate, nil
	}

	expectedDims := metaDims
	if expectedDims == 0 {
		expectedDims = existingBlobDims
	}
	if expectedDims == 0 && v.cfg.Dimensions > 0 {
		expectedDims = v.cfg.Dimensions
	}

	// Commit after every group of concurrent batches so progress survives interruption
	// and a failing batch only loses its own group.
	groupSize := max(1, v.cfg.BatchSize) * max(1, v.cfg.Concurrency)
	var lastGroup time.Duration
	for start := 0; start < len(pending); start += groupSize {
		err := v.throttle(ctx, lastGroup)
		if err == nil {
			group := pending[start:min(start+groupSize, len(pending))]
			groupStart := time.Now()
			var stored, dims int
			stored, dims, err = v.embedAndStoreGroup(ctx, group, expectedDims)
			lastGroup = time.Since(groupStart)
			embedded += stored
			if err == nil {
				expectedDims = dims
			}
		}
		if err != nil {
			if embedded > 0 {
				if loadErr := v.Load(context.WithoutCancel(ctx)); loadErr != nil {
					err = errors.Join(err, loadErr)
				}
			}
			return embedded, skippedPrivate, err
		}
	}

	if err := v.Load(ctx); err != nil {
		return embedded, skippedPrivate, err
	}
	return embedded, skippedPrivate, nil
}

type pendingChunk struct {
	id   int64
	text string
}

// throttle pauses after a group that took busy so embedding uses at most MaxBusyPercent of wall time.
func (v *VectorIndex) throttle(ctx context.Context, busy time.Duration) error {
	p := v.cfg.MaxBusyPercent
	if busy <= 0 || p <= 0 || p >= 100 {
		return nil
	}
	remaining := busy * time.Duration(100-p) / time.Duration(p)
	step := max(time.Millisecond, v.effectiveLeaseTTL()/2)
	for remaining > 0 {
		wait := min(remaining, step)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		remaining -= wait
		if remaining > 0 {
			owner, err := v.extendEmbedLease(ctx, v.db.SQL())
			if err != nil {
				return err
			}
			if !owner {
				return ErrEmbedBusy
			}
		}
	}
	return nil
}

// embedAndStoreGroup embeds group with the configured batch size and concurrency and commits the
// vectors in one transaction. It returns the number of stored chunks and the vector dimension.
func (v *VectorIndex) embedAndStoreGroup(ctx context.Context, group []pendingChunk, expectedDims int) (stored int, dims int, err error) {
	batchSize := max(1, v.cfg.BatchSize)
	var batches [][]pendingChunk
	for i := 0; i < len(group); i += batchSize {
		end := min(i+batchSize, len(group))
		batches = append(batches, group[i:end])
	}

	type batchResult struct {
		chunks []pendingChunk
		vecs   [][]float32
	}

	results := make([]batchResult, len(batches))
	batchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// A group holds at most Concurrency batches, so every batch runs in parallel.
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)

	for bi, batch := range batches {
		wg.Go(func() {
			texts := make([]string, len(batch))
			for i, c := range batch {
				texts[i] = c.text
			}
			vecs, embedErr := v.embedder.Embed(batchCtx, texts)
			if embedErr != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = embedErr
					cancel()
				}
				errMu.Unlock()
				return
			}
			if len(vecs) != len(batch) {
				errMu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("embedder returned %d vectors for %d texts", len(vecs), len(batch))
					cancel()
				}
				errMu.Unlock()
				return
			}
			results[bi] = batchResult{chunks: batch, vecs: vecs}
		})
	}
	wg.Wait()

	if firstErr != nil {
		return 0, 0, firstErr
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}

	actualDims := 0
	for _, res := range results {
		for _, vec := range res.vecs {
			if len(vec) == 0 {
				return 0, 0, errors.New("embedder returned empty vector")
			}
			if actualDims == 0 {
				actualDims = len(vec)
			} else if len(vec) != actualDims {
				return 0, 0, fmt.Errorf("inconsistent vector dimensions in batch: got %d and %d", actualDims, len(vec))
			}
			if expectedDims > 0 && len(vec) != expectedDims {
				v.mu.Lock()
				v.observedDims = len(vec)
				v.mu.Unlock()
				return 0, 0, fmt.Errorf("embedding dimension mismatch: expected %d, embedder returned %d", expectedDims, len(vec))
			}
		}
	}

	tx, err := v.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("begin embed tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Fail closed if the lease was released or taken over while embedding this group.
	owner, err := v.extendEmbedLease(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	if !owner {
		return 0, 0, ErrEmbedBusy
	}

	stmt, err := tx.PrepareContext(ctx, `UPDATE chunks SET embedding = ? WHERE id = ?`)
	if err != nil {
		return 0, 0, fmt.Errorf("prepare chunk update: %w", err)
	}
	defer stmt.Close()

	for _, res := range results {
		for i, ch := range res.chunks {
			blob := encodeVector(normalizeVec(res.vecs[i]))
			if _, err := stmt.ExecContext(ctx, blob, ch.id); err != nil {
				return 0, 0, fmt.Errorf("store embedding for chunk %d: %w", ch.id, err)
			}
			stored++
		}
	}

	if err := setMetaTx(ctx, tx, metaEmbedProvider, v.embedder.Provider()); err != nil {
		return 0, 0, err
	}
	if err := setMetaTx(ctx, tx, metaEmbedModel, v.embedder.Model()); err != nil {
		return 0, 0, err
	}
	if err := setMetaTx(ctx, tx, metaEmbedDims, strconv.Itoa(actualDims)); err != nil {
		return 0, 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit embed tx: %w", err)
	}
	committed = true
	return stored, actualDims, nil
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (v *VectorIndex) effectiveLeaseTTL() time.Duration {
	if v.leaseTTL > 0 {
		return v.leaseTTL
	}
	return embedLeaseTTL
}

// renewEmbedLease takes or extends the embedding lease when it is free, expired, or already ours.
// It reports whether this VectorIndex holds the lease afterwards.
func (v *VectorIndex) renewEmbedLease(ctx context.Context, exec sqlExecer) (bool, error) {
	now := time.Now()
	value := strconv.FormatInt(now.Add(v.effectiveLeaseTTL()).UnixMilli(), 10) + ":" + v.leaseOwner
	res, err := exec.ExecContext(ctx, `
		INSERT INTO meta(key, value) VALUES(?1, ?2)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
		WHERE CAST(substr(meta.value, 1, instr(meta.value, ':') - 1) AS INTEGER) < ?3
		   OR substr(meta.value, instr(meta.value, ':') + 1) = ?4
	`, metaEmbedLease, value, now.UnixMilli(), v.leaseOwner)
	if err != nil {
		return false, fmt.Errorf("acquire embed lease: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("acquire embed lease: %w", err)
	}
	return n > 0, nil
}

// extendEmbedLease extends an already-held lease without re-acquiring a released or expired one.
func (v *VectorIndex) extendEmbedLease(ctx context.Context, exec sqlExecer) (bool, error) {
	value := strconv.FormatInt(time.Now().Add(v.effectiveLeaseTTL()).UnixMilli(), 10) + ":" + v.leaseOwner
	res, err := exec.ExecContext(ctx, `
		UPDATE meta SET value = ?1
		WHERE key = ?2 AND substr(value, instr(value, ':') + 1) = ?3
	`, value, metaEmbedLease, v.leaseOwner)
	if err != nil {
		return false, fmt.Errorf("extend embed lease: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("extend embed lease: %w", err)
	}
	return n > 0, nil
}

func (v *VectorIndex) releaseEmbedLease(ctx context.Context) {
	_, _ = v.db.SQL().ExecContext(ctx,
		`DELETE FROM meta WHERE key = ? AND substr(value, instr(value, ':') + 1) = ?`,
		metaEmbedLease, v.leaseOwner)
}

func (v *VectorIndex) ReindexAll(ctx context.Context) error {
	if v == nil {
		return errors.New("vector index is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.embedder == nil {
		return errors.New("cannot reindex embeddings: no embedder configured")
	}

	v.writeMu.Lock()
	defer v.writeMu.Unlock()

	tx, err := v.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reindex tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Never clear vectors while another process is embedding; it would write them straight back.
	acquired, err := v.renewEmbedLease(ctx, tx)
	if err != nil {
		return err
	}
	if !acquired {
		return ErrEmbedBusy
	}

	if _, err := tx.ExecContext(ctx, `UPDATE chunks SET embedding = NULL`); err != nil {
		return fmt.Errorf("clear chunk embeddings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key IN (?, ?, ?)`, metaEmbedProvider, metaEmbedModel, metaEmbedDims); err != nil {
		return fmt.Errorf("clear embedding meta: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reindex clear tx: %w", err)
	}
	committed = true
	defer v.releaseEmbedLease(context.WithoutCancel(ctx))

	v.mu.Lock()
	v.vectors = nil
	v.entries = nil
	v.dims = 0
	v.observedDims = 0
	v.blobDims = 0
	v.loaded = true
	v.mu.Unlock()

	_, _, err = v.embedPendingLocked(ctx)
	return err
}

func (v *VectorIndex) Search(ctx context.Context, queryVec []float32, limit int) []VecHit {
	if v == nil || len(queryVec) == 0 || ctx.Err() != nil {
		return nil
	}

	v.mu.RLock()
	loaded := v.loaded
	v.mu.RUnlock()
	if !loaded {
		if err := v.Load(ctx); err != nil {
			return nil
		}
	}

	qNorm := normalizeVec(queryVec)
	if isZeroVec(qNorm) {
		return nil
	}

	v.mu.RLock()
	dims := v.dims
	if dims == 0 || len(qNorm) != dims || len(v.entries) == 0 {
		v.mu.RUnlock()
		return nil
	}

	bestByPath := make(map[string]VecHit)
	for _, e := range v.entries {
		score := dotProduct(qNorm, v.vectors[e.offset:e.offset+dims])
		if score <= 0 {
			continue
		}
		// Aggregate chunk scores per note by max so long multi-chunk notes are not inflated or diluted.
		prev, seen := bestByPath[e.notePath]
		if !seen || score > prev.Score {
			bestByPath[e.notePath] = VecHit{
				Path:      e.notePath,
				Score:     score,
				ChunkText: e.rawText,
				StartLine: e.startLine,
			}
		}
	}
	v.mu.RUnlock()

	out := make([]VecHit, 0, len(bestByPath))
	for _, h := range bestByPath {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b VecHit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

type SimilarPair struct {
	PathA string  `json:"path_a"`
	PathB string  `json:"path_b"`
	Score float64 `json:"score"`
}

const maxSimilarEntries = 8000

// SimilarPairs returns distinct note pairs whose maximum chunk cosine similarity
// meets threshold, sorted descending by score. Returns nil when vectors are not loaded.
func (v *VectorIndex) SimilarPairs(ctx context.Context, threshold float64, maxPairs int) []SimilarPair {
	if v == nil || ctx.Err() != nil {
		return nil
	}
	v.mu.RLock()
	if !v.loaded || v.dims == 0 || len(v.entries) < 2 || len(v.entries) > maxSimilarEntries {
		v.mu.RUnlock()
		return nil
	}
	dims := v.dims
	entries := make([]vecEntry, len(v.entries))
	copy(entries, v.entries)
	vecs := make([]float32, len(v.vectors))
	copy(vecs, v.vectors)
	v.mu.RUnlock()

	best := make(map[[2]string]float64)
	for i := 0; i < len(entries); i++ {
		if ctx.Err() != nil {
			return nil
		}
		ei := entries[i]
		vi := vecs[ei.offset : ei.offset+dims]
		for j := i + 1; j < len(entries); j++ {
			ej := entries[j]
			if ei.notePath == ej.notePath {
				continue
			}
			score := dotProduct(vi, vecs[ej.offset:ej.offset+dims])
			if score < threshold {
				continue
			}
			a, b := ei.notePath, ej.notePath
			if a > b {
				a, b = b, a
			}
			key := [2]string{a, b}
			if prev, ok := best[key]; !ok || score > prev {
				best[key] = score
			}
		}
	}

	if len(best) == 0 {
		return nil
	}
	out := make([]SimilarPair, 0, len(best))
	for key, score := range best {
		out = append(out, SimilarPair{
			PathA: key[0],
			PathB: key[1],
			Score: score,
		})
	}
	slices.SortFunc(out, func(a, b SimilarPair) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		if c := strings.Compare(a.PathA, b.PathA); c != 0 {
			return c
		}
		return strings.Compare(a.PathB, b.PathB)
	})
	if maxPairs > 0 && len(out) > maxPairs {
		out = out[:maxPairs]
	}
	return out
}

func (v *VectorIndex) embedQuery(ctx context.Context, text string) ([]float32, error) {
	if v == nil || v.embedder == nil {
		return nil, errors.New("no embedder configured")
	}
	vecs, err := v.embedder.Embed(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	if len(vecs) != 1 || len(vecs[0]) == 0 {
		return nil, errors.New("embedder returned empty query vector")
	}
	qVec := vecs[0]

	v.mu.RLock()
	dims := v.dims
	v.mu.RUnlock()
	if !v.isLoaded() {
		_ = v.Load(ctx)
		v.mu.RLock()
		dims = v.dims
		v.mu.RUnlock()
	}

	metaDims, _, err := v.currentExpectedDims(ctx)
	if err == nil && metaDims > 0 && len(qVec) != metaDims {
		v.mu.Lock()
		v.observedDims = len(qVec)
		v.mu.Unlock()
		return nil, fmt.Errorf("query embedding dimension mismatch: index=%d, embedder=%d", metaDims, len(qVec))
	}
	if dims > 0 && len(qVec) != dims {
		v.mu.Lock()
		v.observedDims = len(qVec)
		v.mu.Unlock()
		return nil, fmt.Errorf("query embedding dimension mismatch: index=%d, embedder=%d", dims, len(qVec))
	}
	return qVec, nil
}

func (v *VectorIndex) isLoaded() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.loaded
}

func (v *VectorIndex) currentExpectedDims(ctx context.Context) (metaDims int, blobDims int, err error) {
	metaDimsStr, err := v.db.GetMeta(metaEmbedDims)
	if err != nil {
		return 0, 0, err
	}
	if metaDimsStr != "" {
		parsed, convErr := strconv.Atoi(metaDimsStr)
		if convErr != nil || parsed <= 0 {
			return 0, 0, fmt.Errorf("invalid %s metadata %q", metaEmbedDims, metaDimsStr)
		}
		metaDims = parsed
	}

	var rawLen sql.NullInt64
	if err := v.db.SQL().QueryRowContext(ctx, `SELECT LENGTH(embedding) FROM chunks WHERE embedding IS NOT NULL LIMIT 1`).Scan(&rawLen); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("inspect existing embedding blob: %w", err)
	}
	if rawLen.Valid && rawLen.Int64 > 0 && rawLen.Int64%4 == 0 {
		blobDims = int(rawLen.Int64 / 4)
	}
	return metaDims, blobDims, nil
}

func setMetaTx(ctx context.Context, tx *sql.Tx, key, val string) error {
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, val,
	); err != nil {
		return fmt.Errorf("set meta %q: %w", key, err)
	}
	return nil
}

func normalizeVec(v []float32) []float32 {
	if len(v) == 0 {
		return nil
	}
	var sumSq float64
	for _, x := range v {
		sumSq += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if sumSq == 0 {
		return out
	}
	invNorm := 1.0 / math.Sqrt(sumSq)
	for i, x := range v {
		out[i] = float32(float64(x) * invNorm)
	}
	return out
}

func isZeroVec(v []float32) bool {
	for _, x := range v {
		if x != 0 {
			return false
		}
	}
	return true
}

func dotProduct(a, b []float32) float64 {
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

func encodeVector(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

func decodeVector(b []byte) ([]float32, error) {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil, fmt.Errorf("invalid vector blob length %d", len(b))
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out, nil
}
