// Package autopatch provides a way to automatically generate PATCH operations
// for resources which have a GET & PUT but no PATCH. This is useful for
// resources which are large and have many fields, but where the majority of
// updates are only to a few fields. This allows clients to send a partial
// update to the server without having to send the entire resource.
//
// JSON Merge Patch, JSON Patch, and Shorthand Merge Patch are supported as
// input formats.
package autopatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/casing"
	"github.com/danielgtaylor/shorthand/v2"
	jsonpatch "github.com/evanphx/json-patch/v5"
)

// internalContextSanitizer is an optional interface an adapter may implement to
// strip router-specific state from a context before autopatch re-dispatches an
// internal GET/PUT sub-request through that same adapter. Some routers (e.g.
// chi) store their matched-route state in the request context and reuse it
// instead of routing again; left unsanitized, the internal request would
// inherit the original PATCH route and recurse into the same handler.
type internalContextSanitizer interface {
	SanitizeInternalContext(ctx context.Context) context.Context
}

// routedPather is implemented by contexts whose adapter's ServeHTTP routes a
// different path than the client sent, like a router mounted under a prefix.
// RoutedPath returns that path, escaped.
type routedPather interface {
	RoutedPath() string
}

// internalRequestContext returns the context to use for autopatch's internal
// GET/PUT sub-requests. It gives the adapter a chance to remove any routing
// state that must not leak into a request re-dispatched through it; adapters
// that don't need this leave the context unchanged.
func internalRequestContext(adapter huma.Adapter, ctx context.Context) context.Context {
	if s, ok := adapter.(internalContextSanitizer); ok {
		return s.SanitizeInternalContext(ctx)
	}
	return ctx
}

const MergePatchNullabilityExtension = "x-merge-patch-nullability"

type MergePatchNullabilitySettings struct {
	Enabled                    bool
	StringRepresentationOfNull string
}

func RegisterNullabilityExtension(api huma.API, stringRepresentationOfNull string) {
	if api.OpenAPI().Extensions == nil {
		api.OpenAPI().Extensions = make(map[string]any)
	}
	api.OpenAPI().Extensions[MergePatchNullabilityExtension] = MergePatchNullabilitySettings{
		Enabled:                    true,
		StringRepresentationOfNull: stringRepresentationOfNull,
	}
}

func replaceNulls(data []byte, settings MergePatchNullabilitySettings) ([]byte, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	var replaceNullsInValue func(v any) any
	replaceNullsInValue = func(v any) any {
		switch x := v.(type) {
		case nil:
			return settings.StringRepresentationOfNull
		case map[string]any:
			for k, v := range x {
				x[k] = replaceNullsInValue(v)
			}
			return x
		case []any:
			for i, v := range x {
				x[i] = replaceNullsInValue(v)
			}
			return x
		default:
			return v
		}
	}

	result := replaceNullsInValue(raw)
	return json.Marshal(result)
}

func restoreNulls(data []byte, settings MergePatchNullabilitySettings) ([]byte, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	var restoreNullsInValue func(v any) any
	restoreNullsInValue = func(v any) any {
		switch x := v.(type) {
		case string:
			if x == settings.StringRepresentationOfNull {
				return nil
			}
			return x
		case map[string]any:
			for k, v := range x {
				x[k] = restoreNullsInValue(v)
			}
			return x
		case []any:
			for i, v := range x {
				x[i] = restoreNullsInValue(v)
			}
			return x
		default:
			return v
		}
	}

	result := restoreNullsInValue(raw)
	return json.Marshal(result)
}

// jsonPatchOp describes an RFC 6902 JSON Patch operation. See also:
// https://www.rfc-editor.org/rfc/rfc6902
type jsonPatchOp struct {
	Op    string `json:"op" enum:"add,remove,replace,move,copy,test" doc:"Operation name"`
	From  string `json:"from,omitempty" doc:"JSON Pointer for the source of a move or copy"`
	Path  string `json:"path" doc:"JSON Pointer to the field being operated on, or the destination of a move/copy operation"`
	Value any    `json:"value,omitempty" doc:"The value to set"`
}

