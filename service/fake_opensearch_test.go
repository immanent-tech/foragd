/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/immanent-tech/foragd/providers/opensearch"
	osdk "github.com/opensearch-project/opensearch-go/v5"
	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	"github.com/stretchr/testify/require"
)

// fakeOpenSearch is an in-memory stand-in for an OpenSearch cluster. It implements
// http.RoundTripper and is injected via opensearch.Config.Transport, so every request
// the service makes (_search, _search/scroll, _mget, _doc get, _delete_by_query,
// _bulk) is served from memory without a running cluster.
//
// Documents are stored as marshalled _source JSON keyed by canonical index name;
// runtime read/write aliases (e.g. "subscriptions__ro" when the client environment
// is empty) are mapped back to the canonical schema name.
type fakeOpenSearch struct {
	mu       sync.Mutex
	docs     map[string]map[string]json.RawMessage // canonical index -> doc ID -> _source
	requests []fakeRecordedRequest
	scrolls  int
}

// fakeRecordedRequest is a logged request, for assertions and debugging.
type fakeRecordedRequest struct {
	Method string
	Path   string
	Body   []byte
}

func newFakeOpenSearch() *fakeOpenSearch {
	return &fakeOpenSearch{docs: make(map[string]map[string]json.RawMessage)}
}

// newFakeOpenSearchClient builds an opensearch client whose transport is backed by
// fake, with node discovery and retries disabled.
func newFakeOpenSearchClient(t *testing.T, fake *fakeOpenSearch) *opensearch.Client {
	t.Helper()

	noDiscovery := false
	apiClient, err := opensearchapi.NewClient(opensearchapi.Config{
		Client: osdk.Config{
			Addresses:             []string{"http://opensearch.invalid:9200"},
			Transport:             fake,
			DisableRetry:          true,
			DiscoverNodesOnStart:  &noDiscovery,
			DiscoverNodesInterval: -1,
		},
	})
	require.NoError(t, err, "create opensearch api client")
	t.Cleanup(func() { _ = apiClient.Close() })

	return &opensearch.Client{Client: apiClient}
}

// seed stores doc (marshalled to JSON) as the _source of id under index.
func (f *fakeOpenSearch) seed(t *testing.T, index, id string, doc any) {
	t.Helper()

	data, err := json.Marshal(doc)
	require.NoError(t, err, "marshal seed doc")

	f.mu.Lock()
	defer f.mu.Unlock()

	name := canonicalIndex(index)
	idx, ok := f.docs[name]
	if !ok {
		idx = make(map[string]json.RawMessage)
		f.docs[name] = idx
	}
	idx[id] = data
}

// getDoc returns the stored _source for id under index, if present.
func (f *fakeOpenSearch) getDoc(index, id string) (json.RawMessage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	idx, ok := f.docs[canonicalIndex(index)]
	if !ok {
		return nil, false
	}
	src, ok := idx[id]
	return src, ok
}

// recordedRequests returns a copy of the request log.
func (f *fakeOpenSearch) recordedRequests() []fakeRecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRecordedRequest(nil), f.requests...)
}

// requestPaths returns the logged requests as "METHOD /path" strings.
func (f *fakeOpenSearch) requestPaths() []string {
	requests := f.recordedRequests()
	paths := make([]string, 0, len(requests))
	for _, r := range requests {
		paths = append(paths, r.Method+" "+r.Path)
	}
	return paths
}

// canonicalIndex maps runtime aliases back to canonical schema names. With an empty
// client environment, aliases look like "subscriptions__ro" / "subscriptions__rw".
func canonicalIndex(alias string) string {
	name := strings.TrimSuffix(alias, "_ro")
	name = strings.TrimSuffix(name, "_rw")
	name = strings.TrimSuffix(name, "_")
	return name
}

