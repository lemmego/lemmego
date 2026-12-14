package typesense

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"lemmego.org/search"
)

const (
	defaultTimeout        = 30 * time.Second
	maxSemanticCandidates = 1000
)

// Engine searches and indexes Typesense collections.
type Engine struct {
	host      string
	searchKey string
	writeKey  string
	prefix    string
	client    *http.Client
	schemas   map[string]map[string]any
}

// New creates a Typesense engine after validating its endpoint and prefix.
func New(cfg search.TypesenseConfig, prefix string) (*Engine, error) {
	base, err := validateHost(cfg.Host)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.SearchAPIKey) == "" {
		return nil, fmt.Errorf("typesense: a scoped search API key is required")
	}
	if prefix != "" {
		if err := search.ValidKey(prefix); err != nil {
			return nil, fmt.Errorf("typesense: invalid collection prefix %q: %w", prefix, err)
		}
	}
	schemas := make(map[string]map[string]any, len(cfg.Collections))
	for collection, raw := range cfg.Collections {
		if err := search.ValidKey(collection); err != nil {
			return nil, fmt.Errorf("typesense: invalid collection %q: %w", collection, err)
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil || schema == nil {
			return nil, fmt.Errorf("typesense: the schema for %q must be a JSON object", collection)
		}
		if _, ok := schema["fields"].([]any); !ok {
			return nil, fmt.Errorf("typesense: the schema for %q has no fields", collection)
		}
		schemas[collection] = schema
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Engine{
		host:      base,
		searchKey: cfg.SearchAPIKey,
		writeKey:  cfg.WriteAPIKey,
		prefix:    prefix,
		client:    &http.Client{Timeout: timeout},
		schemas:   schemas,
	}, nil
}

func init() {
	search.Register(Name, func(ctx context.Context, cfg *search.Config) (search.Engine, error) {
		engine, err := New(cfg.Typesense, cfg.Prefix)
		if err != nil {
			return nil, err
		}
		if err := engine.Ping(ctx); err != nil {
			return nil, fmt.Errorf("cannot reach %s: %w", cfg.Typesense.Host, err)
		}
		return engine, nil
	})
}

// Name reports the configured engine name.
func (e *Engine) Name() string { return Name }

// Capabilities reports the operations Typesense supports through this adapter.
func (e *Engine) Capabilities() search.Capabilities {
	return search.Capabilities{
		FilterVisibility: true,
		ExactTotals:      true,
		OffsetPaging:     true,
		Prefix:           true,
		Highlighting:     true,
		Filters:          true,
	}
}

// Supports verifies a source can be searched without weakening its visibility rule.
func (e *Engine) Supports(src search.Source) error {
	source, ok := src.(Source)
	if !ok {
		return fmt.Errorf("%w: typesense needs a typesense.Source, got %T",
			search.ErrSourceMismatch, src)
	}
	if err := source.validate(); err != nil {
		return err
	}
	visibility := source.Visibility()
	if !visibility.Declared() {
		return fmt.Errorf("%w: %q", search.ErrNoVisibility, source.Collection)
	}
	if visibility.Filter == "" && !visibility.AtIndexTime {
		return fmt.Errorf("%w: %q needs a Typesense filter or an index-time visibility rule",
			search.ErrVisibilityUnenforceable, source.Collection)
	}
	for _, field := range []string{source.OwnerAttribute, source.PublicAttribute} {
		if field != "" && !contains(source.Filterable, field) {
			return fmt.Errorf("%w: visibility field %q must be filterable in %q",
				search.ErrBadFilter, field, source.Collection)
		}
	}
	return nil
}

// Ping checks whether the configured Typesense endpoint is reachable.
func (e *Engine) Ping(ctx context.Context) error {
	var status struct {
		Ok bool `json:"ok"`
	}
	return e.do(ctx, e.searchKey, http.MethodGet, "/health", nil, &status)
}

// MultiSearch batches typed requests into one Typesense multi-search call.
func (e *Engine) MultiSearch(ctx context.Context, reqs []search.SearchRequest) ([]search.SearchResult, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	results := make([]search.SearchResult, len(reqs))
	searches := make([]map[string]any, 0, len(reqs))
	indexes := make([]int, 0, len(reqs))
	for i, req := range reqs {
		source, err := e.source(req.Source)
		if err != nil {
			return nil, err
		}
		if req.Limit < 1 || req.Limit > search.MaxPerSource || req.Offset < 0 {
			return nil, fmt.Errorf("typesense: invalid limit %d or offset %d", req.Limit, req.Offset)
		}
		filter, none, err := source.filter(req.Viewer, req.Filters)
		if err != nil {
			return nil, err
		}
		if none {
			results[i] = search.SearchResult{Hits: []search.RawHit{}}
			continue
		}
		query := map[string]any{
			"collection":          e.name(source.Collection),
			"q":                   req.Text,
			"query_by":            strings.Join(source.queryFields(), ","),
			"limit":               req.Limit,
			"offset":              req.Offset,
			"prefix":              req.Prefix,
			"highlight_start_tag": search.HighlightPreTag,
			"highlight_end_tag":   search.HighlightPostTag,
		}
		if filter != "" {
			query["filter_by"] = filter
		}
		if len(source.Snippet) > 0 {
			query["highlight_fields"] = strings.Join(source.Snippet, ",")
		}
		if fields := source.returnedFields(); len(fields) > 0 {
			query["include_fields"] = strings.Join(fields, ",")
		}
		searches = append(searches, query)
		indexes = append(indexes, i)
	}
	if len(searches) == 0 {
		return results, nil
	}

	var answer struct {
		Results []apiResult `json:"results"`
	}
	if err := e.do(ctx, e.searchKey, http.MethodPost, "/multi_search", map[string]any{"searches": searches}, &answer); err != nil {
		return nil, err
	}
	if len(answer.Results) != len(searches) {
		return nil, fmt.Errorf("%w: asked Typesense for %d results and got %d",
			search.ErrEngineContract, len(searches), len(answer.Results))
	}
	for n, result := range answer.Results {
		source := reqs[indexes[n]].Source.(Source)
		results[indexes[n]] = mapResult(source, result)
		results[indexes[n]].More = hasMore(reqs[indexes[n]].Offset, len(results[indexes[n]].Hits), result.Found)
	}
	return results, nil
}

// SemanticSearch performs nearest-neighbor retrieval through an auto-embedding field.
func (e *Engine) SemanticSearch(ctx context.Context, req search.SearchRequest) (search.SemanticResult, error) {
	source, err := e.source(req.Source)
	if err != nil {
		return search.SemanticResult{}, err
	}
	if source.VectorField == "" {
		return search.SemanticResult{}, fmt.Errorf("typesense: %q has no VectorField", source.Collection)
	}
	if req.Limit < 1 || req.Limit > search.MaxPerSource || req.Offset < 0 || req.Offset >= maxSemanticCandidates ||
		req.Limit > maxSemanticCandidates-req.Offset {
		return search.SemanticResult{}, fmt.Errorf("typesense: semantic page must fit within the first %d candidates", maxSemanticCandidates)
	}
	candidates := req.Offset + req.Limit
	if candidates < 100 {
		candidates = 100
	}
	filter, none, err := source.filter(req.Viewer, req.Filters)
	if err != nil {
		return search.SemanticResult{}, err
	}
	if none {
		return search.SemanticResult{Hits: []search.SemanticHit{}}, nil
	}
	query := map[string]any{
		"collection":          e.name(source.Collection),
		"q":                   req.Text,
		"query_by":            source.VectorField,
		"vector_query":        fmt.Sprintf("%s:([], k:%d)", source.VectorField, candidates),
		"limit":               req.Limit,
		"offset":              req.Offset,
		"highlight_start_tag": search.HighlightPreTag,
		"highlight_end_tag":   search.HighlightPostTag,
		"exclude_fields":      source.VectorField,
	}
	if filter != "" {
		query["filter_by"] = filter
	}
	if len(source.Snippet) > 0 {
		query["highlight_fields"] = strings.Join(source.Snippet, ",")
	}
	if fields := source.returnedFields(); len(fields) > 0 {
		query["include_fields"] = strings.Join(fields, ",")
	}
	var answer struct {
		Results []apiResult `json:"results"`
	}
	if err := e.do(ctx, e.searchKey, http.MethodPost, "/multi_search", map[string]any{"searches": []any{query}}, &answer); err != nil {
		return search.SemanticResult{}, err
	}
	if len(answer.Results) != 1 {
		return search.SemanticResult{}, fmt.Errorf("%w: semantic search expected one Typesense result and got %d",
			search.ErrEngineContract, len(answer.Results))
	}
	result := answer.Results[0]
	semantic := search.SemanticResult{Hits: make([]search.SemanticHit, 0, len(result.Hits))}
	for _, hit := range result.Hits {
		if hit.VectorDistance == nil {
			return search.SemanticResult{}, fmt.Errorf("%w: Typesense omitted vector_distance from a vector hit",
				search.ErrEngineContract)
		}
		semantic.Hits = append(semantic.Hits, search.SemanticHit{
			RawHit:   source.rawHit(hit),
			Distance: *hit.VectorDistance,
		})
	}
	semantic.More = req.Offset+len(semantic.Hits) < maxSemanticCandidates &&
		hasMore(req.Offset, len(semantic.Hits), result.Found)
	return semantic, nil
}

// HybridSearch combines the source's text fields with its auto-embedding field.
func (e *Engine) HybridSearch(ctx context.Context, req search.SearchRequest) (search.HybridResult, error) {
	source, err := e.source(req.Source)
	if err != nil {
		return search.HybridResult{}, err
	}
	if source.VectorField == "" {
		return search.HybridResult{}, fmt.Errorf("typesense: %q has no VectorField", source.Collection)
	}
	if req.Limit < 1 || req.Limit > search.MaxPerSource || req.Offset < 0 {
		return search.HybridResult{}, fmt.Errorf("typesense: invalid limit %d or offset %d", req.Limit, req.Offset)
	}
	filter, none, err := source.filter(req.Viewer, req.Filters)
	if err != nil {
		return search.HybridResult{}, err
	}
	if none {
		return search.HybridResult{Hits: []search.HybridHit{}}, nil
	}
	query := map[string]any{
		"collection":          e.name(source.Collection),
		"q":                   req.Text,
		"query_by":            strings.Join(source.queryFields(), ","),
		"limit":               req.Limit,
		"offset":              req.Offset,
		"prefix":              req.Prefix,
		"highlight_start_tag": search.HighlightPreTag,
		"highlight_end_tag":   search.HighlightPostTag,
		"exclude_fields":      source.VectorField,
	}
	if filter != "" {
		query["filter_by"] = filter
	}
	if len(source.Snippet) > 0 {
		query["highlight_fields"] = strings.Join(source.Snippet, ",")
	}
	if fields := source.returnedFields(); len(fields) > 0 {
		query["include_fields"] = strings.Join(fields, ",")
	}
	var answer struct {
		Results []apiResult `json:"results"`
	}
	if err := e.do(ctx, e.searchKey, http.MethodPost, "/multi_search", map[string]any{"searches": []any{query}}, &answer); err != nil {
		return search.HybridResult{}, err
	}
	if len(answer.Results) != 1 {
		return search.HybridResult{}, fmt.Errorf("%w: hybrid search expected one Typesense result and got %d",
			search.ErrEngineContract, len(answer.Results))
	}
	result := answer.Results[0]
	hybrid := search.HybridResult{Hits: make([]search.HybridHit, 0, len(result.Hits))}
	for _, hit := range result.Hits {
		hybrid.Hits = append(hybrid.Hits, search.HybridHit{
			RawHit: source.rawHit(hit), VectorDistance: hit.VectorDistance,
		})
	}
	hybrid.More = hasMore(req.Offset, len(hybrid.Hits), result.Found)
	return hybrid, nil
}

// Index writes complete documents using Typesense's bulk upsert endpoint.
func (e *Engine) Index(ctx context.Context, docs []search.Document) error {
	if e.writeKey == "" {
		return fmt.Errorf("%w: typesense indexing needs a write API key", search.ErrUnsupported)
	}
	byCollection := make(map[string][]search.Document)
	for _, doc := range docs {
		if err := search.ValidKey(doc.Index); err != nil {
			return fmt.Errorf("typesense: invalid collection %q: %w", doc.Index, err)
		}
		if err := search.ValidKey(doc.Key); err != nil {
			return fmt.Errorf("typesense: %w", err)
		}
		byCollection[doc.Index] = append(byCollection[doc.Index], doc)
	}
	for collection, batch := range byCollection {
		if err := e.importBatch(ctx, collection, batch); err != nil {
			return err
		}
	}
	return nil
}

// Unindex removes the given document ids from a collection.
func (e *Engine) Unindex(ctx context.Context, collection string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	if e.writeKey == "" {
		return fmt.Errorf("%w: typesense indexing needs a write API key", search.ErrUnsupported)
	}
	if err := search.ValidKey(collection); err != nil {
		return fmt.Errorf("typesense: invalid collection %q: %w", collection, err)
	}
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		if err := search.ValidKey(key); err != nil {
			return fmt.Errorf("typesense: %w", err)
		}
		values = append(values, "`"+key+"`")
	}
	query := url.Values{"filter_by": {"id:=[" + strings.Join(values, ",") + "]"}}
	return e.do(ctx, e.writeKey, http.MethodDelete,
		"/collections/"+e.name(collection)+"/documents?"+query.Encode(), nil, nil)
}