var jsonPatchType = reflect.TypeFor[[]jsonPatchOp]()

// AutoPatch generates HTTP PATCH operations for any resource which has a GET &
// PUT but no pre-existing PATCH operation. Generated PATCH operations will call
// GET, apply either `application/merge-patch+json`,
// `application/json-patch+json`, or `application/merge-patch+shorthand`
// patches, then call PUT with the updated resource. This method may be safely
// called multiple times.
//
// If you wish to disable autopatching for a specific resource, set the
// `autopatch` operation metadata field to `false` on the GET or PUT
// operation and it will be skipped.
func AutoPatch(api huma.API) {
	oapi := api.OpenAPI()
	registry := oapi.Components.Schemas
Outer:
	for _, path := range oapi.Paths {
		if path.Get != nil && path.Put != nil && path.Patch == nil {
			for _, op := range []*huma.Operation{path.Get, path.Put} {
				if op.Metadata != nil && op.Metadata["autopatch"] != nil {
					if b, ok := op.Metadata["autopatch"].(bool); ok && !b {
						// Special case: explicitly disabled.
						continue Outer
					}
				}
			}
			body := path.Put.RequestBody
			if body != nil && body.Content != nil && body.Content["application/json"] != nil {
				ct := body.Content["application/json"]
				if ct.Schema != nil {
					s := ct.Schema
					if s.Ref != "" {
						// Dereference if needed so we can find the underlying type.
						s = registry.SchemaFromRef(s.Ref)
					}
					// Only objects can be patched automatically. No arrays or
					// primitives so skip those.
					if s.Type == "object" {
						PatchResource(api, path)
					}
				}
			}
		}
	}
}