// RoundTrip implements http.RoundTripper.
func (f *fakeOpenSearch) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("fake opensearch: read request body: %w", err)
		}
		_ = req.Body.Close()
	}

	f.mu.Lock()
	f.requests = append(f.requests, fakeRecordedRequest{Method: req.Method, Path: req.URL.Path, Body: body})
	f.mu.Unlock()

	segments := strings.Split(strings.Trim(req.URL.Path, "/"), "/")

	var (
		status  int
		payload []byte
	)

	switch {
	case len(segments) == 1 && segments[0] == "_bulk":
		status, payload = f.handleBulk(body)
	case len(segments) == 2 && segments[0] == "_search" && segments[1] == "scroll":
		status, payload = f.handleScroll()
	case len(segments) == 2 && segments[1] == "_search":
		status, payload = f.handleSearch(segments[0], body, req.URL.Query().Has("scroll"))
	case len(segments) == 2 && segments[1] == "_mget":
		status, payload = f.handleMGet(segments[0], body)
	case len(segments) == 2 && segments[1] == "_delete_by_query":
		status, payload = f.handleDeleteByQuery(segments[0], body)
	case len(segments) == 2 && segments[1] == "_count":
		status, payload = f.handleCount()
	case len(segments) == 3 && segments[1] == "_doc":
		switch req.Method {
		case http.MethodGet, http.MethodHead:
			status, payload = f.handleGet(segments[0], segments[2])
		case http.MethodDelete:
			status, payload = f.handleDeleteDoc(segments[0], segments[2])
		default:
			// Index a document with an explicit ID (doc.Index and doc.Create use PUT).
			status, payload = f.handleIndexDoc(segments[0], segments[2], body)
		}
	case len(segments) == 3 && segments[1] == "_create":
		// doc.Create uses PUT /{index}/_create/{id} with the document as the body.
		status, payload = f.handleIndexDoc(segments[0], segments[2], body)
	case len(segments) == 3 && segments[1] == "_update":
		// doc.Update uses POST /{index}/_update/{id} with a {"doc": {...}} body.
		status, payload = f.handleUpdateDoc(segments[0], segments[2], body)
	case len(segments) == 2 && segments[1] == "_doc" &&
		(req.Method == http.MethodPost || req.Method == http.MethodPut):
		status, payload = f.handleIndexDoc(segments[0], "", body)
	default:
		status = http.StatusNotFound
		payload = []byte(fmt.Sprintf(
			`{"error":{"type":"resource_not_found_exception","reason":"fake opensearch: unhandled route %s %s"}}`,
			req.Method, req.URL.Path,
		))
	}

	return fakeJSONResponse(req, status, payload), nil
}

func fakeJSONResponse(req *http.Request, status int, payload []byte) *http.Response {
	return &http.Response{
		Status:           strconv.Itoa(status) + " " + http.StatusText(status),
		StatusCode:       status,
		Proto:            "HTTP/1.1",
		ProtoMajor:       1,
		ProtoMinor:       1,
		Header:           http.Header{"Content-Type": []string{"application/json"}},
		Body:             io.NopCloser(bytes.NewReader(payload)),
		ContentLength:    int64(len(payload)),
		Request:          req,
	}
}

func errorPayload(reason string) []byte {
	data, _ := json.Marshal(map[string]any{
		"error": map[string]any{"type": "fake_error", "reason": reason},
	})
	return data
}