// Flush removes every document while preserving the collection schema.
func (e *Engine) Flush(ctx context.Context, collection string) error {
	if e.prefix == "" {
		return fmt.Errorf("%w: typesense flush requires a collection prefix", search.ErrUnsupported)
	}
	if e.writeKey == "" {
		return fmt.Errorf("%w: typesense indexing needs a write API key", search.ErrUnsupported)
	}
	if err := search.ValidKey(collection); err != nil {
		return fmt.Errorf("typesense: invalid collection %q: %w", collection, err)
	}
	return e.do(ctx, e.writeKey, http.MethodDelete,
		"/collections/"+e.name(collection)+"/documents?truncate=true", nil, nil)
}

// createCollection creates a collection from its configured schema. Another
// writer that created it first is not an error.
func (e *Engine) createCollection(ctx context.Context, collection string) error {
	schema := make(map[string]any, len(e.schemas[collection])+1)
	for key, value := range e.schemas[collection] {
		schema[key] = value
	}
	schema["name"] = e.name(collection)
	err := e.do(ctx, e.writeKey, http.MethodPost, "/collections", schema, nil)
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusConflict {
		return nil
	}
	if err != nil {
		return fmt.Errorf("typesense: create collection %s: %w", e.name(collection), err)
	}
	return nil
}