// PatchResource is called for each resource which needs a PATCH operation to
// be added. It registers and provides a handler for this new operation. You
// may call this manually if you prefer to not use `AutoPatch` for all of
// your resources and want more fine-grained control.
func PatchResource(api huma.API, path *huma.PathItem) {
	oapi := api.OpenAPI()
	get := path.Get
	put := path.Put

	jsonPatchSchema := oapi.Components.Schemas.Schema(jsonPatchType, true, "")

	// Guess a name for this patch operation based on the GET operation.
	var name string
	parts := casing.Split(get.OperationID)
	if len(parts) > 1 && (strings.ToLower(parts[0]) == "get" || strings.ToLower(parts[0]) == "fetch") {
		parts = parts[1:]
	}
	name = casing.Join(parts, "-")

	opID := "patch-" + name
	if get.Metadata["_convenience_id"] == get.OperationID {
		// The GET operation ID was generated, so generate the PATCH one the same
		// way to keep any custom `huma.GenerateOperationID` naming consistent.
		opID = huma.GenerateOperationID(http.MethodPatch, put.Path, get.Metadata["_convenience_id_out"])
	}

	// Augment the response list with ones we may return from the PATCH.
	responses := make(map[string]*huma.Response, len(put.Responses))
	maps.Copy(responses, put.Responses)
	statuses := append([]int{}, put.Errors...)
	if responses["default"] == nil {
		for _, code := range []int{
			http.StatusNotModified,
			http.StatusBadRequest,
			http.StatusUnprocessableEntity,
			http.StatusUnsupportedMediaType,
		} {
			found := false
			for statusStr := range put.Responses {
				if statusStr == strconv.Itoa(code) {
					found = true
					break
				}
			}
			for status := range put.Errors {
				if status == code {
					found = true
					break
				}
			}
			if !found {
				statuses = append(statuses, code)
			}
		}
	}

	// Get the schema from the PUT operation
	putSchema := put.RequestBody.Content["application/json"].Schema

	// Create an optional version of the PUT schema
	optionalPutSchema := makeOptionalSchema(oapi.Components.Schemas, putSchema, map[string]struct{}{})

	// Manually register the operation so it shows up in the generated OpenAPI.
	op := &huma.Operation{
		OperationID:  opID,
		Method:       http.MethodPatch,
		Path:         put.Path,
		Summary:      "Patch " + name,
		Description:  "Partial update operation supporting both JSON Merge Patch & JSON Patch updates.",
		Tags:         put.Tags,
		Deprecated:   put.Deprecated,
		MaxBodyBytes: put.MaxBodyBytes,
		Parameters:   put.Parameters,
		RequestBody: &huma.RequestBody{
			Required: true,
			Content: map[string]*huma.MediaType{
				"application/merge-patch+json": {
					Schema: optionalPutSchema,
				},
				"application/merge-patch+shorthand": {
					Schema: optionalPutSchema,
				},
				"application/json-patch+json": {
					Schema: jsonPatchSchema,
				},
			},
		},
		Responses: responses,
		Errors:    statuses,
		Callbacks: put.Callbacks,
		Security:  put.Security,
		Servers:   put.Servers,
	}
	oapi.AddOperation(op)

	// Manually register the handler with the router.
	adapter := api.Adapter()
	adapter.Handle(op, func(ctx huma.Context) {
		patchData, err := io.ReadAll(ctx.BodyReader())
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusBadRequest, "Unable to read request body", err)
			return
		}

		// Parsed as a request URI, as net/http does, so a path like //x isn't
		// read as a host and an encoded ID stays one path segment.
		reqURL := ctx.URL()
		resourcePath := reqURL.EscapedPath()
		if r, ok := ctx.(routedPather); ok {
			resourcePath = r.RoutedPath()
		}
		resourceURL, err := url.ParseRequestURI(resourcePath)
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusBadRequest, "Unable to parse resource path", err)
			return
		}
		resourceURL.RawQuery = resourceQuery(reqURL.RawQuery, get, put)

		// Perform the get!
		origReq, err := http.NewRequestWithContext(internalRequestContext(adapter, ctx.Context()), http.MethodGet, "/", nil)
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusInternalServerError, "Unable to get resource", err)
			return
		}
		getURL := *resourceURL
		origReq.URL = &getURL
		// net/http keeps Host out of Header, so copying headers below won't carry it.
		origReq.Host = ctx.Host()

		// Copy incoming headers.
		ctx.EachHeader(func(k, v string) {
			if k == "Accept" || k == "Accept-Encoding" {
				// We will force these to be JSON for easier handling.
				return
			}
			if k == "If-Match" || k == "If-None-Match" || k == "If-Modified-Since" || k == "If-Unmodified-Since" {
				// Conditional request headers will be used on the write side, so
				// ignore them here.
				return
			}
			if k == "Content-Type" || k == "Content-Length" || k == "Content-Encoding" {
				// GET will be empty.
				return
			}
			origReq.Header.Add(k, v)
		})

		// Accept JSON for the patches.
		origReq.Header.Set("Accept", "application/json")
		origReq.Header.Set("Accept-Encoding", "")

		origWriter := httptest.NewRecorder()
		adapter.ServeHTTP(origWriter, origReq)

		if origWriter.Code >= 300 {
			// This represents an error on the GET side.
			copyHeaders(ctx, origWriter.Header())
			ctx.SetStatus(origWriter.Code)
			io.Copy(ctx.BodyWriter(), origWriter.Body)
			return
		}

		// Patch the data!
		var patched []byte
		switch strings.Split(ctx.Header("Content-Type"), ";")[0] {
		case "application/json-patch+json":
			patch, err := jsonpatch.DecodePatch(patchData)
			if err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to decode JSON Patch", err)
				return
			}
			patched, err = patch.Apply(origWriter.Body.Bytes())
			if err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to apply patch", err)
				return
			}
		case "application/merge-patch+json", "application/json", "":
			// Assume most cases are merge-patch.
			// Check if we are using the merge-patch-nullability extension
			var preserveNullsInMergePatch bool
			var nullabilitySettings MergePatchNullabilitySettings
			if extension, ok := oapi.Extensions[MergePatchNullabilityExtension]; ok {
				if nullabilitySettings, ok = extension.(MergePatchNullabilitySettings); !ok {
					huma.WriteErr(api, ctx, http.StatusInternalServerError, "Unable to parse nullability settings", errors.New("invalid nullability settings type"))
					return
				} else if nullabilitySettings.Enabled {
					preserveNullsInMergePatch = true
				}
			}
			if preserveNullsInMergePatch {
				// Replace nulls with the string representation
				patchData, err = replaceNulls(patchData, nullabilitySettings)
				if err != nil {
					huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "failed to replace nulls in request", err)
					return
				}
			}
			patched, err = jsonpatch.MergePatch(origWriter.Body.Bytes(), patchData)
			if err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to apply patch", err)
				return
			}
			if preserveNullsInMergePatch {
				// Replace null string representations with nulls
				patched, err = restoreNulls(patched, nullabilitySettings)
				if err != nil {
					huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "failed to replace nulls in request", err)
					return
				}
			}
		case "application/merge-patch+shorthand":
			// Load the original data so it can be used as a base.
			var tmp any
			if err := json.Unmarshal(origWriter.Body.Bytes(), &tmp); err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to apply patch", err)
				return
			}

			// Unmarshal the shorthand over the existing data.
			tmp, err = shorthand.Unmarshal(string(patchData), shorthand.ParseOptions{
				ForceStringKeys: true,
			}, tmp)
			if err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to apply patch", err)
				return
			}

			// Marshal the updated data back for the request to PUT.
			patched, err = json.Marshal(tmp)
			if err != nil {
				huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "Unable to apply patch", err)
				return
			}
		default:
			// A content type we explicitly do not support was passed.
			huma.WriteErr(api, ctx, http.StatusUnsupportedMediaType, "Content type should be one of application/merge-patch+json or application/json-patch+json")
			return
		}

		if jsonpatch.Equal(patched, origWriter.Body.Bytes()) {
			ctx.SetStatus(http.StatusNotModified)
			return
		}

		// Write the updated data back to the server!
		putReq, err := http.NewRequestWithContext(internalRequestContext(adapter, ctx.Context()), http.MethodPut, "/", bytes.NewReader(patched))
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusInternalServerError, "Unable to put modified resource", err)
			return
		}
		putReq.URL = resourceURL
		putReq.Host = ctx.Host()
		ctx.EachHeader(func(k, v string) {
			// These describe the client's PATCH body, not the patched JSON.
			if k == "Content-Type" || k == "Content-Length" || k == "Content-Encoding" {
				return
			}
			putReq.Header.Add(k, v)
		})

		putReq.Header.Set("Content-Type", "application/json")
		// Leave response compression to the outer PATCH middleware so the
		// forwarded PUT response is not compressed twice.
		putReq.Header.Set("Accept-Encoding", "")

		h := putReq.Header
		if (h.Get("If-Match") == "" || h.Get("If-Match") == "*") && h.Get("If-None-Match") == "" && h.Get("If-Unmodified-Since") == "" && h.Get("If-Modified-Since") == "" {
			// No conditional headers have been set on the request. Can we set one?
			// If we have an ETag or last modified time then we can set a corresponding
			// conditional request header to prevent overwriting someone else's
			// changes between when we did our GET and are doing our PUT.
			// Distributed write failures will result in a 412 Precondition Failed.
			// A bare `If-Match: *` is replaced too, as the GET proved the resource exists.
			oh := origWriter.Header()
			if etag := oh.Get("ETag"); etag != "" {
				h.Set("If-Match", etag)
			} else if modified := oh.Get("Last-Modified"); modified != "" {
				h.Set("If-Unmodified-Since", modified)
			}
		}

		putWriter := httptest.NewRecorder()
		adapter.ServeHTTP(putWriter, putReq)
		copyHeaders(ctx, putWriter.Header())
		ctx.SetStatus(putWriter.Code)
		io.Copy(ctx.BodyWriter(), putWriter.Body)
	})
}