// handleSearch evaluates the request query against every stored document in the
// index and returns the matches as hits. Documents are returned sorted by ID so
// tests are deterministic. When the request body carries a "size", the hit list
// is truncated to it while hits.total still reports the full match count. Terms
// aggregations declared in the body are computed over all matching documents
// (not just the returned hits) and included in an "aggregations" section.
func (f *fakeOpenSearch) handleSearch(index string, body []byte, withScroll bool) (int, []byte) {
	var req struct {
		Query        json.RawMessage `json:"query"`
		Size         *int            `json:"size"`
		Aggregations map[string]fakeTermsAggRequest `json:"aggregations"`
		Aggs         map[string]fakeTermsAggRequest `json:"aggs"`
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return http.StatusBadRequest, errorPayload("parse search body: " + err.Error())
		}
	}

	type searchHit struct {
		ID     string          `json:"_id"`
		Source json.RawMessage `json:"_source"`
	}

	f.mu.Lock()
	idx := f.docs[canonicalIndex(index)]
	hits := make([]searchHit, 0, len(idx))
	for id, src := range idx {
		if matchesQuery(req.Query, src) {
			hits = append(hits, searchHit{ID: id, Source: src})
		}
	}
	f.mu.Unlock()

	sort.Slice(hits, func(i, j int) bool { return hits[i].ID < hits[j].ID })

	returned := hits
	if req.Size != nil && *req.Size >= 0 && len(returned) > *req.Size {
		returned = returned[:*req.Size]
	}

	hitMaps := make([]map[string]any, 0, len(returned))
	for _, h := range returned {
		hitMaps = append(hitMaps, map[string]any{"_index": index, "_id": h.ID, "_source": h.Source})
	}

	resp := map[string]any{
		"took":      1,
		"timed_out": false,
		"_shards":   map[string]any{"total": 1, "successful": 1, "skipped": 0, "failed": 0},
		"hits": map[string]any{
			"total":     map[string]any{"value": len(hits), "relation": "eq"},
			"max_score": nil,
			"hits":      hitMaps,
		},
	}

	aggs := req.Aggregations
	if len(aggs) == 0 {
		aggs = req.Aggs
	}
	if len(aggs) > 0 {
		sources := make([]json.RawMessage, 0, len(hits))
		for _, h := range hits {
			sources = append(sources, h.Source)
		}
		aggResp := make(map[string]any, len(aggs))
		for name, agg := range aggs {
			if agg.Terms.Field == "" {
				continue
			}
			aggResp[name] = computeTermsAggregation(agg.Terms.Field, agg.Terms.Size, sources)
		}
		if len(aggResp) > 0 {
			resp["aggregations"] = aggResp
		}
	}

	if withScroll {
		f.mu.Lock()
		f.scrolls++
		resp["_scroll_id"] = fmt.Sprintf("fake-scroll-%d", f.scrolls)
		f.mu.Unlock()
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return http.StatusInternalServerError, errorPayload(err.Error())
	}
	return http.StatusOK, data
}

// fakeTermsAggRequest is the subset of a terms aggregation definition the fake
// understands.
type fakeTermsAggRequest struct {
	Terms struct {
		Field string `json:"field"`
		Size  int    `json:"size"`
	} `json:"terms"`
}

// computeTermsAggregation emulates a terms aggregation over the given document
// sources: each document's field value(s) are collected (array fields contribute
// once per element; missing fields are skipped) and bucketed by value. Buckets
// are sorted by doc count descending, then key ascending, and truncated to size
// (size <= 0 means no truncation).
func computeTermsAggregation(field string, size int, sources []json.RawMessage) map[string]any {
	counts := make(map[string]int)
	total := 0
	for _, src := range sources {
		value, ok := resolveField(src, field)
		if !ok {
			continue
		}
		if list, ok := value.([]any); ok {
			for _, item := range list {
				counts[stringify(item)]++
				total++
			}
			continue
		}
		counts[stringify(value)]++
		total++
	}

	type bucket struct {
		key   string
		count int
	}
	buckets := make([]bucket, 0, len(counts))
	for key, count := range counts {
		buckets = append(buckets, bucket{key: key, count: count})
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].count != buckets[j].count {
			return buckets[i].count > buckets[j].count
		}
		return buckets[i].key < buckets[j].key
	})
	if size > 0 && len(buckets) > size {
		buckets = buckets[:size]
	}

	bucketMaps := make([]map[string]any, 0, len(buckets))
	counted := 0
	for _, b := range buckets {
		bucketMaps = append(bucketMaps, map[string]any{"key": b.key, "doc_count": b.count})
		counted += b.count
	}

	return map[string]any{
		"doc_count_error_upper_bound": 0,
		"sum_other_doc_count":         total - counted,
		"buckets":                     bucketMaps,
	}
}