func (e *Engine) importBatch(ctx context.Context, collection string, docs []search.Document) error {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	for _, doc := range docs {
		payload := make(map[string]any, len(doc.Fields)+1)
		for field, value := range doc.Fields {
			if err := search.ValidField(field); err != nil {
				return fmt.Errorf("typesense: invalid document field %q: %w", field, err)
			}
			payload[field] = value
		}
		payload["id"] = doc.Key
		if err := encoder.Encode(payload); err != nil {
			return fmt.Errorf("typesense: encode document %q: %w", doc.Key, err)
		}
	}
	path := "/collections/" + e.name(collection) + "/documents/import?action=upsert"
	resp, err := e.request(ctx, e.writeKey, http.MethodPost, path, bytes.NewReader(body.Bytes()))
	if err != nil {
		return err
	}
	// A collection Typesense does not have yet is created from its schema,
	// and the batch sent again.
	if _, known := e.schemas[collection]; known && resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err := e.createCollection(ctx, collection); err != nil {
			return err
		}
		if resp, err = e.request(ctx, e.writeKey, http.MethodPost, path, bytes.NewReader(body.Bytes())); err != nil {
			return err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return responseError(resp.StatusCode, payload)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	line := 0
	for scanner.Scan() {
		line++
		var item struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return fmt.Errorf("typesense: decode import result %d: %w", line, err)
		}
		if !item.Success {
			return fmt.Errorf("typesense: import result %d failed: %s", line, item.Error)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("typesense: read import results: %w", err)
	}
	if line != len(docs) {
		return fmt.Errorf("%w: imported %d documents but Typesense reported %d results",
			search.ErrEngineContract, len(docs), line)
	}
	return nil
}

type apiResult struct {
	Found int      `json:"found"`
	Hits  []apiHit `json:"hits"`
}

type apiHit struct {
	Document   map[string]any `json:"document"`
	Highlights []struct {
		Field   string `json:"field"`
		Snippet string `json:"snippet"`
	} `json:"highlights"`
	TextMatch      float64  `json:"text_match"`
	VectorDistance *float64 `json:"vector_distance"`
}

func mapResult(source Source, result apiResult) search.SearchResult {
	out := search.SearchResult{
		Hits:  make([]search.RawHit, 0, len(result.Hits)),
		Total: result.Found,
	}
	for _, hit := range result.Hits {
		out.Hits = append(out.Hits, source.rawHit(hit))
	}
	if len(out.Hits) > 0 {
		out.More = result.Found > len(out.Hits)
	}
	return out
}

func (s Source) rawHit(hit apiHit) search.RawHit {
	keyField := s.Key
	if keyField == "" {
		keyField = "id"
	}
	key := stringField(hit.Document, keyField)
	var headline strings.Builder
	for _, field := range s.Snippet {
		for _, highlight := range hit.Highlights {
			if highlight.Field == field && highlight.Snippet != "" {
				if headline.Len() > 0 {
					headline.WriteString(" … ")
				}
				headline.WriteString(highlight.Snippet)
				break
			}
		}
	}
	id, _ := strconv.ParseInt(key, 10, 64)
	return search.RawHit{
		Key:      key,
		ID:       id,
		Title:    stringField(hit.Document, s.Title),
		Subtitle: stringField(hit.Document, s.Subtitle),
		URL:      stringField(hit.Document, s.URL),
		Headline: headline.String(),
		Rank:     hit.TextMatch,
	}
}

func stringField(document map[string]any, field string) string {
	if field == "" || document == nil {
		return ""
	}
	value, _ := document[field].(string)
	return value
}

func (s Source) returnedFields() []string {
	fields := []string{"id"}
	for _, field := range []string{s.Title, s.Subtitle, s.URL} {
		if field != "" && !contains(fields, field) {
			fields = append(fields, field)
		}
	}
	for _, field := range s.Snippet {
		if !contains(fields, field) {
			fields = append(fields, field)
		}
	}
	return fields
}

func (s Source) queryFields() []string {
	fields := append([]string(nil), s.QueryBy...)
	if s.VectorField != "" && !contains(fields, s.VectorField) {
		fields = append(fields, s.VectorField)
	}
	return fields
}

func (e *Engine) source(src search.Source) (Source, error) {
	if err := e.Supports(src); err != nil {
		return Source{}, err
	}
	return src.(Source), nil
}

func contains(fields []string, field string) bool {
	for _, candidate := range fields {
		if candidate == field {
			return true
		}
	}
	return false
}

func hasMore(offset, returned, total int) bool {
	return offset < total && returned < total-offset
}

func (e *Engine) name(collection string) string {
	if e.prefix == "" {
		return collection
	}
	return e.prefix + "_" + collection
}

func (e *Engine) do(ctx context.Context, key, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("typesense: encode request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	resp, err := e.request(ctx, key, method, path, reader)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return responseError(resp.StatusCode, payload)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("typesense: decode response: %w", err)
	}
	return nil
}

func (e *Engine) request(ctx context.Context, key, method, path string, body io.Reader) (*http.Response, error) {
	endpoint, err := e.endpoint(path)
	if err != nil {
		return nil, fmt.Errorf("typesense: build endpoint: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("typesense: build request: %w", err)
	}
	if body != nil {
		contentType := "application/json"
		if strings.Contains(path, "/documents/import") {
			contentType = "text/plain"
		}
		req.Header.Set("Content-Type", contentType)
	}
	if key != "" {
		req.Header.Set("X-TYPESENSE-API-KEY", key)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("typesense: %s %s: %w", method, path, err)
	}
	return resp, nil
}

func (e *Engine) endpoint(requestPath string) (string, error) {
	u, err := url.Parse(e.host)
	if err != nil {
		return "", err
	}
	route, err := url.Parse(requestPath)
	if err != nil {
		return "", err
	}
	u.Path = path.Join(u.Path, route.Path)
	u.RawPath = ""
	u.RawQuery = route.RawQuery
	return u.String(), nil
}

func responseError(status int, payload []byte) error {
	var body struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.Message == "" {
		body.Message = strings.TrimSpace(string(payload))
	}
	if body.Message == "" {
		body.Message = http.StatusText(status)
	}
	return &statusError{status: status, message: body.Message, code: body.Code}
}

// statusError is a response Typesense answered with something other than
// success, so a caller can tell a missing collection from a conflict.
type statusError struct {
	status        int
	message, code string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("typesense answered %d: %s (%s)", e.status, e.message, e.code)
}

func validateHost(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("typesense: invalid host URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("typesense: host must be an http(s) base URL without credentials, query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

var (
	_ search.Engine           = (*Engine)(nil)
	_ search.SemanticSearcher = (*Engine)(nil)
	_ search.HybridSearcher   = (*Engine)(nil)
	_ search.Indexer          = (*Engine)(nil)
)