// copyHeaders replaces each header already on the PATCH response, as router
// middleware sets it on the internal request too, but keeps every value so
// headers such as Set-Cookie survive.
func copyHeaders(ctx huma.Context, header http.Header) {
	for key, values := range header {
		for i, value := range values {
			if i == 0 {
				ctx.SetHeader(key, value)
			} else {
				ctx.AppendHeader(key, value)
			}
		}
	}
}

func makeOptionalSchema(registry huma.Registry, s *huma.Schema, visitedRefs map[string]struct{}) *huma.Schema {
	if s == nil {
		return nil
	}

	// Inline refs, since the referenced component keeps its required fields.
	if s.Ref != "" {
		resolved := registry.SchemaFromRef(s.Ref)
		if _, cycle := visitedRefs[s.Ref]; cycle || resolved == nil {
			// Keep external refs and cycles as-is so recursion terminates.
			cp := *s
			return &cp
		}

		visitedRefs[s.Ref] = struct{}{}
		defer delete(visitedRefs, s.Ref)

		// Start from the referencing schema so its hidden flag and sibling
		// annotations (description, readOnly, ...) win over the component's.
		merged := *s
		merged.Ref = ""
		dst := reflect.ValueOf(&merged).Elem()
		src := reflect.ValueOf(resolved).Elem()
		for i := range dst.NumField() {
			if f := dst.Field(i); f.CanSet() && f.IsZero() {
				f.Set(src.Field(i))
			}
		}
		if merged.Ref != "" {
			// The component is itself a ref, so keep following the chain.
			return makeOptionalSchema(registry, &merged, visitedRefs)
		}
		s = &merged
	}

	// Copy the whole struct so unexported fields like hidden carry over.
	optionalSchema := *s

	if s.Items != nil {
		optionalSchema.Items = makeOptionalSchema(registry, s.Items, visitedRefs)
	}

	if s.Properties != nil {
		optionalSchema.Properties = make(map[string]*huma.Schema)
		for k, v := range s.Properties {
			optionalSchema.Properties[k] = makeOptionalSchema(registry, v, visitedRefs)
		}
	}

	if ap, ok := s.AdditionalProperties.(*huma.Schema); ok {
		optionalSchema.AdditionalProperties = makeOptionalSchema(registry, ap, visitedRefs)
	}

	if s.OneOf != nil {
		optionalSchema.OneOf = make([]*huma.Schema, len(s.OneOf))
		for i, schema := range s.OneOf {
			optionalSchema.OneOf[i] = makeOptionalSchema(registry, schema, visitedRefs)
		}
	}

	if s.AnyOf != nil {
		optionalSchema.AnyOf = make([]*huma.Schema, len(s.AnyOf))
		for i, schema := range s.AnyOf {
			optionalSchema.AnyOf[i] = makeOptionalSchema(registry, schema, visitedRefs)
		}
	}

	if s.AllOf != nil {
		optionalSchema.AllOf = make([]*huma.Schema, len(s.AllOf))
		for i, schema := range s.AllOf {
			optionalSchema.AllOf[i] = makeOptionalSchema(registry, schema, visitedRefs)
		}
	}

	if s.Not != nil {
		optionalSchema.Not = makeOptionalSchema(registry, s.Not, visitedRefs)
	}

	// Make all properties optional
	optionalSchema.Required = nil

	return &optionalSchema
}

// resourceQuery drops the params in rawQuery that only the GET declares, so
// one like ?fields= can't shape the body written back, and keeps the rest as
// sent: those select the resource for both requests, and the PUT may need ones
// it doesn't document (hidden params).
func resourceQuery(rawQuery string, get, put *huma.Operation) string {
	var kept []string
	for pair := range strings.SplitSeq(rawQuery, "&") {
		key, _, _ := strings.Cut(pair, "=")
		key, _ = url.QueryUnescape(key)
		if declaresQuery(get, key) && !declaresQuery(put, key) {
			continue
		}
		kept = append(kept, pair)
	}
	return strings.Join(kept, "&")
}

// declaresQuery reports whether op documents the query param key. A deepObject
// param arrives as keys like filter[a].
func declaresQuery(op *huma.Operation, key string) bool {
	for _, p := range op.Parameters {
		if p.In == "query" && (key == p.Name || strings.HasPrefix(key, p.Name+"[")) {
			return true
		}
	}
	return false
}