// handleScroll always returns an empty hit page, which terminates the SearchAll
// scroll loop after a single page.
func (f *fakeOpenSearch) handleScroll() (int, []byte) {
	f.mu.Lock()
	f.scrolls++
	scrollID := fmt.Sprintf("fake-scroll-%d", f.scrolls)
	f.mu.Unlock()

	resp := map[string]any{
		"_scroll_id": scrollID,
		"took":       1,
		"timed_out":  false,
		"_shards":    map[string]any{"total": 1, "successful": 1, "skipped": 0, "failed": 0},
		"hits": map[string]any{
			"total":     map[string]any{"value": 0, "relation": "eq"},
			"max_score": nil,
			"hits":      []map[string]any{},
		},
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return http.StatusInternalServerError, errorPayload(err.Error())
	}
	return http.StatusOK, data
}

func (f *fakeOpenSearch) handleMGet(index string, body []byte) (int, []byte) {
	var req struct {
		Docs []struct {
			ID string `json:"_id"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, errorPayload("parse mget body: " + err.Error())
	}

	docs := make([]map[string]any, 0, len(req.Docs))

	f.mu.Lock()
	idx := f.docs[canonicalIndex(index)]
	for _, d := range req.Docs {
		if src, ok := idx[d.ID]; ok {
			docs = append(docs, map[string]any{"_index": index, "_id": d.ID, "found": true, "_source": src})
		} else {
			docs = append(docs, map[string]any{"_index": index, "_id": d.ID, "found": false})
		}
	}
	f.mu.Unlock()

	data, err := json.Marshal(map[string]any{"docs": docs})
	if err != nil {
		return http.StatusInternalServerError, errorPayload(err.Error())
	}
	return http.StatusOK, data
}

func (f *fakeOpenSearch) handleGet(index, id string) (int, []byte) {
	f.mu.Lock()
	src, ok := f.docs[canonicalIndex(index)][id]
	f.mu.Unlock()

	if !ok {
		data, _ := json.Marshal(map[string]any{
			"_index": index,
			"_id":    id,
			"found":  false,
			"error": map[string]any{
				"type":   "resource_not_found_exception",
				"reason": "[not_found] exception",
			},
			"status": http.StatusNotFound,
		})
		return http.StatusNotFound, data
	}

	data, _ := json.Marshal(map[string]any{
		"_index":  index,
		"_id":     id,
		"found":   true,
		"_source": src,
	})
	return http.StatusOK, data
}

// handleIndexDoc stores the request body as the _source of id under index.
func (f *fakeOpenSearch) handleIndexDoc(index, id string, body []byte) (int, []byte) {
	if len(bytes.TrimSpace(body)) == 0 {
		return http.StatusBadRequest, errorPayload("index doc: empty body")
	}

	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return http.StatusBadRequest, errorPayload("index doc: " + err.Error())
	}

	f.mu.Lock()
	name := canonicalIndex(index)
	idx, ok := f.docs[name]
	if !ok {
		idx = make(map[string]json.RawMessage)
		f.docs[name] = idx
	}
	if id == "" {
		id = fmt.Sprintf("auto-%d", len(idx)+1)
	}
	idx[id] = json.RawMessage(body)
	f.mu.Unlock()

	data, _ := json.Marshal(map[string]any{
		"_index":   index,
		"_id":      id,
		"_version": 1,
		"result":   "updated",
		"_shards":  map[string]any{"total": 1, "successful": 1, "failed": 0},
	})
	return http.StatusOK, data
}

// handleDeleteDoc removes the document with the given ID, mirroring OpenSearch's
// DELETE /{index}/_doc/{id} response shapes.
func (f *fakeOpenSearch) handleDeleteDoc(index, id string) (int, []byte) {
	f.mu.Lock()
	idx := f.docs[canonicalIndex(index)]
	_, ok := idx[id]
	if ok {
		delete(idx, id)
	}
	f.mu.Unlock()

	if !ok {
		return http.StatusNotFound, errorPayload("delete doc: document missing")
	}

	data, _ := json.Marshal(map[string]any{
		"_index":  index,
		"_id":     id,
		"result":  "deleted",
		"_shards": map[string]any{"total": 1, "successful": 1, "failed": 0},
	})
	return http.StatusOK, data
}

// handleUpdateDoc applies a partial-update body ({"doc": {...}}) to the stored
// _source of id under index, merging maps recursively like OpenSearch's update API.
func (f *fakeOpenSearch) handleUpdateDoc(index, id string, body []byte) (int, []byte) {
	var req struct {
		Doc json.RawMessage `json:"doc"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, errorPayload("update doc: " + err.Error())
	}
	if len(bytes.TrimSpace(req.Doc)) == 0 {
		return http.StatusBadRequest, errorPayload(`update doc: missing "doc" body`)
	}

	var patch map[string]any
	if err := json.Unmarshal(req.Doc, &patch); err != nil {
		return http.StatusBadRequest, errorPayload("update doc: " + err.Error())
	}

	f.mu.Lock()
	idx := f.docs[canonicalIndex(index)]
	src, ok := idx[id]
	if !ok {
		f.mu.Unlock()
		return http.StatusNotFound, errorPayload("update doc: document missing")
	}

	var current map[string]any
	if err := json.Unmarshal(src, &current); err != nil {
		current = make(map[string]any)
	}
	mergeObjects(current, patch)

	merged, err := json.Marshal(current)
	if err != nil {
		f.mu.Unlock()
		return http.StatusInternalServerError, errorPayload(err.Error())
	}
	idx[id] = merged
	f.mu.Unlock()

	data, _ := json.Marshal(map[string]any{
		"_index":   index,
		"_id":      id,
		"_version": 2,
		"result":   "updated",
		"_shards":  map[string]any{"total": 1, "successful": 1, "failed": 0},
	})
	return http.StatusOK, data
}

// mergeObjects recursively merges patch into base, following OpenSearch doc-update
// semantics: nested objects merge key by key, all other values replace.
func mergeObjects(base, patch map[string]any) {
	for k, v := range patch {
		if sub, ok := v.(map[string]any); ok {
			if existing, ok := base[k].(map[string]any); ok {
				mergeObjects(existing, sub)
				continue
			}
		}
		base[k] = v
	}
}

func (f *fakeOpenSearch) handleDeleteByQuery(index string, body []byte) (int, []byte) {
	var req struct {
		Query json.RawMessage `json:"query"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, errorPayload("parse delete_by_query body: " + err.Error())
	}

	name := canonicalIndex(index)

	f.mu.Lock()
	idx := f.docs[name]
	deleted := 0
	for id, src := range idx {
		if matchesQuery(req.Query, src) {
			delete(idx, id)
			deleted++
		}
	}
	f.mu.Unlock()

	data, _ := json.Marshal(map[string]any{
		"took":                   1,
		"timed_out":               false,
		"deleted":                deleted,
		"total":                  deleted,
		"batched":                false,
		"version_conflicts":      0,
		"noops":                  0,
		"retries":                map[string]any{"bulk": 0, "search": 0},
		"throttled_millis":       0,
		"requests_per_second":    -1,
		"throttled_until_millis": 0,
		"failures":               []any{},
	})
	return http.StatusOK, data
}

func (f *fakeOpenSearch) handleCount() (int, []byte) {
	data, _ := json.Marshal(map[string]any{
		"count":   0,
		"_shards": map[string]any{"total": 1, "successful": 1, "skipped": 0, "failed": 0},
	})
	return http.StatusOK, data
}

// handleBulk parses NDJSON bulk requests (action line + source line pairs) and
// applies them to the in-memory store.
func (f *fakeOpenSearch) handleBulk(body []byte) (int, []byte) {
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")

	type bulkAction struct {
		op string
		meta struct {
			Index string `json:"_index"`
			ID    string `json:"_id"`
		}
		doc json.RawMessage
	}

	var actions []bulkAction
	for i := 0; i+1 < len(lines); i += 2 {
		actionLine := strings.TrimSpace(lines[i])
		docLine := strings.TrimSpace(lines[i+1])
		if actionLine == "" && docLine == "" {
			continue
		}

		var action map[string]json.RawMessage
		if err := json.Unmarshal([]byte(actionLine), &action); err != nil {
			return http.StatusBadRequest, errorPayload("parse bulk action line: " + err.Error())
		}

		var parsed bulkAction
		for name, raw := range action {
			parsed.op = name
			if err := json.Unmarshal(raw, &parsed.meta); err != nil {
				return http.StatusBadRequest, errorPayload("parse bulk action meta: " + err.Error())
			}
			break // each action line carries exactly one action type
		}
		if docLine != "" {
			parsed.doc = json.RawMessage(docLine)
		}

		actions = append(actions, parsed)
	}

	f.mu.Lock()
	items := make([]map[string]any, 0, len(actions))
	for _, a := range actions {
		status := http.StatusOK
		id := a.meta.ID

		switch a.op {
		case "index", "create":
			name := canonicalIndex(a.meta.Index)
			idx, ok := f.docs[name]
			if !ok {
				idx = make(map[string]json.RawMessage)
				f.docs[name] = idx
			}
			if id == "" {
				id = fmt.Sprintf("auto-%d", len(idx)+1)
			}
			idx[id] = a.doc
			status = http.StatusCreated
		case "delete":
			delete(f.docs[canonicalIndex(a.meta.Index)], id)
		default:
			// update and any other actions are not exercised by these tests.
		}

		items = append(items, map[string]any{
			a.op: map[string]any{
				"_index":   a.meta.Index,
				"_id":      id,
				"_version": 1,
				"result":   "updated",
				"_shards":  map[string]any{"total": 1, "successful": 1, "failed": 0},
				"status":   status,
			},
		})
	}
	f.mu.Unlock()

	data, err := json.Marshal(map[string]any{"took": 1, "errors": false, "items": items})
	if err != nil {
		return http.StatusInternalServerError, errorPayload(err.Error())
	}
	return http.StatusOK, data
}

// matchesQuery reports whether source satisfies the query clause. It understands
// the subset of the OpenSearch query DSL that SubscriptionService produces:
// match_all, term, terms, bool (filter/must/should/must_not/minimum_should_match)
// and range. Unknown clause types never match.
func matchesQuery(query, source json.RawMessage) bool {
	trimmed := bytes.TrimSpace(query)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return true
	}

	var container map[string]any
	if err := json.Unmarshal(trimmed, &container); err != nil {
		return false
	}
	return matchesClauseMap(container, source)
}

func matchesClauseMap(clause map[string]any, source json.RawMessage) bool {
	if len(clause) == 0 {
		return true
	}

	for clauseType, clauseValue := range clause {
		switch clauseType {
		case "match_all":
			return true
		case "term":
			if !matchesTerm(clauseValue, source) {
				return false
			}
		case "terms":
			if !matchesTerms(clauseValue, source) {
				return false
			}
		case "bool":
			if !matchesBool(clauseValue, source) {
				return false
			}
		case "range":
			if !matchesRange(clauseValue, source) {
				return false
			}
		case "exists":
			if !matchesExists(clauseValue, source) {
				return false
			}
		default:
			return false // unsupported clause type
		}
	}
	return true
}

func matchesTerm(clause any, source json.RawMessage) bool {
	spec, ok := clause.(map[string]any)
	if !ok {
		return false
	}

	for field, want := range spec {
		// Term values may be wrapped in a {"value": ...} object.
		if wrapped, ok := want.(map[string]any); ok {
			if v, has := wrapped["value"]; has {
				want = v
			}
		}

		got, ok := resolveField(source, field)
		if !ok || !anyValueMatches(got, want) {
			return false
		}
	}
	return true
}

func matchesTerms(clause any, source json.RawMessage) bool {
	spec, ok := clause.(map[string]any)
	if !ok {
		return false
	}

	for field, want := range spec {
		wants, ok := want.([]any)
		if !ok {
			return false
		}

		got, ok := resolveField(source, field)
		if !ok {
			return false
		}

		matched := false
		for _, w := range wants {
			if anyValueMatches(got, w) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// resolveField looks up field in the document source. It emulates OpenSearch
// keyword subfields and object traversal: a lookup of "categories.raw" falls back
// to the base "categories" field, and dotted paths such as "job_data.user_id" or
// "settings.subscription_email" walk nested objects, since the fake stores raw
// JSON with no analyzers, subfields, or mappings.
func resolveField(source json.RawMessage, field string) (any, bool) {
	var doc map[string]any
	if err := json.Unmarshal(source, &doc); err != nil {
		return nil, false
	}

	// Try the field as-is, then without a keyword ".raw" suffix, first as a
	// top-level key and then as a dotted path through nested objects.
	for _, name := range []string{field, strings.TrimSuffix(field, ".raw")} {
		if v, ok := doc[name]; ok {
			return v, true
		}

		parts := strings.Split(name, ".")
		if len(parts) < 2 {
			continue
		}

		var current any = doc
		found := true
		for _, part := range parts {
			m, ok := current.(map[string]any)
			if !ok {
				found = false
				break
			}
			current, ok = m[part]
			if !ok {
				found = false
				break
			}
		}
		if found {
			return current, true
		}
	}
	return nil, false
}

// anyValueMatches reports whether a document field value matches a term. OpenSearch
// term queries match if any element of an array field equals the term.
func anyValueMatches(got, want any) bool {
	if list, ok := got.([]any); ok {
		for _, item := range list {
			if valuesEqual(item, want) {
				return true
			}
		}
		return false
	}
	return valuesEqual(got, want)
}

func matchesExists(clause any, source json.RawMessage) bool {
	spec, ok := clause.(map[string]any)
	if !ok {
		return false
	}
	field, _ := spec["field"].(string)
	if field == "" {
		return false
	}
	_, found := resolveField(source, field)
	return found
}

func matchesBool(clause any, source json.RawMessage) bool {
	spec, ok := clause.(map[string]any)
	if !ok {
		return false
	}

	subClauses := func(key string) []any {
		value, ok := spec[key]
		if !ok {
			return nil
		}
		if list, ok := value.([]any); ok {
			return list
		}
		return []any{value} // a single clause object
	}

	for _, c := range subClauses("filter") {
		cm, ok := c.(map[string]any)
		if !ok || !matchesClauseMap(cm, source) {
			return false
		}
	}
	for _, c := range subClauses("must") {
		cm, ok := c.(map[string]any)
		if !ok || !matchesClauseMap(cm, source) {
			return false
		}
	}
	for _, c := range subClauses("must_not") {
		cm, ok := c.(map[string]any)
		if !ok || matchesClauseMap(cm, source) {
			return false
		}
	}

	shoulds := subClauses("should")
	if len(shoulds) > 0 {
		matched := 0
		for _, c := range shoulds {
			cm, ok := c.(map[string]any)
			if ok && matchesClauseMap(cm, source) {
				matched++
			}
		}

		// Default: at least one should must match when there are no filter/must
		// clauses; otherwise none are required.
		minimum := 0
		if _, hasFilter := spec["filter"]; !hasFilter {
			if _, hasMust := spec["must"]; !hasMust {
				minimum = 1
			}
		}
		if v, ok := spec["minimum_should_match"]; ok {
			switch n := v.(type) {
			case float64:
				minimum = int(n)
			case int:
				minimum = n
			}
		}

		if matched < minimum {
			return false
		}
	}

	return true
}

func matchesRange(clause any, source json.RawMessage) bool {
	spec, ok := clause.(map[string]any)
	if !ok {
		return false
	}

	var doc map[string]any
	if err := json.Unmarshal(source, &doc); err != nil {
		return false
	}

	for field, bounds := range spec {
		boundSpec, ok := bounds.(map[string]any)
		if !ok {
			return false
		}

		got, ok := doc[field]
		if !ok {
			return false
		}
		gotStr := stringify(got)

		for bound, raw := range boundSpec {
			if bound == "format" || bound == "time_zone" {
				continue
			}

			wantStr := stringify(raw)
			switch bound {
			case "gt":
				if !(gotStr > wantStr) {
					return false
				}
			case "gte":
				if !(gotStr >= wantStr) {
					return false
				}
			case "lt":
				if !(gotStr < wantStr) {
					return false
				}
			case "lte":
				if !(gotStr <= wantStr) {
					return false
				}
			default:
				return false // unknown bound
			}
		}
	}
	return true
}

func valuesEqual(got, want any) bool {
	if reflect.DeepEqual(got, want) {
		return true
	}
	return stringify(got) == stringify(want)
}

func stringify(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}