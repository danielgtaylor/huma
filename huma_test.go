package huma_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	_ "github.com/danielgtaylor/huma/v2/formats/cbor"
	"github.com/danielgtaylor/huma/v2/humatest"
)

var NewExampleAdapter = humatest.NewAdapter
var NewExampleAPI = humago.New

// Recoverer is a really simple recovery middleware we can use during tests.
func Recoverer(next http.Handler) http.Handler {
	fn := func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rvr := recover(); rvr != nil {
				fmt.Println(rvr)
				w.WriteHeader(http.StatusInternalServerError)
			}
		}()

		next.ServeHTTP(w, r)
	}

	return http.HandlerFunc(fn)
}

// UUID is a custom type for testing SchemaProvider
type UUID struct {
	uuid.UUID
}

// Node is a custom type for testing recursive definition for huma.Register
type Node struct {
	Name  string          `json:"name"`
	Nodes []Node          `json:"nodes,omitempty"`
	Left  *Node           `json:"left,omitempty"`
	Named map[string]Node `json:"named,omitempty"`
}

func (UUID) Schema(r huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Format: "uuid"}
}

// BodyContainer is an embed request body struct to test request body unmarshaling
type BodyContainer struct {
	Body struct {
		Name string `json:"name"`
	}
}

type CustomStringParam string

type StructWithDefaultField struct {
	Field string `json:"field" default:"default"`
}

// MyTextUnmarshaler is a custom type that implements the
// `encoding.TextUnmarshaler` interface
type MyTextUnmarshaler struct {
	value string
}

// MyCustomUnmarshaler is a custom type that imitates performing
// operations on integers
type MyCustomUnmarshaler struct {
	value int
	raw   string
}

func (m *MyTextUnmarshaler) UnmarshalText(text []byte) error {
	m.value = "Hello, World!"
	return nil
}

func (m *MyCustomUnmarshaler) UnmarshalText(text []byte) error {
	var err error
	m.value, err = strconv.Atoi(string(text)[1:])
	if err != nil {
		return err
	}
	m.raw = string(text)
	return nil
}

type OptionalParam[T any] struct {
	Value T
	IsSet bool
}

func (o OptionalParam[T]) Schema(r huma.Registry) *huma.Schema {
	return huma.SchemaFromType(r, reflect.TypeOf(o.Value))
}

func (o *OptionalParam[T]) Receiver() reflect.Value {
	return reflect.ValueOf(o).Elem().Field(0)
}

func (o *OptionalParam[T]) OnParamSet(isSet bool, parsed any) {
	o.IsSet = isSet
}

// limitedBodyContext caps the body like a router middleware such as chi's
// RequestSize would, before huma applies its own limit.
type limitedBodyContext struct{ embeddedContext }

type embeddedContext huma.Context

func (c limitedBodyContext) BodyReader() io.Reader {
	return http.MaxBytesReader(nil, io.NopCloser(c.embeddedContext.BodyReader()), 5)
}

// CountingInner is used to verify resolver traversal skips nil optional fields.
type CountingInner struct{}

var resolverCalls int

func (b *CountingInner) Resolve(_ huma.Context, _ *huma.PathBuffer) []error {
	resolverCalls++
	return nil
}

const smallMultipartBody = "--B\r\nContent-Disposition: form-data; name=\"f\"\r\n\r\nhello\r\n--B--\r\n"

func TestFeatures(t *testing.T) {
	for _, feature := range []struct {
		Name         string
		Transformers []huma.Transformer
		Config       huma.Config
		Register     func(t *testing.T, api huma.API)
		Method       string
		URL          string
		Headers      map[string]string
		Body         string
		Assert       func(t *testing.T, resp *httptest.ResponseRecorder)
	}{
		{
			Name: "middleware",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					// Just a do-nothing passthrough. Shows that chaining works.
					next(ctx)
				})
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					// Return an error response, never calling the next handler.
					ctx.SetStatus(299)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					// This should never be called because of the middleware.
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// We should get the error response from the middleware.
				assert.Equal(t, 299, resp.Code)
			},
		},
		{
			Name: "middleware-cookie",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					require.NoError(t, err)
					assert.Equal(t, "bar", cookie.Value)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": "foo=bar",
			},
		},
		{
			Name: "middleware-empty-cookie",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": "",
			},
		},
		{
			Name: "middleware-cookie-only-semicolon",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": ";",
			},
		},
		{
			Name: "middleware-read-no-cookie-in-header",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
		},
		{
			Name: "openapi-relative-server",
			Config: func() huma.Config {
				c := huma.DefaultConfig("Test API", "1.0.0")
				c.Servers = []*huma.Server{
					{URL: "/v1"},
				}
				return c
			}(),
			Register: func(t *testing.T, api huma.API) {},
			Method:   http.MethodGet,
			URL:      "/openapi.json",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, 200, resp.Code)
				assert.Contains(t, resp.Body.String(), `"url":"/v1"`)
			},
		},
		{
			Name: "openapi-relative-server-dot",
			Config: func() huma.Config {
				c := huma.DefaultConfig("Test API", "1.0.0")
				c.Servers = []*huma.Server{
					{URL: "./v1"},
				}
				return c
			}(),
			Register: func(t *testing.T, api huma.API) {},
			Method:   http.MethodGet,
			URL:      "/openapi.json",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, 200, resp.Code)
				assert.Contains(t, resp.Body.String(), `"url":"./v1"`)
			},
		},
		{
			Name: "middleware-cookie-invalid-name",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": "=bar;",
			},
		},
		{
			Name: "middleware-cookie-filter-skip",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "foo")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": "bar=foo;",
			},
		},
		{
			Name: "middleware-cookie-parse-double-quote",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "bar")
					require.NoError(t, err)
					assert.NotNil(t, cookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": `bar="foo"`,
			},
		},
		{
			Name: "middleware-cookie-invalid-value-byte-with-semicolon",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "bar")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": `bar="fo;o"`,
			},
		},
		{
			Name: "middleware-cookie-invalid-value-byte-with-double-backslash",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					cookie, err := huma.ReadCookie(ctx, "bar")
					assert.Nil(t, cookie)
					require.ErrorIs(t, err, http.ErrNoCookie)

					next(ctx)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Headers: map[string]string{
				"Cookie": `bar="fo\\o"`,
			},
		},
		{
			Name: "middleware-operation",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/middleware",
					Middlewares: huma.Middlewares{
						func(ctx huma.Context, next func(huma.Context)) {
							// Just a do-nothing passthrough. Shows that chaining works.
							next(ctx)
						},
						func(ctx huma.Context, next func(huma.Context)) {
							// Return an error response, never calling the next handler.
							ctx.SetStatus(299)
						},
					},
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					// This should never be called because of the middleware.
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/middleware",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// We should get the error response from the middleware.
				assert.Equal(t, 299, resp.Code)
			},
		},
		{
			Name: "params",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test-params/{string}/{int}/{uuid}",
				}, func(ctx context.Context, input *struct {
					PathString         string              `path:"string" doc:"Some docs"`
					PathInt            int                 `path:"int"`
					PathUUID           UUID                `path:"uuid"`
					QueryString        string              `query:"string"`
					QueryCustomString  CustomStringParam   `query:"customString"`
					QueryInt           int                 `query:"int"`
					QueryDefault       float32             `query:"def" default:"135" example:"5"`
					QueryBefore        time.Time           `query:"before"`
					QueryDate          time.Time           `query:"date" timeFormat:"2006-01-02"`
					QueryURL           url.URL             `query:"url"`
					QueryUint          uint32              `query:"uint"`
					QueryBool          bool                `query:"bool"`
					QueryStrings       []string            `query:"strings"`
					QueryCustomStrings []CustomStringParam `query:"customStrings"`
					QueryInts          []int               `query:"ints"`
					QueryInts8         []int8              `query:"ints8"`
					QueryInts16        []int16             `query:"ints16"`
					QueryInts32        []int32             `query:"ints32"`
					QueryInts64        []int64             `query:"ints64"`
					QueryUints         []uint              `query:"uints"`
					// QueryUints8   []uint8   `query:"uints8"`
					QueryUints16  []uint16    `query:"uints16"`
					QueryUints32  []uint32    `query:"uints32"`
					QueryUints64  []uint64    `query:"uints64"`
					QueryFloats32 []float32   `query:"floats32"`
					QueryFloats64 []float64   `query:"floats64"`
					QueryExploded []string    `query:"exploded,explode"`
					HeaderString  string      `header:"String"`
					HeaderInt     int         `header:"Int"`
					HeaderDate    time.Time   `header:"Date"`
					CookieValue   string      `cookie:"one"`
					CookieInt     int         `cookie:"two"`
					CookieFull    http.Cookie `cookie:"three"`
				}) (*struct{}, error) {
					assert.Equal(t, "foo", input.PathString)
					assert.Equal(t, 123, input.PathInt)
					assert.Equal(t, UUID{UUID: uuid.MustParse("fba4f46b-4539-4d19-8e3f-a0e629a243b5")}, input.PathUUID)
					assert.Equal(t, "bar", input.QueryString)
					assert.Equal(t, CustomStringParam("bar"), input.QueryCustomString)
					assert.Equal(t, 456, input.QueryInt)
					assert.InDelta(t, 135, input.QueryDefault, 0)
					assert.True(t, input.QueryBefore.Equal(time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)))
					assert.True(t, input.QueryDate.Equal(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)))
					assert.Equal(t, url.URL{Scheme: "http", Host: "foo.com", Path: "/bar"}, input.QueryURL)
					assert.EqualValues(t, 1, input.QueryUint)
					assert.True(t, input.QueryBool)
					assert.Equal(t, []string{"foo", "bar"}, input.QueryStrings)
					assert.Equal(t, []CustomStringParam{"foo", "bar"}, input.QueryCustomStrings)
					assert.Equal(t, "baz", input.HeaderString)
					assert.Equal(t, 789, input.HeaderInt)
					assert.Equal(t, []int{2, 3}, input.QueryInts)
					assert.Equal(t, []int8{4, 5}, input.QueryInts8)
					assert.Equal(t, []int16{4, 5}, input.QueryInts16)
					assert.Equal(t, []int32{4, 5}, input.QueryInts32)
					assert.Equal(t, []int64{4, 5}, input.QueryInts64)
					assert.Equal(t, []uint{1, 2}, input.QueryUints)
					assert.Equal(t, []uint16{10, 15}, input.QueryUints16)
					assert.Equal(t, []uint32{10, 15}, input.QueryUints32)
					assert.Equal(t, []uint64{10, 15}, input.QueryUints64)
					assert.Equal(t, []float32{2.2, 2.3}, input.QueryFloats32)
					assert.Equal(t, []float64{3.2, 3.3}, input.QueryFloats64)
					assert.Equal(t, "foo", input.CookieValue)
					assert.Equal(t, 123, input.CookieInt)
					assert.Equal(t, "bar", input.CookieFull.Value)
					assert.Equal(t, []string{"foo", "bar"}, input.QueryExploded)
					return nil, nil
				})

				// Docs should be available on the param object, not just the schema.
				assert.Equal(t, "Some docs", api.OpenAPI().Paths["/test-params/{string}/{int}/{uuid}"].Get.Parameters[0].Description)

				// `http.Cookie` should be treated as a string.
				assert.Equal(t, "string", api.OpenAPI().Paths["/test-params/{string}/{int}/{uuid}"].Get.Parameters[29].Schema.Type)
			},
			Method: http.MethodGet,
			URL:    "/test-params/foo/123/fba4f46b-4539-4d19-8e3f-a0e629a243b5?string=bar&customString=bar&int=456&before=2023-01-01T12:00:00Z&date=2023-01-01&url=http%3A%2F%2Ffoo.com%2Fbar&uint=1&bool=true&strings=foo,bar&customStrings=foo,bar&ints=2,3&ints8=4,5&ints16=4,5&ints32=4,5&ints64=4,5&uints=1,2&uints16=10,15&uints32=10,15&uints64=10,15&floats32=2.2,2.3&floats64=3.2,3.3&exploded=foo&exploded=bar",
			Headers: map[string]string{
				"string": "baz",
				"int":    "789",
				"date":   "Mon, 01 Jan 2023 12:00:00 GMT",
				"cookie": "one=foo; two=123; three=bar",
			},
		},
		{
			Name: "params-named-numeric-slices",
			Register: func(t *testing.T, api huma.API) {
				type ID int
				type IDs []ID
				type Numbers []int
				type Count uint16
				type Counts []Count
				type Ratio float32
				type Ratios []Ratio

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/named-numeric-slices",
				}, func(ctx context.Context, input *struct {
					IDs     IDs     `query:"ids"`
					Numbers Numbers `query:"numbers"`
					Counts  Counts  `query:"counts"`
					Ratios  Ratios  `query:"ratios"`
				}) (*struct{}, error) {
					assert.Equal(t, IDs{1, 2}, input.IDs)
					assert.Equal(t, Numbers{5, 6}, input.Numbers)
					assert.Equal(t, Counts{3, 4}, input.Counts)
					assert.Equal(t, Ratios{1.5, 2.5}, input.Ratios)
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/named-numeric-slices?ids=1,2&numbers=5,6&counts=3,4&ratios=1.5,2.5",
		},
		{
			Name: "params-named-numeric-slices-validation",
			Register: func(t *testing.T, api huma.API) {
				type ID int
				type IDs []ID

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/named-numeric-slices",
				}, func(ctx context.Context, input *struct {
					IDs IDs `query:"ids" minimum:"1" uniqueItems:"true"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/named-numeric-slices?ids=0,0",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "expected number >= 1")
				assert.Contains(t, resp.Body.String(), "expected array items to be unique")
			},
		},
		{
			Name: "params-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test-params/{int}/{uuid}",
				}, func(ctx context.Context, input *struct {
					PathInt       int       `path:"int"`
					PathUUID      UUID      `path:"uuid"`
					QueryInt      int       `query:"int"`
					QueryFloat    float32   `query:"float"`
					QueryBefore   time.Time `query:"before"`
					QueryDate     time.Time `query:"date" timeFormat:"2006-01-02"`
					QueryURL      url.URL   `query:"url"`
					QueryUint     uint      `query:"uint"`
					QueryBool     bool      `query:"bool"`
					QueryInts     []int     `query:"ints"`
					QueryInts8    []int8    `query:"ints8"`
					QueryInts16   []int16   `query:"ints16"`
					QueryInts32   []int32   `query:"ints32"`
					QueryInts64   []int64   `query:"ints64"`
					QueryUints    []uint    `query:"uints"`
					QueryUints8   []uint8   `query:"uints8"`
					QueryUints16  []uint16  `query:"uints16"`
					QueryUints32  []uint32  `query:"uints32"`
					QueryUints64  []uint64  `query:"uints64"`
					QueryFloats32 []float32 `query:"floats32"`
					QueryFloats64 []float64 `query:"floats64"`
					QueryReq      bool      `query:"req" required:"true"`
					HeaderReq     string    `header:"req" required:"true"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test-params/bad/not-a-uuid?int=bad&float=bad&before=bad&date=bad&url=:&uint=bad&bool=bad&ints=bad&ints8=bad&ints16=bad&ints32=bad&ints64=bad&uints=bad&uints8=bad&uints16=bad&uints32=bad&uints64=bad&floats32=bad&floats64=bad",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)

				var body struct {
					Errors []huma.ErrorDetail `json:"errors"`
				}
				err := json.Unmarshal(resp.Body.Bytes(), &body)
				require.NoError(t, err)

				assert.Len(t, body.Errors, 23)
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "path.int", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid value: invalid UUID length: 10", Location: "path.uuid", Value: "not-a-uuid"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.int", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid float", Location: "query.float", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid date/time for format 2006-01-02T15:04:05.999999999Z07:00", Location: "query.before", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid date/time for format 2006-01-02", Location: "query.date", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid url.URL value", Location: "query.url", Value: ":"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uint", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid boolean", Location: "query.bool", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.ints", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.ints8", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.ints16", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.ints32", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.ints64", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uints", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uints8", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uints16", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uints32", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid integer", Location: "query.uints64", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid floating value", Location: "query.floats32", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "invalid floating value", Location: "query.floats64", Value: "bad"})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "required query parameter is missing", Location: "query.req", Value: ""})
				assert.Contains(t, body.Errors, huma.ErrorDetail{Message: "required header parameter is missing", Location: "header.req", Value: ""})
			},
		},
		{
			Name: "param-unsupported-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test-params/{ipnet}",
				}, func(ctx context.Context, input *struct {
					PathIPNet net.IPNet `path:"ipnet"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test-params/255.255.0.0",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "unsupported param type: net.IPNet")
			},
		},
		{
			Name: "path-param-required-overrides-tag",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/items/{id}",
				}, func(ctx context.Context, input *struct {
					ID string `path:"id" required:"false"`
				}) (*struct{}, error) {
					return nil, nil
				})

				// Per OpenAPI 3.x spec, path parameters must always be required,
				// even if the struct tag says otherwise. Regression test for #1009.
				param := api.OpenAPI().Paths["/items/{id}"].Get.Parameters[0]
				assert.Equal(t, "id", param.Name)
				assert.Equal(t, "path", param.In)
				assert.True(t, param.Required)
			},
			Method: http.MethodGet,
			URL:    "/items/abc",
		},
		{
			Name: "param-bypass-validation",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:             http.MethodGet,
					Path:               "/test",
					SkipValidateParams: true,
				}, func(ctx context.Context, input *struct {
					Search uint `query:"search" required:"true"`
				}) (*struct{}, error) {
					// ... do custom validation here ...
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
			},
		},
		{
			Name: "parse-with-textunmarshaler",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/{mytext}",
				}, func(ctx context.Context, i *struct {
					MyText MyTextUnmarshaler `path:"mytext"`
				}) (*struct{}, error) {
					assert.Equal(t, "Hello, World!", i.MyText.value)
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
		},
		{
			Name: "parse-uuid-slice",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					MyUUIDs []uuid.UUID `query:"myuuid"`
				}) (*struct{}, error) {
					assert.Equal(t, uuid.MustParse("9993a7ca-4c0f-4f22-b388-2677e0ec91ab"), i.MyUUIDs[0])
					assert.Equal(t, uuid.MustParse("46cfcb8b-473f-4c0a-9eef-2cdcbc68c2bc"), i.MyUUIDs[1])
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?myuuid=9993a7ca-4c0f-4f22-b388-2677e0ec91ab,46cfcb8b-473f-4c0a-9eef-2cdcbc68c2bc",
		},
		{
			Name: "parse-custom-type-slice",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					MyInts []MyCustomUnmarshaler `query:"mynumber"`
				}) (*struct{}, error) {
					assert.Equal(t, 50, i.MyInts[0].value)
					assert.Equal(t, ">50", i.MyInts[0].raw)
					assert.Equal(t, 100, i.MyInts[1].value)
					assert.Equal(t, "<100", i.MyInts[1].raw)

					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?mynumber=>50,<100",
		},
		{
			Name: "parseSliceInto-unmarshal-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					MyInts []MyCustomUnmarshaler `query:"mynumber"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?mynumber=!fail",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "invalid value")
			},
		},
		{
			Name: "parseSliceInto-unsupported-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					// []struct{} represents a struct that does not implement TextUnmarshaler
					MyInts []struct{} `query:"mynumber"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?mynumber=fail",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "unsupported param type: []struct {}")
			},
		},
		{
			Name: "parse-with-param-receiver",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Param OptionalParam[int] `query:"param"`
				}) (*struct{}, error) {
					assert.Equal(t, 42, i.Param.Value)
					assert.True(t, i.Param.IsSet)
					return nil, nil
				})
			},
			URL:    "/test?param=42",
			Method: http.MethodGet,
		},
		{
			Name: "parse-with-param-receiver-time",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Param OptionalParam[time.Time] `query:"param"`
				}) (*struct{}, error) {
					expectedTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
					assert.True(t, i.Param.Value.Equal(expectedTime))
					assert.True(t, i.Param.IsSet)
					return nil, nil
				})
			},
			URL:    "/test?param=2023-01-01T12:00:00Z",
			Method: http.MethodGet,
		},
		{
			Name: "param-deepObject-struct",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Test struct {
						Int     int     `json:"int"`
						Uint    uint    `json:"uint"`
						Float   float64 `json:"float"`
						Bool    bool    `json:"bool"`
						String  string  `json:"string"`
						Any     any     `json:"any"`
						Default string  `json:"default,omitempty" default:"foo"`
					} `query:"test,deepObject"`
				}) (*struct{}, error) {
					assert.Equal(t, 1, i.Test.Int)
					assert.Equal(t, uint(12), i.Test.Uint)
					assert.InDelta(t, 123.0, i.Test.Float, 1e-6)
					assert.True(t, i.Test.Bool)
					assert.Equal(t, "foo", i.Test.String)
					assert.Equal(t, "foo", i.Test.Any)
					assert.Equal(t, "foo", i.Test.Default)
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[int]=1&test[uint]=12&test[float]=123.0&test[bool]=true&test[string]=foo&test[any]=foo&test2[foo]=a",
		},
		{
			Name: "param-numeric-overflow",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test/{uint}",
				}, func(ctx context.Context, i *struct {
					Uint  uint8           `path:"uint"`
					Int   int8            `query:"int"`
					Float float32         `query:"float"`
					Map   map[string]int8 `query:"map,deepObject"`
				}) (*struct{}, error) {
					t.Fatal("handler should not be called")
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test/256?int=128&float=1e39&map[a]=-129",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), `"location":"path.uint"`)
				assert.Contains(t, resp.Body.String(), `"location":"query.int"`)
				assert.Contains(t, resp.Body.String(), `"location":"query.float"`)
				assert.Contains(t, resp.Body.String(), `"location":"query.map.a"`)
			},
		},
		{
			Name: "request-body-small-int-out-of-range",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Body struct {
						Int  int8   `json:"int"`
						Uint uint16 `json:"uint"`
					}
				}) (*struct{}, error) {
					t.Fatal("handler should not be called")
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/test",
			Body:   `{"int":128,"uint":65536}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), `"message":"expected number <= 127","location":"body.int"`)
				assert.Contains(t, resp.Body.String(), `"message":"expected number <= 65535","location":"body.uint"`)
			},
		},
		{
			Name: "param-deepObject-map-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Test map[string]string `query:"test,deepObject" required:"true"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "required query parameter is missing")
			},
		},
		{
			Name: "param-deepObject-map",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Test map[string]string `query:"test,deepObject"`
				}) (*struct{}, error) {
					assert.Equal(t, "foo_a", i.Test["a"])
					assert.Equal(t, "foo_b", i.Test["b"])
					assert.Equal(t, "foo_c", i.Test["c"])
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[a]=foo_a&test[b]=foo_b&test[c]=foo_c",
		},
		{
			Name: "param-deepObject-map-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Test map[string]int `query:"test,deepObject"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[a]=foo_a",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "invalid integer")
			},
		},
		{
			Name: "param-deepObject-struct-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, i *struct {
					Test struct {
						Int   int       `json:"int"`
						Uint  uint      `json:"uint"`
						Float float64   `json:"float"`
						Bool  bool      `json:"bool"`
						Date  time.Time `json:"date"`
					} `query:"test,deepObject"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[int]=a&test[uint]=a&test[float]=a&test[bool]=a&test[date]=a",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "invalid integer")
				assert.Contains(t, resp.Body.String(), "invalid float")
				assert.Contains(t, resp.Body.String(), "invalid boolean")
				assert.Contains(t, resp.Body.String(), "unsupported type")
			},
		},
		{
			Name: "request-body",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					RawBody []byte
					Body    struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					assert.JSONEq(t, `{"name":"foo"}`, string(input.RawBody))
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})

				content := api.OpenAPI().Paths["/body"].Put.RequestBody.Content
				assert.Len(t, content, 1)
				assert.NotNil(t, content["application/json"])
			},
			Method: http.MethodPut,
			URL:    "/body",
			// Headers: map[string]string{"Content-Type": "application/json"},
			Body: `{"name":"foo"}`,
		},
		{
			// Media types are case-insensitive (RFC 9110 §8.3.1). A client sending
			// e.g. `Application/Json` must still be matched to the registered
			// `application/json` format rather than rejected with 415.
			Name: "request-body-content-type-case-insensitive",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/body",
			Headers: map[string]string{"Content-Type": "Application/Json; charset=UTF-8"},
			Body:    `{"name":"foo"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
			},
		},
		{
			Name: "request-body-embed",
			Register: func(t *testing.T, api huma.API) {
				type Input struct {
					RawBody []byte
					Body    struct {
						Name string `json:"name"`
					}
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Input
				}) (*struct{}, error) {
					assert.JSONEq(t, `{"name":"foo"}`, string(input.RawBody))
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"foo"}`,
		},
		{
			Name: "request-body-description",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
					RequestBody: &huma.RequestBody{
						Description: "A description",
					},
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})
				// Note: the description should be set, but *also* the generated
				// schema should be present since we didn't set it up ourselves.
				b, _ := api.OpenAPI().Paths["/body"].Put.RequestBody.MarshalJSON()
				assert.JSONEq(t, `{
					"description": "A description",
					"required": true,
					"content": {
						"application/json": {
							"schema": {
								"$ref": "#/components/schemas/Request"
							}
						}
					}
				}`, string(b))
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"foo"}`,
		},
		{
			Name: "request-body-examples",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
					RequestBody: &huma.RequestBody{
						Description: "A description",
						Content: map[string]*huma.MediaType{
							"application/json": {
								Examples: map[string]*huma.Example{
									"Example 1": {
										Summary: "Example summary",
										Value: struct {
											Name string `json:"name"`
										}{
											Name: "foo",
										},
									},
									"Example 2": {
										Summary: "Example summary",
										Value: struct {
											Name string `json:"name"`
										}{
											Name: "bar",
										},
									},
								},
							},
						},
					},
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})
				b, _ := api.OpenAPI().Paths["/body"].Put.RequestBody.MarshalJSON()
				assert.JSONEq(t, `{
					"description": "A description",
					"required": true,
					"content": {
						"application/json": {
							"examples": {
								"Example 1": {
									"summary": "Example summary",
									"value": {
										"name": "foo"
									}
								},
								"Example 2": {
									"summary": "Example summary",
									"value": {
										"name": "bar"
									}
								}
							},
							"schema": {
								"$ref": "#/components/schemas/Request"
							}
						}
					}
				}`, string(b))
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"foo"}`,
		},
		{
			Name: "request-body-nested-struct-readOnly",
			Register: func(t *testing.T, api huma.API) {
				type NestedStruct struct {
					Foo struct {
						Bar string `json:"bar"`
					} `json:"foo" readOnly:"true"`
					Value string `json:"value"`
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body *NestedStruct
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPost,
			URL:    "/body",
			Body:   `{"value":"test"}`,
		},
		{
			Name: "request-body-defaults",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						// Test defaults for primitive types.
						Name  string `json:"name,omitempty" default:"Huma"`
						Count int    `json:"count,omitempty" default:"5"`
						// Test defaults for slices of primitives.
						Tags    []string `json:"tags,omitempty" default:"foo, bar"`
						Numbers []int    `json:"numbers,omitempty" default:"[1, 2, 3]"`
						// Test defaults for fields within slices of structs.
						Items []struct {
							ID       int  `json:"id"`
							Verified bool `json:"verified,omitempty" default:"true"`
						} `json:"items,omitempty"`
						// Test defaults for fields in the same linked struct. Even though
						// we have seen the struct before we still need to set the default
						// since it's a new/different field.
						S1 StructWithDefaultField `json:"s1,omitzero"`
						S2 StructWithDefaultField `json:"s2,omitzero"`
					}
				}) (*struct{}, error) {
					assert.Equal(t, "Huma", input.Body.Name)
					assert.Equal(t, 5, input.Body.Count)
					assert.Equal(t, []string{"foo", "bar"}, input.Body.Tags)
					assert.Equal(t, []int{1, 2, 3}, input.Body.Numbers)
					assert.Equal(t, 1, input.Body.Items[0].ID)
					assert.True(t, input.Body.Items[0].Verified)
					assert.Equal(t, "default", input.Body.S1.Field)
					assert.Equal(t, "default", input.Body.S2.Field)
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"items": [{"id": 1}]}`,
		},
		{
			Name: "request-body-pointer-defaults",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						// Test defaults for primitive types.
						Name    *string `json:"name,omitempty" default:"Huma"`
						Enabled *bool   `json:"enabled,omitempty" default:"true"`
						// Test defaults for slices of primitives.
						Tags    []*string `json:"tags,omitempty" default:"foo, bar"`
						Numbers []*int    `json:"numbers,omitempty" default:"[1, 2, 3]"`
						// Test defaults for fields within slices of structs.
						Items []*struct {
							ID       int   `json:"id"`
							Verified *bool `json:"verified,omitempty" default:"true"`
						} `json:"items,omitempty"`
					}
				}) (*struct{}, error) {
					assert.Equal(t, "Huma", *input.Body.Name)
					assert.True(t, *input.Body.Enabled)
					assert.Equal(t, []*string{new("foo"), new("bar")}, input.Body.Tags)
					assert.Equal(t, []*int{new(1), new(2), new(3)}, input.Body.Numbers)
					assert.Equal(t, 1, input.Body.Items[0].ID)
					assert.True(t, *input.Body.Items[0].Verified)
					assert.Equal(t, 2, input.Body.Items[1].ID)
					assert.False(t, *input.Body.Items[1].Verified)
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"items": [{"id": 1}, {"id": 2, "verified": false}]}`,
		},
		{
			Name: "request-body-pointer-defaults-set",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						// Test defaults for primitive types.
						Name    *string `json:"name,omitempty" default:"Huma"`
						Enabled *bool   `json:"enabled,omitempty" default:"true"`
					}
				}) (*struct{}, error) {
					// Ensure we can send the zero value and it doesn't get overridden.
					assert.Empty(t, *input.Body.Name)
					assert.False(t, *input.Body.Enabled)
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name": "", "enabled": false}`,
		},
		{
			Name: "request-body-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusBadRequest, resp.Code)
			},
		},
		{
			Name: "request-body-case-variant-validated",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Role string `json:"role" enum:"viewer,editor"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"role":"viewer","Role":"admin"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), `"location":"body.role"`)
			},
		},
		{
			Name: "request-body-duplicate-key",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Inner *struct {
							A int `json:"a,omitempty" maximum:"5"`
						} `json:"inner,omitempty"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"inner":{"a":9},"inner":{}}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusBadRequest, resp.Code)
				assert.Contains(t, resp.Body.String(), "duplicate object key")
			},
		},
		{
			Name: "body-example-promoted-to-media-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					} `example:"{\"name\": \"world\"}"`
				}) (*struct {
					Body struct {
						ID string `json:"id"`
					} `example:"{\"id\": \"abc\"}"`
				}, error) {
					return nil, nil
				})
				op := api.OpenAPI().Paths["/body"].Put
				assert.Equal(t, map[string]any{"name": "world"}, op.RequestBody.Content["application/json"].Example)
				assert.Equal(t, map[string]any{"id": "abc"}, op.Responses["200"].Content["application/json"].Example)
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name": "world"}`,
		},
		{
			Name: "request-body-nameHint",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					} `nameHint:"ANameHint"`
				}) (*struct{}, error) {
					return nil, nil
				})
				assert.Equal(t, "#/components/schemas/ANameHint", api.OpenAPI().Paths["/body"].Put.RequestBody.Content["application/json"].Schema.Ref)
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name": "Name"}`,
		},
		{
			Name: "request-body-custom-schema",
			Register: func(t *testing.T, api huma.API) {
				api.OpenAPI().Components.Schemas.Map()["Dummy"] = &huma.Schema{
					Type: huma.TypeObject,
					Properties: map[string]*huma.Schema{
						"name": {Type: huma.TypeString},
					},
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
					RequestBody: &huma.RequestBody{
						Content: map[string]*huma.MediaType{
							"application/json": {
								Schema: &huma.Schema{
									Ref: "#/components/schemas/Dummy",
								},
							},
						},
					},
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
				assert.Equal(t, "#/components/schemas/Dummy", api.OpenAPI().Paths["/body"].Put.RequestBody.Content["application/json"].Schema.Ref)
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name": "Name"}`,
		},
		{
			Name: "request-body-embed-struct",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					BodyContainer
				}) (*struct{}, error) {
					assert.Equal(t, "Name", input.Body.Name)
					return nil, nil
				})
			},
			Method: http.MethodPost,
			URL:    "/body",
			Body:   `{"name": "Name"}`,
		},
		{
			Name: "request-ptr-body-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body *struct {
						Name string `json:"name"`
					} `required:"true"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusBadRequest, resp.Code)
			},
		},
		{
			Name: "request-body-too-large",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/body",
					MaxBodyBytes: 1,
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   "foobarbaz",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
			},
		},
		{
			Name: "request-body-at-limit",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/body",
					MaxBodyBytes: 12,
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"x"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// Body length equals the limit.
				assert.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
			},
		},
		{
			Name: "request-body-one-over-limit",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/body",
					MaxBodyBytes: 11,
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"x"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
			},
		},
		{
			Name: "request-body-raw-too-large-default",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/raw",
					// MaxBodyBytes omitted: the 1 MiB default applies.
				}, func(ctx context.Context, input *struct {
					RawBody []byte `contentType:"application/octet-stream"`
				}) (*struct{}, error) {
					t.Fatal("handler should not be called")
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/raw",
			Headers: map[string]string{"Content-Type": "application/octet-stream"},
			Body:    strings.Repeat("a", 1024*1024+1),
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-at-limit",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPost,
					Path:         "/upload",
					MaxBodyBytes: int64(len(smallMultipartBody)),
				}, func(ctx context.Context, input *struct {
					RawBody multipart.Form
				}) (*struct{}, error) {
					assert.Equal(t, []string{"hello"}, input.RawBody.Value["f"])
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=B"},
			Body:    smallMultipartBody,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
			},
		},
		{
			Name: "request-body-multipart-too-large",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPost,
					Path:         "/upload",
					MaxBodyBytes: int64(len(smallMultipartBody)) - 1,
				}, func(ctx context.Context, input *struct {
					// The resolver error must not override the 413.
					ResolverCustomStatus
					RawBody multipart.Form
				}) (*struct{}, error) {
					t.Fatal("handler should not be called")
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=B"},
			Body:    smallMultipartBody,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
				assert.Contains(t, resp.Body.String(), fmt.Sprintf("limit=%d bytes", len(smallMultipartBody)-1))
			},
		},
		{
			Name: "request-body-unlimited",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/body",
					MaxBodyBytes: -1,
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"` + strings.Repeat("x", 1<<20+1) + `"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
			},
		},
		{
			Name: "request-body-upstream-limit",
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					next(limitedBodyContext{ctx})
				})
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/body",
					MaxBodyBytes: -1,
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   `{"name":"x"}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
				assert.Contains(t, resp.Body.String(), "limit=5 bytes")
			},
		},
		{
			Name: "request-body-raw-unlimited",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:       http.MethodPut,
					Path:         "/raw",
					MaxBodyBytes: -1,
				}, func(ctx context.Context, input *struct {
					RawBody []byte `contentType:"application/octet-stream"`
				}) (*struct{}, error) {
					assert.Len(t, input.RawBody, 2*1024*1024)
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/raw",
			Headers: map[string]string{"Content-Type": "application/octet-stream"},
			Body:    strings.Repeat("a", 2*1024*1024),
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
			},
		},
		{
			Name: "request-body-bad-json",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/body",
			Body:   "{{{",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusBadRequest, resp.Code)
			},
		},
		{
			Name: "request-body-unsupported-media-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/body",
				}, func(ctx context.Context, input *struct {
					RawBody []byte
					Body    struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					assert.JSONEq(t, `{"name":"foo"}`, string(input.RawBody))
					assert.Equal(t, "foo", input.Body.Name)
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/body",
			Headers: map[string]string{"Content-Type": "application/foo"},
			Body:    `abcd`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnsupportedMediaType, resp.Code)
			},
		},
		{
			Name: "request-body-file-upload",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/file",
				}, func(ctx context.Context, input *struct {
					RawBody []byte `contentType:"application/foo"`
				}) (*struct{}, error) {
					assert.Equal(t, `some-data`, string(input.RawBody))
					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a binary upload. This enables
				// generated documentation to show a file upload button.
				assert.Equal(t, "binary", api.OpenAPI().Paths["/file"].Put.RequestBody.Content["application/foo"].Schema.Format)
			},
			Method:  http.MethodPut,
			URL:     "/file",
			Headers: map[string]string{"Content-Type": "application/foo"},
			Body:    `some-data`,
		},
		{
			Name: "request-body-multipart-json-struct",
			Register: func(t *testing.T, api huma.API) {
				type User struct {
					Name  string `json:"name"`
					Email string `json:"email"`
					Age   int    `json:"age"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						UserData User          `form:"user" contentType:"application/json" required:"true"`
						File     huma.FormFile `form:"file" contentType:"text/plain"`
					}]
				}) (*struct{}, error) {
					data := input.RawBody.Data()

					// Verify the struct was correctly deserialized from JSON
					assert.Equal(t, "John Doe", data.UserData.Name)
					assert.Equal(t, "john@example.com", data.UserData.Email)
					assert.Equal(t, 30, data.UserData.Age)

					// Verify the file was also processed correctly
					assert.Equal(t, "test.txt", data.File.Filename)
					content, err := io.ReadAll(data.File)
					require.NoError(t, err)
					assert.Equal(t, "Hello World", string(content))

					return nil, nil
				})

				// The generated encoding must advertise the JSON content type so
				// the published spec matches how the field is actually parsed.
				mpContent := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "application/json", mpContent.Encoding["user"].ContentType)
				assert.Equal(t, "text/plain", mpContent.Encoding["file"].ContentType)
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="user"
Content-Type: application/json

{"name": "John Doe", "email": "john@example.com", "age": 30}
--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello World
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-json-struct-invalid-json",
			Register: func(t *testing.T, api huma.API) {
				type User struct {
					Name  string `json:"name"`
					Email string `json:"email" format:"email"`
					Age   int    `json:"age"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						UserData User          `form:"user" contentType:"application/json" required:"true"`
						File     huma.FormFile `form:"file" contentType:"text/plain"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="user"
Content-Type: application/json

this is not valid json
--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello World
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "form.user", errors.Errors[0].Location)
				}
			},
		},
		{
			Name: "request-body-multipart-json-struct-invalid-data",
			Register: func(t *testing.T, api huma.API) {
				type User struct {
					Name  string `json:"name"`
					Email string `json:"email" format:"email"`
					Age   int    `json:"age"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						UserData User          `form:"user" contentType:"application/json" required:"true"`
						File     huma.FormFile `form:"file" contentType:"text/plain"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="user"
Content-Type: application/json

{"name": "John Doe", "email": "SOME INVALID EMAIL", "age": 30}
--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello World
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "form.user.email", errors.Errors[0].Location)
				}
			},
		},
		{
			Name: "request-body-multipart-json-struct-default-set",
			Register: func(t *testing.T, api huma.API) {
				type User struct {
					Name  string `json:"name,omitempty" default:"Default Name"`
					Email string `json:"email,omitempty" format:"email"`
					Age   *int   `json:"age,omitempty" default:"25"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						UserData User          `form:"user" contentType:"application/json" required:"true"`
						File     huma.FormFile `form:"file" contentType:"text/plain"`
					}]
				}) (*struct{}, error) {
					data := input.RawBody.Data()

					// Verify the struct was correctly deserialized from JSON
					assert.Equal(t, "Default Name", data.UserData.Name)
					assert.Equal(t, 25, *data.UserData.Age)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="user"
Content-Type: application/json

{}
--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello World
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-json-array",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Numbers []int    `form:"numbers" contentType:"application/json"`
						Tags    []string `form:"tags" contentType:"application/json"`
						Count   int      `form:"count" contentType:"application/json"`
						Active  bool     `form:"active" contentType:"application/json"`
					}]
				}) (*struct{}, error) {
					data := input.RawBody.Data()

					// Verify arrays were correctly deserialized from JSON
					assert.Equal(t, []int{1, 2, 3, 4, 5}, data.Numbers)
					assert.Equal(t, []string{"tag1", "tag2", "tag3"}, data.Tags)

					// Verify scalar types were correctly deserialized from JSON
					assert.Equal(t, 42, data.Count)
					assert.True(t, data.Active)

					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="numbers"
Content-Type: application/json

[1, 2, 3, 4, 5]
--SimpleBoundary
Content-Disposition: form-data; name="tags"
Content-Type: application/json

["tag1", "tag2", "tag3"]
--SimpleBoundary
Content-Disposition: form-data; name="count"
Content-Type: application/json

42
--SimpleBoundary
Content-Disposition: form-data; name="active"
Content-Type: application/json

true
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-file-decoded",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						HelloWorld   huma.FormFile   `form:"file" contentType:"text/plain" required:"true"`
						Greetings    []huma.FormFile `form:"greetings" contentType:"text/plain" required:"true"`
						NoTagBinding huma.FormFile   `contentType:"text/plain"`
						UnusedField  string          // Ignored altogether
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()

					assert.Equal(t, "text/plain", fileData.HelloWorld.ContentType)
					assert.Equal(t, "test.txt", fileData.HelloWorld.Filename)
					assert.Equal(t, len("Hello, World!"), int(fileData.HelloWorld.Size))
					assert.True(t, fileData.HelloWorld.IsSet)
					b, err := io.ReadAll(fileData.HelloWorld)
					require.NoError(t, err)
					assert.Equal(t, "Hello, World!", string(b))

					assert.Equal(t, "text/plain", fileData.NoTagBinding.ContentType)
					assert.True(t, fileData.NoTagBinding.IsSet)
					b, err = io.ReadAll(fileData.NoTagBinding)
					require.NoError(t, err)
					assert.Equal(t, `Use struct field name as fallback when no "form" tag is provided.`, string(b))

					expected := []string{"Hello", "World"}
					for i, e := range expected {
						assert.Equal(t, "text/plain", fileData.Greetings[i].ContentType)
						assert.Equal(t, fmt.Sprintf("greetings_%d.txt", i+1), fileData.Greetings[i].Filename)
						assert.Equal(t, len(e), int(fileData.Greetings[i].Size))
						assert.True(t, fileData.Greetings[i].IsSet)

						b, err := io.ReadAll(fileData.Greetings[i])
						require.NoError(t, err)
						assert.Equal(t, e, string(b))
					}

					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a multipart/form-data upload with
				// the appropriate schema.
				mpContent := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "text/plain", mpContent.Encoding["file"].ContentType)
				assert.Equal(t, "text/plain", mpContent.Encoding["greetings"].ContentType)
				assert.Equal(t, "object", mpContent.Schema.Type)
				assert.Equal(t, "binary", mpContent.Schema.Properties["file"].Format)
				assert.Equal(t, "binary", mpContent.Schema.Properties["greetings"].Items.Format)

				// Ensure no invalid "in": "form" parameters are present.
				for _, param := range api.OpenAPI().Paths["/upload"].Post.Parameters {
					assert.NotEqual(t, "form", param.In)
				}
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary
Content-Disposition: form-data; name="greetings"; filename="greetings_1.txt"
Content-Type: text/plain

Hello
--SimpleBoundary
Content-Disposition: form-data; name="greetings"; filename="greetings_2.txt"
Content-Type: text/plain

World
--SimpleBoundary
Content-Disposition: form-data; name="NoTagBinding"; filename="notag.txt"
Content-Type: text/plain

Use struct field name as fallback when no "form" tag is provided.
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-file-decoded-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						HelloWorld huma.FormFile   `form:"file" contentType:"text/plain" required:"true"`
						Sentences  []huma.FormFile `form:"greetings" contentType:"text/plain" required:"true"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a multipart/form-data upload with
				// the appropriate schema.
				mpContent := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "text/plain", mpContent.Encoding["file"].ContentType)
				assert.Equal(t, "object", mpContent.Schema.Type)
				assert.Equal(t, "binary", mpContent.Schema.Properties["file"].Format)
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="bad_key_name"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "file", errors.Errors[0].Location)
					assert.Equal(t, "greetings", errors.Errors[1].Location)
				}
			},
		},
		{
			Name: "request-body-multipart-file-decoded-optional",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						HelloWorld huma.FormFile `form:"file" contentType:"text/plain" required:"false"`
					}]
				}) (*struct{}, error) {
					assert.False(t, input.RawBody.Data().HelloWorld.IsSet)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body:    `--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-value-defaults",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Name  string   `form:"name" default:"anon" required:"false"`
						Count int      `form:"count" default:"3" required:"false"`
						Tags  []string `form:"tags" default:"a,b" required:"false"`
						Given string   `form:"given" default:"x" required:"false"`
						Nums  []int    `form:"nums" contentType:"application/json" default:"[1,2]" required:"false"`
					}]
				}) (*struct{}, error) {
					data := input.RawBody.Data()
					assert.Equal(t, "anon", data.Name)
					assert.Equal(t, 3, data.Count)
					assert.Equal(t, []string{"a", "b"}, data.Tags)
					assert.Equal(t, "y", data.Given)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="given"

y
--SimpleBoundary
Content-Disposition: form-data; name="count"


--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-value-default-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Count int `form:"count" default:"3"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body:    `--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				assert.Contains(t, resp.Body.String(), "required form parameter is missing")
			},
		},
		{
			Name: "request-body-multipart-file-decoded-bad-cardinality",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						HelloWorld huma.FormFile `form:"file" contentType:"text/plain" required:"true"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="text.txt"
Content-Type: text/plain

What are you doing here ?
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "file", errors.Errors[0].Location)
				}
			},
		},
		{
			Name: "request-body-multipart-file-decoded-invalid-content-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						// Expecting 'image/png', will receive 'text/plain'
						Image  huma.FormFile   `form:"file" contentType:"image/png"`
						Images []huma.FormFile `form:"file" contentType:"image/png"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				var errors huma.ErrorModel
				err := json.Unmarshal(resp.Body.Bytes(), &errors)
				require.NoError(t, err)
				assert.Len(t, errors.Errors, 2) // Both single and multiple file receiver should fail
				assert.Equal(t, "file", errors.Errors[0].Location)
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-file-decoded-text-value-sent-to-file-field",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Avatar huma.FormFile `form:"avatar" contentType:"image/jpeg, image/png"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="avatar"

test
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// Should return validation error, not panic
				var errors huma.ErrorModel
				err := json.Unmarshal(resp.Body.Bytes(), &errors)
				require.NoError(t, err)
				assert.Equal(t, "File required", errors.Errors[0].Message)
				assert.Equal(t, "avatar", errors.Errors[0].Location)
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-file-decoded-text-value-sent-to-optional-file-field",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Avatar huma.FormFile `form:"avatar" contentType:"image/jpeg, image/png" required:"false"`
					}]
				}) (*struct{}, error) {
					// Field should be empty, not panic
					assert.False(t, input.RawBody.Data().Avatar.IsSet)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="avatar"

test
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// Should succeed - optional field just stays empty (returns 204 No Content)
				assert.Equal(t, http.StatusNoContent, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-file-decoded-content-type-default",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						// No contentType tag: default to "application/octet-stream"
						Image huma.FormFile `form:"file" required:"true"`
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()
					b, err := io.ReadAll(fileData.Image.File)
					require.NoError(t, err)
					assert.Equal(t, "console.log('Hello, World!')", string(b))
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.js"
Content-Type: text/javascript

console.log('Hello, World!')
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-file-decoded-content-type-wildcard",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						File huma.FormFile `form:"file" contentType:"text/*" required:"true"`
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()
					b, err := io.ReadAll(fileData.File)
					require.NoError(t, err)
					assert.Equal(t, "console.log('Hello, World!')", string(b))
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.js"
Content-Type: text/javascript

console.log('Hello, World!')
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-file-decoded-image",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Image huma.FormFile `form:"file" contentType:"image/jpeg,image/png" required:"true"`
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()
					assert.Equal(t, "image/png", fileData.Image.ContentType)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: func() string {
				file, err := os.Open("docs/docs/huma.png")
				require.NoError(t, err)
				b, err := io.ReadAll(file)
				require.NoError(t, err)
				return fmt.Sprintf(`--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.js"
Content-Type: image/png

%s
--SimpleBoundary--`, string(b))
			}(),
		},
		{
			Name: "request-body-multipart-file-decoded-image-detect-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						Image huma.FormFile `form:"file" contentType:"image/jpeg,image/png" required:"true"`
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()
					assert.Equal(t, "image/png", fileData.Image.ContentType)
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: func() string {
				file, err := os.Open("docs/docs/huma.png")
				require.NoError(t, err)
				b, err := io.ReadAll(file)
				require.NoError(t, err)
				return fmt.Sprintf(`--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.js"

%s
--SimpleBoundary--`, string(b))
			}(),
		},
		{
			Name: "request-body-multipart-file",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody multipart.Form
				}) (*struct{}, error) {
					for name, fh := range input.RawBody.File {
						for _, f := range fh {
							r, err := f.Open()
							require.NoError(t, err)

							b, err := io.ReadAll(r)
							require.NoError(t, err)

							_ = r.Close()

							assert.Equal(t, "test.txt", f.Filename)
							assert.Equal(t, "text/plain", f.Header.Get("Content-Type"))
							assert.Equal(t, "Hello, World!", string(b))
						}
						assert.Equal(t, "file", name)
					}
					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a multipart/form-data upload with
				// the appropriate schema.
				mpContent := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "object", mpContent.Schema.Type)
				assert.Equal(t, "binary", mpContent.Schema.Properties["filename"].Format)

				// Multipart is exempt from the body defaults.
				op := api.OpenAPI().Paths["/upload"].Post
				assert.Zero(t, op.BodyReadTimeout)
				assert.Zero(t, op.MaxBodyBytes)
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-files",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload-files",
				}, func(ctx context.Context, input *struct {
					RawBody multipart.Form
				}) (*struct{}, error) {
					for name, fh := range input.RawBody.File {
						for _, f := range fh {
							r, err := f.Open()
							require.NoError(t, err)

							b, err := io.ReadAll(r)
							require.NoError(t, err)

							_ = r.Close()

							// get the last char of name
							index := name[len(name)-1:]
							assert.Equal(t, "example"+index+".txt", f.Filename)
							assert.Equal(t, "text/plain", f.Header.Get("Content-Type"))
							assert.Equal(t, "Content of example"+index+".txt.", string(b))
						}
					}
					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a multipart/form-data upload with
				// the appropriate schema.
				mpContent := api.OpenAPI().Paths["/upload-files"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "object", mpContent.Schema.Type)
				assert.Equal(t, "binary", mpContent.Schema.Properties["filename"].Format)
			},
			Method:  http.MethodPost,
			URL:     "/upload-files",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=AnotherBoundary"},
			Body: `--AnotherBoundary
Content-Disposition: form-data; name="file1"; filename="example1.txt"
Content-Type: text/plain

Content of example1.txt.
--AnotherBoundary
Content-Disposition: form-data; name="file2"; filename="example2.txt"
Content-Type: text/plain

Content of example2.txt.
--AnotherBoundary--`,
		},
		{
			Name: "request-body-multipart-wrong-content-type",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody multipart.Form
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "wrong/type"},
			Body:    `some-data`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-invalid-data",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody multipart.Form
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPut,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body:    `invalid`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
			},
		},
		{
			Name: "request-body-multipart-file-decoded-with-formvalue-required",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						HelloWorld huma.FormFile `form:"file" contentType:"text/plain"`
						MyString   string        `form:"myString" required:"true"`
						MyStrings  []string      `form:"myStrings" required:"true"`
						MyInt      int           `form:"myInt" required:"true"`
						MyInts     []int         `form:"myInts" required:"true"`
					}]
				}) (*struct{}, error) {
					fileData := input.RawBody.Data()

					assert.Equal(t, "text/plain", fileData.HelloWorld.ContentType)
					assert.Equal(t, "test.txt", fileData.HelloWorld.Filename)
					assert.Equal(t, len("Hello, World!"), int(fileData.HelloWorld.Size))
					assert.True(t, fileData.HelloWorld.IsSet)
					b, err := io.ReadAll(fileData.HelloWorld)
					require.NoError(t, err)
					assert.Equal(t, "Hello, World!", string(b))

					assert.Equal(t, "Some string", fileData.MyString)
					assert.Equal(t, []string{"Some other string"}, fileData.MyStrings)
					assert.Equal(t, 42, fileData.MyInt)
					assert.Equal(t, []int{1, 2}, fileData.MyInts)
					return nil, nil
				})

				// Ensure OpenAPI spec is listed as a multipart/form-data upload with
				// the appropriate schema.
				mpContent := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"]
				assert.Equal(t, "text/plain", mpContent.Encoding["file"].ContentType)
				assert.Equal(t, "text/plain", mpContent.Encoding["myString"].ContentType)
				assert.Equal(t, "string", mpContent.Schema.Properties["myString"].Type)
				assert.Contains(t, mpContent.Schema.Required, "myString")
				assert.Equal(t, "array", mpContent.Schema.Properties["myStrings"].Type)
				assert.Equal(t, "string", mpContent.Schema.Properties["myStrings"].Items.Type)
				assert.Contains(t, mpContent.Schema.Required, "myStrings")
				assert.Equal(t, "integer", mpContent.Schema.Properties["myInt"].Type)
				assert.Contains(t, mpContent.Schema.Required, "myInt")
				assert.Equal(t, "array", mpContent.Schema.Properties["myInts"].Type)
				assert.Equal(t, "integer", mpContent.Schema.Properties["myInts"].Items.Type)
				assert.Contains(t, mpContent.Schema.Required, "myInts")
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="file"; filename="test.txt"
Content-Type: text/plain

Hello, World!
--SimpleBoundary
Content-Disposition: form-data; name="myString"
Content-Type: text/plain

Some string
--SimpleBoundary
Content-Disposition: form-data; name="myStrings"
Content-Type: text/plain

Some other string
--SimpleBoundary
Content-Disposition: form-data; name="myInt"
Content-Type: text/plain

42
--SimpleBoundary
Content-Disposition: form-data; name="myInts"
Content-Type: text/plain

1
--SimpleBoundary
Content-Disposition: form-data; name="myInts"
Content-Type: text/plain

2
--SimpleBoundary--`,
		},
		{
			Name: "request-body-multipart-file-decoded-with-formvalue-required-missing",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						MyString string `form:"myString" required:"true"`
						MyInt    int    `form:"myInt" required:"true"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body:    `--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "form.myString", errors.Errors[0].Location)
					assert.Equal(t, "form.myInt", errors.Errors[1].Location)
				}
			},
		},
		{
			Name: "request-body-multipart-file-decoded-with-formvalue-invalid",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/upload",
				}, func(ctx context.Context, input *struct {
					RawBody huma.MultipartFormFiles[struct {
						MyString   string `form:"myString" maxLength:"3"`
						MyInt      int    `form:"myInt" minimum:"500"`
						MyOtherInt int    `form:"myOtherInt"`
					}]
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodPost,
			URL:     "/upload",
			Headers: map[string]string{"Content-Type": "multipart/form-data; boundary=SimpleBoundary"},
			Body: `--SimpleBoundary
Content-Disposition: form-data; name="myString"
Content-Type: text/plain

Your favorite sender
--SimpleBoundary
Content-Disposition: form-data; name="myInt"
Content-Type: text/plain

42
--SimpleBoundary
Content-Disposition: form-data; name="myOtherInt"
Content-Type: text/plain

1
--SimpleBoundary
Content-Disposition: form-data; name="myOtherInt"
Content-Type: text/plain

2
--SimpleBoundary--`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				if ok := assert.Equal(t, http.StatusUnprocessableEntity, resp.Code); ok {
					var errors huma.ErrorModel
					err := json.Unmarshal(resp.Body.Bytes(), &errors)
					require.NoError(t, err)
					assert.Equal(t, "form.myString", errors.Errors[0].Location)
					assert.Contains(t, errors.Errors[0].Message, "expected length \u003c= 3")
					assert.Equal(t, "form.myInt", errors.Errors[1].Location)
					assert.Contains(t, errors.Errors[1].Message, "expected number \u003e= 500")
					assert.Equal(t, "form.myOtherInt", errors.Errors[2].Location)
					assert.Contains(t, errors.Errors[2].Message, "expected at most one value, but received multiple values")
				}
			},
		},
		{
			Name: "handler-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/error",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, huma.Error403Forbidden("nope")
				})
			},
			Method: http.MethodGet,
			URL:    "/error",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusForbidden, resp.Code)
			},
		},
		{
			Name: "handler-wrapped-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/error",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, fmt.Errorf("wrapped: %w", huma.Error403Forbidden("nope"))
				})
			},
			Method: http.MethodGet,
			URL:    "/error",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusForbidden, resp.Code)
			},
		},
		{
			Name: "handler-generic-error",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/error",
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, errors.New("whoops")
				})
			},
			Method: http.MethodGet,
			URL:    "/error",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusInternalServerError, resp.Code)
			},
		},
		{
			Name: "response-headers",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Str          string      `header:"str"`
					Int          int         `header:"int"`
					Uint         uint        `header:"uint"`
					Float        float64     `header:"float"`
					Bool         bool        `header:"bool"`
					Date         time.Time   `header:"date"`
					Empty        string      `header:"empty"`
					CustomTime   time.Time   `header:"custom-time" timeFormat:"2006-01-02"`
					ZonedDate    time.Time   `header:"zoned-date"`
					ZonedCustom  time.Time   `header:"zoned-custom" timeFormat:"15:04 -0700"`
					PtrDate      *time.Time  `header:"ptr-date"`
					SliceDates   []time.Time `header:"slice-dates"`
					WithoutTag   string      // No header tag - SHOULD be set as a header using field name.
					LastModified time.Time   // No header tag - SHOULD be set as a header using field name.
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-headers",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					zoned := time.Date(2023, 1, 1, 13, 0, 0, 0, time.FixedZone("CET", 3600))
					return &Resp{
						Str:          "str",
						Int:          1,
						Uint:         2,
						Float:        3.45,
						Bool:         true,
						Date:         time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC),
						CustomTime:   time.Date(2023, 6, 15, 10, 30, 0, 0, time.UTC),
						ZonedDate:    time.Date(2023, 1, 1, 13, 0, 0, 0, time.FixedZone("CET", 3600)),
						ZonedCustom:  time.Date(2023, 1, 1, 13, 0, 0, 0, time.FixedZone("CET", 3600)),
						PtrDate:      &zoned,
						SliceDates:   []time.Time{zoned, zoned.Add(time.Hour)},
						WithoutTag:   "without-tag-value",
						LastModified: time.Date(2023, 6, 15, 10, 30, 0, 0, time.UTC),
					}, nil
				})

				headers := api.OpenAPI().Paths["/response-headers"].Get.Responses["204"].Headers

				// Surface-level fields with explicit tags should be documented.
				assert.NotNil(t, headers["str"])
				assert.NotNil(t, headers["int"])
				assert.NotNil(t, headers["uint"])
				assert.NotNil(t, headers["float"])
				assert.NotNil(t, headers["bool"])
				assert.NotNil(t, headers["date"])
				assert.NotNil(t, headers["empty"])
				assert.NotNil(t, headers["custom-time"])

				// Surface-level fields without tags should be documented using field name.
				assert.NotNil(t, headers["WithoutTag"])
				assert.NotNil(t, headers["LastModified"])
			},
			Method: http.MethodGet,
			URL:    "/response-headers",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)

				// Surface-level fields with explicit tags should be set.
				assert.Equal(t, "str", resp.Header().Get("Str"))
				assert.Equal(t, "1", resp.Header().Get("Int"))
				assert.Equal(t, "2", resp.Header().Get("Uint"))
				assert.Equal(t, "3.45", resp.Header().Get("Float"))
				assert.Equal(t, "true", resp.Header().Get("Bool"))
				assert.Equal(t, "Sun, 01 Jan 2023 12:00:00 GMT", resp.Header().Get("Date"))
				assert.Empty(t, resp.Header().Values("Empty"))
				assert.Equal(t, "2023-06-15", resp.Header().Get("Custom-Time"))
				assert.Equal(t, "Sun, 01 Jan 2023 12:00:00 GMT", resp.Header().Get("Zoned-Date"))
				assert.Equal(t, "13:00 +0100", resp.Header().Get("Zoned-Custom"))
				assert.Equal(t, "Sun, 01 Jan 2023 12:00:00 GMT", resp.Header().Get("Ptr-Date"))
				assert.Equal(t, []string{"Sun, 01 Jan 2023 12:00:00 GMT", "Sun, 01 Jan 2023 13:00:00 GMT"}, resp.Header().Values("Slice-Dates"))

				// Surface-level fields without tags should be set using field name.
				assert.Equal(t, "without-tag-value", resp.Header().Get("WithoutTag"))
				assert.Equal(t, "Thu, 15 Jun 2023 10:30:00 GMT", resp.Header().Get("LastModified"))
			},
		},
		{
			Name: "response-headers-hidden",
			Register: func(t *testing.T, api huma.API) {
				type HiddenHeaders struct {
					HiddenWithTag    string `header:"X-Hidden-With-Tag"`
					HiddenWithoutTag string // No header tag - should be set as header using field name.
				}

				type Resp struct {
					*HiddenHeaders `hidden:"true"`

					VisibleWithTag    string    `header:"X-Visible-With-Tag"`
					VisibleWithoutTag string    // No header tag - SHOULD be set as a header using field name.
					LastModified      time.Time // No header tag - SHOULD be set as a header using field name.
					Body              struct {
						Message string `json:"message"`
					}
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-headers-hidden",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					return &Resp{
						HiddenHeaders: &HiddenHeaders{
							HiddenWithTag:    "hidden-with-tag-value",
							HiddenWithoutTag: "should-be-header",
						},
						VisibleWithTag:    "visible-with-tag-value",
						VisibleWithoutTag: "visible-without-tag-value",
						LastModified:      time.Date(2023, 6, 15, 10, 30, 0, 0, time.UTC),
						Body: struct {
							Message string `json:"message"`
						}{
							Message: "Hello",
						},
					}, nil
				})

				headers := api.OpenAPI().Paths["/response-headers-hidden"].Get.Responses["200"].Headers

				// Hidden headers should NOT appear in OpenAPI documentation.
				assert.Nil(t, headers["X-Hidden-With-Tag"], "hidden header with tag should not appear in OpenAPI docs")
				assert.Nil(t, headers["HiddenWithoutTag"], "hidden header without tag should not appear in OpenAPI docs")

				// Visible surface-level fields should appear in OpenAPI documentation.
				assert.NotNil(t, headers["X-Visible-With-Tag"], "visible header with tag should appear in OpenAPI docs")
				assert.NotNil(t, headers["VisibleWithoutTag"], "visible header without tag should appear in OpenAPI docs")
				assert.NotNil(t, headers["LastModified"], "visible time header should appear in OpenAPI docs")
			},
			Method: http.MethodGet,
			URL:    "/response-headers-hidden",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)

				// Hidden headers with explicit tag SHOULD still be sent at runtime.
				assert.Equal(t, "hidden-with-tag-value", resp.Header().Get("X-Hidden-With-Tag"))

				// Hidden headers without tag SHOULD still be sent at runtime using field name.
				assert.Equal(t, "should-be-header", resp.Header().Get("HiddenWithoutTag"))

				// Visible surface-level fields should be sent at runtime.
				assert.Equal(t, "visible-with-tag-value", resp.Header().Get("X-Visible-With-Tag"))
				assert.Equal(t, "visible-without-tag-value", resp.Header().Get("VisibleWithoutTag"))
				assert.Equal(t, "Thu, 15 Jun 2023 10:30:00 GMT", resp.Header().Get("LastModified"))
			},
		},
		{
			Name: "response-cookie",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					SetCookie http.Cookie `header:"Set-Cookie"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-cookie",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.SetCookie = http.Cookie{
						Name:  "foo",
						Value: "bar",
					}
					return resp, nil
				})

				// `http.Cookie` should be treated as a string.
				assert.Equal(t, "string", api.OpenAPI().Paths["/response-cookie"].Get.Responses["204"].Headers["Set-Cookie"].Schema.Type)
			},
			Method: http.MethodGet,
			URL:    "/response-cookie",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
				assert.Equal(t, "foo=bar", resp.Header().Get("Set-Cookie"))
			},
		},
		{
			Name: "response-cookies",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					SetCookie []http.Cookie `header:"Set-Cookie"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-cookies",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.SetCookie = []http.Cookie{
						{
							Name:  "foo",
							Value: "bar",
						},
						{
							Name:  "baz",
							Value: "123",
						},
					}
					return resp, nil
				})

				// `[]http.Cookie` should be treated as a string.
				assert.Equal(t, "string", api.OpenAPI().Paths["/response-cookies"].Get.Responses["204"].Headers["Set-Cookie"].Schema.Type)
			},
			Method: http.MethodGet,
			URL:    "/response-cookies",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
				assert.Equal(t, "foo=bar", resp.Header()["Set-Cookie"][0])
				assert.Equal(t, "baz=123", resp.Header()["Set-Cookie"][1])
			},
		},
		{
			Name: "response-custom-content-type",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					ContentType string `header:"Content-Type"`
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-custom-ct",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.ContentType = "application/custom-type"
					return resp, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response-custom-ct",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
				assert.Equal(t, "application/custom-type", resp.Header().Get("Content-Type"))
			},
		},
		{
			Name: "unknown accept header with JSON format fallback",
			Config: huma.Config{
				OpenAPI: &huma.OpenAPI{
					OpenAPI: "3.1.0",
				},
				Formats:          huma.DefaultFormats,
				NoFormatFallback: false, // Explicitly setting false for clarity.
			},
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Value string `json:"value"`
					}
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-accept",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					out := new(Resp)
					out.Body.Value = "hello"
					return out, nil
				})
			},
			Method: http.MethodGet,
			Headers: map[string]string{
				"Accept": "custom/dne",
			},
			URL: "/response-accept",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, "application/json", resp.Header().Get("Content-Type"))
				assert.JSONEq(t, `{"value":"hello"}`, resp.Body.String())
			},
		},
		{
			Name: "unknown accept header with disabled format fallback returns 406",
			Config: huma.Config{
				OpenAPI: &huma.OpenAPI{
					OpenAPI: "3.1.0",
				},
				Formats:          huma.DefaultFormats,
				NoFormatFallback: true,
			},
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Value string `json:"value"`
					}
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-accept",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					out := new(Resp)
					out.Body.Value = "hello"
					return out, nil
				})
			},
			Method: http.MethodGet,
			Headers: map[string]string{
				"Accept": "custom/dne",
			},
			URL: "/response-accept",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNotAcceptable, resp.Code)
				assert.Equal(t, "application/problem+json", resp.Header().Get("Content-Type"))
				assert.JSONEq(t, `{"title":"Not Acceptable","status":406,"detail":"unable to marshal response","errors":[{"message":"unknown accept content type"}]}`, resp.Body.String())
			},
		},
		{
			Name: "response-body-nameHint",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Greeting string `json:"greeting" `
					} `nameHint:"GreetingResp"`
				}
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.Body.Greeting = "Hello, world!"
					return resp, nil
				})
				assert.Equal(t, "#/components/schemas/GreetingResp", api.OpenAPI().Paths["/response"].Get.Responses["200"].Content["application/json"].Schema.Ref)
			},
			Method: http.MethodGet,
			URL:    "/response",
		},
		{
			Name: "response",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Greeting string `json:"greeting"`
					}
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.Body.Greeting = "Hello, world!"
					return resp, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.JSONEq(t, `{"$schema": "http://localhost/schemas/RespBody.json", "greeting":"Hello, world!"}`, resp.Body.String())
			},
		},
		{
			Name: "response-nil",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Greeting string `json:"greeting"`
					}
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// This should not panic and should return the default status code,
				// which for responses which normally have a body is 200.
				assert.Equal(t, http.StatusOK, resp.Code)
			},
		},
		{
			Name: "response-raw",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body []byte
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-raw",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					return &Resp{Body: []byte("hello")}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response-raw",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, `hello`, resp.Body.String())
			},
		},
		{
			Name: "response-image",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					ContentType string `header:"Content-Type"`
					Body        []byte
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response-image",
					Responses: map[string]*huma.Response{
						"200": {
							Description: "Image response",
							Content: map[string]*huma.MediaType{
								"image/png": {
									Schema: &huma.Schema{Type: "string", Format: "binary"},
								},
							},
						},
					},
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					return &Resp{ContentType: "image/png", Body: []byte("abc")}, nil
				})

				// Ensure the OpenAPI spec is correct.
				assert.Len(t, api.OpenAPI().Paths["/response-image"].Get.Responses["200"].Content, 1)
				assert.NotEmpty(t, api.OpenAPI().Paths["/response-image"].Get.Responses["200"].Content["image/png"])
			},
			Method: http.MethodGet,
			URL:    "/response-image",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, `abc`, resp.Body.String())
			},
		},
		{
			Name: "response-stream",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/stream",
				}, func(ctx context.Context, input *struct{}) (*huma.StreamResponse, error) {
					return &huma.StreamResponse{
						Body: func(ctx huma.Context) {
							writer := ctx.BodyWriter()
							writer.Write([]byte("hel"))
							writer.Write([]byte("lo"))
						},
					}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/stream",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, `hello`, resp.Body.String())
			},
		},
		{
			Name: "response-transform-nil-body",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/transform", func(ctx context.Context, i *struct{}) (*struct {
					Body *struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body *struct {
							Field string `json:"field"`
						}
					}{}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/transform",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
			},
		},
		{
			Name: "response-transform-nil-interface-body",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/transform", func(ctx context.Context, i *struct{}) (*struct {
					Body any
				}, error) {
					return &struct {
						Body any
					}{Body: nil}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/transform",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.JSONEq(t, `null`, resp.Body.String())
			},
		},
		{
			Name: "schema-url-from-x-forwarded-host",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Headers: map[string]string{
				"X-Forwarded-Host": "api.example.com",
			},
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://api.example.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-from-forwarded-header",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Headers: map[string]string{
				"Forwarded": "for=192.0.2.1;host=api.example.com;proto=https",
			},
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://api.example.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-x-forwarded-host-takes-precedence",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Headers: map[string]string{
				"X-Forwarded-Host": "preferred.example.com",
				"Forwarded":        "host=fallback.example.com",
			},
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://preferred.example.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-localhost-fallback",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "http://localhost/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-openapi-server-fallback",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				api.OpenAPI().Servers = []*huma.Server{
					{URL: "https://api.production.com"},
				}
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://api.production.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-openapi-server-without-scheme",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				api.OpenAPI().Servers = []*huma.Server{
					{URL: "api.production.com"},
				}
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://api.production.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "schema-url-forwarded-host-overrides-openapi-server",
			Transformers: []huma.Transformer{
				huma.NewSchemaLinkTransformer("/", "/").Transform,
			},
			Register: func(t *testing.T, api huma.API) {
				api.OpenAPI().Servers = []*huma.Server{
					{URL: "https://api.production.com"},
				}
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Headers: map[string]string{
				"X-Forwarded-Host": "custom.example.com",
			},
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "https://custom.example.com/schemas/Get-testResponse.json", body["$schema"])
			},
		},
		{
			Name: "response-transform-error",
			Transformers: []huma.Transformer{
				func(ctx huma.Context, status string, v any) (any, error) {
					return nil, http.ErrNotSupported
				},
			},
			Register: func(t *testing.T, api huma.API) {
				api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
					called := false
					defer func() {
						if err := recover(); err != nil {
							// Ensure the error is the one we expect, possibly wrapped with
							// additional info.
							assert.ErrorIs(t, err.(error), http.ErrNotSupported)
						}
						called = true
					}()
					next(ctx)
					assert.True(t, called)
				})
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
				}, func(ctx context.Context, input *struct{}) (*struct{ Body string }, error) {
					return &struct{ Body string }{"foo"}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				// Since the handler completed, this returns a 204, however while
				// writing the body there is an error, so that is written as a message
				// into the body and dumped via a panic.
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, `error transforming response`, resp.Body.String())
			},
		},
		{
			Name: "schema-url-relative-openapi-server",
			Register: func(t *testing.T, api huma.API) {
				api.OpenAPI().Servers = []*huma.Server{
					{URL: "/base"},
				}
				huma.Get(api, "/test", func(ctx context.Context, i *struct{}) (*struct {
					Body struct {
						Field string `json:"field"`
					}
				}, error) {
					return &struct {
						Body struct {
							Field string `json:"field"`
						}
					}{Body: struct {
						Field string `json:"field"`
					}{Field: "value"}}, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)

				// Verify the OpenAPI spec reflects the expected example URL
				// This triggers the `addSchemaField` logic in `transforms.go`
				// We can check this on the API object if we have access to it,
				// but here we can just verify the Link header or the body.
				assert.Contains(t, resp.Header().Get("Link"), "/base/schemas/Get-testResponse.json")

				var body map[string]any
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				// Note: at runtime the $schema field in the body depends on the request host.
				// By default in tests it's http://localhost
				assert.Contains(t, body["$schema"], "/base/schemas/Get-testResponse.json")
			},
		},
		{
			Name: "response-marshal-error",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Greeting any `json:"greeting"`
					}
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.Body.Greeting = func() {}
					return resp, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, `error marshaling response`, resp.Body.String())
			},
		},
		{
			Name: "dynamic-status",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Status int
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/status",
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.Status = 256
					return resp, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/status",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, 256, resp.Code)
			},
		},
		{
			Name: "response-external-schema",
			Register: func(t *testing.T, api huma.API) {
				type Resp struct {
					Body struct {
						Greeting string `json:"greeting"`
					}
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/response",
					Responses: map[string]*huma.Response{
						"200": {
							Description: "Success",
							Content: map[string]*huma.MediaType{
								"application/json": {
									Schema: &huma.Schema{
										// Using an external schema should not break.
										// https://github.com/danielgtaylor/huma/issues/703
										Ref: "http://example.com/schemas/foo.json",
									},
								},
							},
						},
					},
				}, func(ctx context.Context, input *struct{}) (*Resp, error) {
					resp := &Resp{}
					resp.Body.Greeting = "Hello, world!"
					return resp, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/response",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.JSONEq(t, `{"greeting":"Hello, world!"}`, resp.Body.String())
			},
		},
		{
			// Simulate a request with a body that came from another call, which
			// includes the `$schema` field. It should be allowed to be passed
			// to the new operation as input without modification.
			Name: "round-trip-schema-field",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/round-trip",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Name string `json:"name"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/round-trip",
			Body:   `{"$schema": "...", "name": "foo"}`,
		},
		{
			Name: "recursive schema",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/recursive-schema",
				}, func(ctx context.Context, input *struct {
					Body Node
				}) (*struct {
					Body Node
				}, error) {
					return input, nil
				})
			},
			Method: http.MethodPost,
			URL:    "/recursive-schema",
			Body:   `{"name": "root", "nodes": [{"name": "child"}], "left": {"name": "left"}, "named": {"child1": {"name": "child1"}}}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.JSONEq(t, `{"name": "root", "nodes": [{"name": "child"}], "left": {"name": "left"}, "named": {"child1": {"name": "child1"}}}`, resp.Body.String())
			},
		},
		{
			Name: "one-of input",
			Register: func(t *testing.T, api huma.API) {
				// Step 1: create a custom schema
				customSchema := &huma.Schema{
					OneOf: []*huma.Schema{
						{
							Type: huma.TypeObject,
							Properties: map[string]*huma.Schema{
								"foo": {Type: huma.TypeString},
							},
						},
						{
							Type: huma.TypeArray,
							Items: &huma.Schema{
								Type: huma.TypeObject,
								Properties: map[string]*huma.Schema{
									"foo": {Type: huma.TypeString},
								},
							},
						},
					},
				}

				huma.Register(api, huma.Operation{
					Method: http.MethodPut,
					Path:   "/one-of",
					// Step 2: register an operation with a custom schema
					RequestBody: &huma.RequestBody{
						Required: true,
						Content: map[string]*huma.MediaType{
							"application/json": {
								Schema: customSchema,
							},
						},
					},
				}, func(ctx context.Context, input *struct {
					// Step 3: only take in raw bytes
					RawBody []byte
				}) (*struct{}, error) {
					// Step 4: determine which it is and parse it into the right type.
					// We will check the first byte but there are other ways to do this.
					assert.EqualValues(t, '[', input.RawBody[0])
					var parsed []struct {
						Foo string `json:"foo"`
					}
					require.NoError(t, json.Unmarshal(input.RawBody, &parsed))
					assert.Len(t, parsed, 2)
					assert.Equal(t, "first", parsed[0].Foo)
					assert.Equal(t, "second", parsed[1].Foo)
					return nil, nil
				})
			},
			Method: http.MethodPut,
			URL:    "/one-of",
			Body:   `[{"foo": "first"}, {"foo": "second"}]`,
		},
		{
			Name: "reject-unknown-query-params",
			Config: func() huma.Config {
				cfg := huma.DefaultConfig("Test API", "1.0.0")
				cfg.RejectUnknownQueryParameters = true
				return cfg
			}(),
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, input *struct {
					Known string `query:"known"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?known=ok&unknown=bad",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				var body huma.ErrorModel
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "validation failed", body.Detail)
				found := false
				for _, e := range body.Errors {
					if e.Message == "unknown query parameter" && e.Location == "query.unknown" {
						found = true
						break
					}
				}
				require.True(t, found, "expected unknown query parameter error for query.unknown; got: %v", body.Errors)
			},
		},
		{
			Name: "reject-unknown-query-params-group",
			Config: func() huma.Config {
				cfg := huma.DefaultConfig("Test API", "1.0.0")
				cfg.RejectUnknownQueryParameters = true
				return cfg
			}(),
			Register: func(t *testing.T, api huma.API) {
				g := huma.NewGroup(api, "/base")
				huma.Register(g, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, input *struct {
					Known string `query:"known"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/base/test?known=ok&unknown=bad",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				var body huma.ErrorModel
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "validation failed", body.Detail)
				found := false
				for _, e := range body.Errors {
					if e.Message == "unknown query parameter" && e.Location == "query.unknown" {
						found = true
						break
					}
				}
				require.True(t, found, "expected unknown query parameter error for query.unknown; got: %v", body.Errors)
			},
		},
		{
			Name: "reject-unknown-query-params-deepobject-allowed",
			Config: func() huma.Config {
				cfg := huma.DefaultConfig("Test API", "1.0.0")
				cfg.RejectUnknownQueryParameters = true
				return cfg
			}(),
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, input *struct {
					Test struct {
						Int    int    `json:"int"`
						String string `json:"string"`
					} `query:"test,deepObject"`
				}) (*struct{}, error) {
					// Should parse and succeed, no validation error.
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[int]=1&test[string]=foo",
			// No Assert: default check ensures status < 300.
		},
		{
			Name: "reject-unknown-query-params-skip-non-query",
			Config: func() huma.Config {
				cfg := huma.DefaultConfig("Test API", "1.0.0")
				cfg.RejectUnknownQueryParameters = true
				return cfg
			}(),
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/hdr",
				}, func(ctx context.Context, input *struct {
					Header string `header:"X-Test"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method:  http.MethodGet,
			URL:     "/hdr",
			Headers: map[string]string{"X-Test": "ok"},
		},
		{
			Name: "resolver-skip-nil-optional",
			Register: func(t *testing.T, api huma.API) {
				resolverCalls = 0
				huma.Register(api, huma.Operation{
					Method: http.MethodPost,
					Path:   "/opt",
				}, func(ctx context.Context, input *struct {
					Body struct {
						Optional *CountingInner `json:"optional,omitempty"`
					}
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodPost,
			URL:    "/opt",
			Body:   `{}`,
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusNoContent, resp.Code)
				assert.Equal(t, 0, resolverCalls)
			},
		},
		{
			Name: "reject-unknown-query-params-deepobject-unknown",
			Config: func() huma.Config {
				cfg := huma.DefaultConfig("Test API", "1.0.0")
				cfg.RejectUnknownQueryParameters = true
				return cfg
			}(),
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method: http.MethodGet,
					Path:   "/test",
				}, func(ctx context.Context, input *struct {
					Test struct {
						Int    int    `json:"int"`
						String string `json:"string"`
					} `query:"test,deepObject"`
				}) (*struct{}, error) {
					return nil, nil
				})
			},
			Method: http.MethodGet,
			URL:    "/test?test[int]=1&test[string]=foo&test2[foo]=a",
			Assert: func(t *testing.T, resp *httptest.ResponseRecorder) {
				assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
				var body huma.ErrorModel
				require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
				assert.Equal(t, "validation failed", body.Detail)
				found := false
				for _, e := range body.Errors {
					if e.Message == "unknown query parameter" && e.Location == "query.test2[foo]" {
						found = true
						break
					}
				}
				require.True(t, found, "expected unknown query parameter error for query.test2[foo]; got: %v", body.Errors)
			},
		},
		{
			Name: "security-override-public",
			Register: func(t *testing.T, api huma.API) {
				huma.Register(api, huma.Operation{
					Method:   http.MethodGet,
					Path:     "/public",
					Security: []map[string][]string{}, // No security for this call!
				}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
					return nil, nil
				})
				// Note: the empty security object should be serialized as an empty
				// array in the OpenAPI document.
				b, _ := api.OpenAPI().Paths["/public"].Get.MarshalJSON()
				assert.Contains(t, string(b), `"security":[]`)
			},
			Method: http.MethodGet,
			URL:    "/public",
		},
	} {
		t.Run(feature.Name, func(t *testing.T) {
			r := http.NewServeMux()
			if feature.Config.OpenAPI == nil {
				feature.Config = huma.DefaultConfig("Features Test API", "1.0.0")
			}
			if feature.Transformers != nil {
				feature.Config.Transformers = append(feature.Config.Transformers, feature.Transformers...)
			}
			api := humatest.Wrap(t, humago.New(r, feature.Config))
			feature.Register(t, api)

			var body io.Reader = nil
			if feature.Body != "" {
				body = strings.NewReader(feature.Body)
			}
			req, _ := http.NewRequest(feature.Method, feature.URL, body)
			for k, v := range feature.Headers {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			Recoverer(r).ServeHTTP(w, req)
			b, _ := api.OpenAPI().YAML()
			t.Log(string(b))
			b, _ = httputil.DumpResponse(w.Result(), true)
			t.Log(string(b))
			if feature.Assert != nil {
				feature.Assert(t, w)
			} else {
				cn := w.Body.String()
				assert.Less(t, w.Code, 300, cn)
			}
		})
	}
}

func TestQueryArrayDefaults(t *testing.T) {
	type input struct {
		Exploded []string `query:"exploded,explode" default:"a,b"`
		Plain    []string `query:"plain" default:"a,b"`
		Optional []string `query:"optional,explode"`
	}

	_, api := humatest.New(t)
	var got *input
	huma.Get(api, "/defaults", func(ctx context.Context, in *input) (*struct{}, error) {
		got = in
		return nil, nil
	})

	for _, tc := range []struct {
		name     string
		query    string
		exploded []string
		plain    []string
	}{
		{"absent", "", []string{"a", "b"}, []string{"a", "b"}},
		{"unrelated", "?other=value", []string{"a", "b"}, []string{"a", "b"}},
		{"explicit", "?exploded=x&exploded=y&plain=x,y", []string{"x", "y"}, []string{"x", "y"}},
		{"single", "?exploded=x&plain=x", []string{"x"}, []string{"x"}},
		{"literal comma", "?exploded=x%2Cy", []string{"x,y"}, []string{"a", "b"}},
		{"explicit empty", "?exploded=&plain=", []string{""}, []string{"a", "b"}},
		{"empty first value", "?exploded=&exploded=x", []string{"", "x"}, []string{"a", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			resp := api.Get("/defaults" + tc.query)
			require.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
			assert.Equal(t, tc.exploded, got.Exploded)
			assert.Equal(t, tc.plain, got.Plain)
			assert.Nil(t, got.Optional)
		})
	}
}

func TestQueryArrayJSONDefaults(t *testing.T) {
	type input struct {
		Ints     []int    `query:"ints" default:"[1,2]"`
		Strings  []string `query:"strings" default:"[\"a\",\"b\"]"`
		Exploded []int    `query:"exploded,explode" default:"[3,4]"`
		Header   []int    `header:"X-Ints" default:"[5]"`
		Cookie   []int    `cookie:"ints" default:"[6,7]"`
		Numbers  []int    `query:"numbers" default:" [1e2, 2.0]"`
		Scalar   string   `query:"scalar" default:"[1,2]"`
	}

	_, api := humatest.New(t)
	var got *input
	huma.Get(api, "/defaults", func(ctx context.Context, in *input) (*struct{}, error) {
		got = in
		return nil, nil
	})

	resp := api.Get("/defaults")
	require.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
	assert.Equal(t, []int{1, 2}, got.Ints)
	assert.Equal(t, []string{"a", "b"}, got.Strings)
	assert.Equal(t, []int{3, 4}, got.Exploded)
	assert.Equal(t, []int{5}, got.Header)
	assert.Equal(t, []int{6, 7}, got.Cookie)
	assert.Equal(t, []int{100, 2}, got.Numbers)
	assert.Equal(t, "[1,2]", got.Scalar)

	resp = api.Get("/defaults?ints=7&exploded=8")
	require.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
	assert.Equal(t, []int{7}, got.Ints)
	assert.Equal(t, []int{8}, got.Exploded)
}

// TestMultipartJSONContentTypeMatching ensures the `contentType` tag is matched
// as a media type: parameters like `charset` and structured `+json` suffixes
// still select JSON handling.
func TestMultipartJSONContentTypeMatching(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test", "1.0.0"))

	type Meta struct {
		Name string `json:"name"`
	}

	huma.Register(api, huma.Operation{
		Method: http.MethodPost,
		Path:   "/upload",
	}, func(ctx context.Context, input *struct {
		RawBody huma.MultipartFormFiles[struct {
			Charset Meta `form:"charset" contentType:"application/json; charset=utf-8"`
			Vendor  Meta `form:"vendor" contentType:"application/vnd.api+json"`
		}]
	}) (*struct{}, error) {
		data := input.RawBody.Data()
		assert.Equal(t, "a", data.Charset.Name)
		assert.Equal(t, "b", data.Vendor.Name)
		return nil, nil
	})

	body := "--B\r\n" +
		"Content-Disposition: form-data; name=\"charset\"\r\n\r\n" +
		`{"name":"a"}` + "\r\n" +
		"--B\r\n" +
		"Content-Disposition: form-data; name=\"vendor\"\r\n\r\n" +
		`{"name":"b"}` + "\r\n" +
		"--B--\r\n"

	r := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(body))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=B")
	w := httptest.NewRecorder()
	api.Adapter().ServeHTTP(w, r)
	assert.Less(t, w.Code, 300, w.Body.String())

	// The generated encoding must reflect the tagged content types.
	enc := api.OpenAPI().Paths["/upload"].Post.RequestBody.Content["multipart/form-data"].Encoding
	assert.Equal(t, "application/json; charset=utf-8", enc["charset"].ContentType)
	assert.Equal(t, "application/vnd.api+json", enc["vendor"].ContentType)
}

// TestMultipartStructFieldRequiresJSONTag ensures a non-parseable struct form
// field without a JSON content type fails fast at registration with actionable
// guidance instead of a confusing request-time error.
func TestMultipartStructFieldRequiresJSONTag(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test", "1.0.0"))

	type Meta struct {
		Name string `json:"name"`
	}

	assert.PanicsWithError(t,
		`multipart form field 'meta' of type 'huma_test.Meta' requires contentType:"application/json" to be unmarshalled as JSON`,
		func() {
			huma.Register(api, huma.Operation{
				Method: http.MethodPost,
				Path:   "/upload",
			}, func(ctx context.Context, input *struct {
				RawBody huma.MultipartFormFiles[struct {
					Meta Meta `form:"meta"`
				}]
			}) (*struct{}, error) {
				return nil, nil
			})
		})
}

func TestOpenAPI(t *testing.T) {
	r, api := humatest.New(t, huma.DefaultConfig("Features Test API", "1.0.0"))

	// Used to validate exclusion of embedded structs from response headers
	type PaginationHeaders struct {
		Link string `header:"link"`
	}

	type Resp struct {
		PaginationHeaders
		Body struct {
			Greeting string `json:"greeting"`
		}
	}

	huma.Register(api, huma.Operation{
		Method: http.MethodGet,
		Path:   "/test",
	}, func(ctx context.Context, input *struct{}) (*Resp, error) {
		resp := &Resp{}
		resp.Body.Greeting = "Hello, world"
		return resp, nil
	})

	for _, url := range []string{
		"/openapi.json",
		"/openapi-3.0.json",
		"/openapi.yaml",
		"/openapi-3.0.yaml",
		"/docs",
		"/schemas/RespBody.json",
	} {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, 200, w.Code, w.Body.String())
	}

	t.Run("ignore-anonymous-header-structs", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/openapi.yaml", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		openapiBody := w.Body.String()
		assert.Equal(t, 200, w.Code, openapiBody)
		assert.Contains(t, openapiBody, "link")
		assert.NotContains(t, openapiBody, "PaginationHeaders")
	})
}

type CTFilterBody struct {
	Field string `json:"field"`
}

func (b *CTFilterBody) ContentType(ct string) string {
	return "application/custom+json"
}

var _ huma.ContentTypeFilter = (*CTFilterBody)(nil)

func TestContentTypeFilter(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Get(api, "/ct-filter", func(ctx context.Context, i *struct{}) (*struct {
		Body CTFilterBody
	}, error) {
		return nil, nil
	})

	responses := api.OpenAPI().Paths["/ct-filter"].Get.Responses["200"].Content
	assert.Len(t, responses, 1)
	for k := range responses {
		assert.Equal(t, "application/custom+json", k)
	}
}

type IntNot3 int

func (i IntNot3) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	if i != 0 && i%3 == 0 {
		return []error{&huma.ErrorDetail{
			Location: prefix.String(),
			Message:  "Value cannot be a multiple of three",
			Value:    i,
		}}
	}
	return nil
}

var _ huma.ResolverWithPath = (*IntNot3)(nil)

type ExhaustiveErrorsInputBody struct {
	Name  string  `json:"name" maxLength:"10"`
	Count IntNot3 `json:"count" minimum:"1"`

	// Having a pointer which is never loaded should not cause
	// the tests to fail when running resolvers.
	Ptr *IntNot3 `json:"ptr,omitempty" minimum:"1"`
}

func (b *ExhaustiveErrorsInputBody) Resolve(ctx huma.Context) []error {
	return []error{errors.New("body resolver error")}
}

type ExhaustiveErrorsInput struct {
	ID     IntNot3                   `path:"id" maximum:"10"`
	Query  IntNot3                   `query:"query"`
	Header IntNot3                   `header:"header"`
	Body   ExhaustiveErrorsInputBody `json:"body"`
}

func (i *ExhaustiveErrorsInput) Resolve(ctx huma.Context) []error {
	return []error{&huma.ErrorDetail{
		Location: "path.id",
		Message:  "input resolver error",
		Value:    i.ID,
	}}
}

var _ huma.Resolver = (*ExhaustiveErrorsInput)(nil)

func TestExhaustiveErrors(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPut,
		Path:        "/errors/{id}",
	}, func(ctx context.Context, input *ExhaustiveErrorsInput) (*struct{}, error) {
		return nil, nil
	})

	req, _ := http.NewRequest(http.MethodPut, "/errors/15?query=3", strings.NewReader(`{"name": "12345678901", "count": -6}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Header", "3")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.JSONEq(t, `{
				"$schema": "http://localhost/schemas/ErrorModel.json",
		"title": "Unprocessable Entity",
		"status": 422,
		"detail": "validation failed",
		"errors": [
			{
				"message": "expected number <= 10",
				"location": "path.id",
				"value": 15
			}, {
				"message": "expected number >= 1",
				"location": "body.count",
				"value": -6
			}, {
				"message": "expected length <= 10",
				"location": "body.name",
				"value": "12345678901"
			}, {
				"message": "input resolver error",
				"location": "path.id",
				"value": 15
			}, {
				"message": "Value cannot be a multiple of three",
				"location": "path.id",
				"value": 15
			}, {
				"message": "Value cannot be a multiple of three",
				"location": "query.query",
				"value": 3
			}, {
				"message": "Value cannot be a multiple of three",
				"location": "header.header",
				"value": 3
			}, {
				"message": "body resolver error"
			}, {
				"message": "Value cannot be a multiple of three",
				"location": "body.count",
				"value": -6
			}
		]
	}`, w.Body.String())
}

type WrappedResolverErrorInput struct{}

func (*WrappedResolverErrorInput) Resolve(huma.Context) []error {
	err := huma.ErrorWithHeaders(
		huma.Error401Unauthorized("credentials required"),
		http.Header{
			"WWW-Authenticate": {"Bearer realm=\"protected\""},
			"Set-Cookie":       {"session=; Max-Age=0", "refresh=; Max-Age=0"},
		},
	)
	return []error{fmt.Errorf("resolver failed: %w", err)}
}

func TestWrappedResolverErrorStatusAndHeaders(t *testing.T) {
	router, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	handlerCalled := false
	huma.Get(api, "/resolver-error", func(context.Context, *WrappedResolverErrorInput) (*struct{}, error) {
		handlerCalled = true
		return nil, nil
	})

	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/resolver-error", nil))

	assert.Equal(t, http.StatusUnauthorized, resp.Code)
	assert.Equal(t, "Bearer realm=\"protected\"", resp.Header().Get("WWW-Authenticate"))
	assert.Equal(t, []string{"session=; Max-Age=0", "refresh=; Max-Age=0"}, resp.Header().Values("Set-Cookie"))
	assert.False(t, handlerCalled)
}

type MyError struct {
	status  int
	Message string   `json:"message"`
	Details []string `json:"details"`
}

func (e *MyError) Error() string {
	return e.Message
}

func (e *MyError) GetStatus() int {
	return e.status
}

func TestCustomError(t *testing.T) {
	orig := huma.NewError
	defer func() {
		huma.NewError = orig
	}()
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		details := make([]string, len(errs))
		for i, err := range errs {
			details[i] = err.Error()
		}
		return &MyError{
			status:  status,
			Message: message,
			Details: details,
		}
	}

	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	huma.Register(api, huma.Operation{
		OperationID: "get-error",
		Method:      http.MethodGet,
		Path:        "/error",
	}, func(ctx context.Context, i *struct{}) (*struct{}, error) {
		return nil, huma.Error404NotFound("not found", errors.New("some-other-error"))
	})

	resp := api.Get("/error", "Host: localhost")
	assert.JSONEq(t, `{"$schema":"http://localhost/schemas/MyError.json","message":"not found","details":["some-other-error"]}`, resp.Body.String())
}

type BrokenWriter struct {
	http.ResponseWriter
}

func (br *BrokenWriter) Write(p []byte) (n int, err error) {
	return 0, errors.New("failed writing")
}

func TestClientDisconnect(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	huma.Get(api, "/error", func(ctx context.Context, i *struct{}) (*struct {
		Body string
	}, error) {
		return &struct{ Body string }{Body: "test"}, nil
	})

	// Create and immediately cancel the context. This simulates a client
	// that has disconnected.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/error", nil)

	// Also make the response writer fail when writing.
	recorder := httptest.NewRecorder()
	resp := &BrokenWriter{recorder}

	// We do not want any panics as this is not a real error.
	assert.NotPanics(t, func() {
		api.Adapter().ServeHTTP(resp, req)
	})
}

type NestedResolversStruct struct {
	Field2 string `json:"field2"`
}

func (b *NestedResolversStruct) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	return []error{&huma.ErrorDetail{
		Location: prefix.With("field2"),
		Message:  "resolver error",
		Value:    b.Field2,
	}}
}

var _ huma.ResolverWithPath = (*NestedResolversStruct)(nil)

type NestedResolversBody struct {
	Field1 map[string][]NestedResolversStruct `json:"field1"`
}

type NestedResolverRequest struct {
	Body NestedResolversBody
}

func TestNestedResolverWithPath(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPut,
		Path:        "/test",
	}, func(ctx context.Context, input *NestedResolverRequest) (*struct{}, error) {
		return nil, nil
	})

	req, _ := http.NewRequest(http.MethodPut, "/test", strings.NewReader(`{"field1": {"foo": [{"field2": "bar"}]}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"location":"body.field1.foo[0].field2"`)
}

type FixedArrayResolverItem struct {
	Value    string `json:"value,omitempty" default:"default"`
	Resolved bool   `json:"-"`
	Path     string `json:"-"`
}

func (i *FixedArrayResolverItem) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	i.Resolved = true
	i.Path = prefix.String()
	return nil
}

func TestResolverInFixedArray(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	var got FixedArrayResolverItem
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPost,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		Body struct {
			Items [1]FixedArrayResolverItem `json:"items"`
		}
	}) (*struct{}, error) {
		got = input.Body.Items[0]
		return nil, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"items":[{}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "default", got.Value)
	assert.True(t, got.Resolved)
	assert.Equal(t, "body.items[0]", got.Path)
}

// CollectionResolverArray and CollectionResolverSlice have resolvers on the
// collection type itself rather than on an element type.
type CollectionResolverArray [2]float64

func (c *CollectionResolverArray) Resolve(_ huma.Context) []error {
	*c = CollectionResolverArray{1, 2}
	return nil
}

type CollectionResolverSlice []float64

func (c *CollectionResolverSlice) Resolve(_ huma.Context) []error {
	*c = CollectionResolverSlice{3, 4}
	return nil
}

func TestResolverOnCollectionType(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	var got struct {
		Array  CollectionResolverArray
		Slice  CollectionResolverSlice
		Nested []CollectionResolverArray
	}
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPost,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		Body struct {
			Array  CollectionResolverArray   `json:"array"`
			Slice  CollectionResolverSlice   `json:"slice"`
			Nested []CollectionResolverArray `json:"nested"`
		}
	}) (*struct{}, error) {
		got.Array = input.Body.Array
		got.Slice = input.Body.Slice
		got.Nested = input.Body.Nested
		return nil, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"array":[0,0],"slice":[0],"nested":[[0,0],[0,0]]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, CollectionResolverArray{1, 2}, got.Array)
	assert.Equal(t, CollectionResolverSlice{3, 4}, got.Slice)
	// Each element of the outer slice is itself the match, so the resolver runs
	// on the elements rather than on the slice.
	assert.Equal(t, []CollectionResolverArray{{1, 2}, {1, 2}}, got.Nested)
}

// BothResolverItems and BothResolverItem both have a resolver, so both the
// collection and its elements must be resolved, each exactly once.
type BothResolverItem struct {
	Name  string `json:"name"`
	Count int    `json:"count,omitempty"`
}

func (i *BothResolverItem) Resolve(_ huma.Context) []error {
	i.Count++
	return nil
}

type BothResolverItems []BothResolverItem

func (i *BothResolverItems) Resolve(_ huma.Context) []error {
	*i = append(*i, BothResolverItem{Name: "appended"})
	return nil
}

func TestResolverOnCollectionAndElement(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	var got BothResolverItems
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPost,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		Body struct {
			Items BothResolverItems `json:"items"`
		}
	}) (*struct{}, error) {
		got = input.Body.Items
		return nil, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"items":[{"name":"a"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.Len(t, got, 2, "the collection resolver should run exactly once")
	assert.Equal(t, "a", got[0].Name)
	assert.Equal(t, 1, got[0].Count, "the element resolver should run exactly once")
}

type MapValueResolverItem struct {
	Value    string `json:"value,omitempty" default:"default"`
	Resolved string `json:"resolved,omitempty"`
}

func (i *MapValueResolverItem) Resolve(_ huma.Context) []error {
	i.Resolved = "yes"
	return nil
}

// TestDefaultsInMapValue covers defaults and resolver mutations on values only
// reachable through a map. Map values are copies, so they are written back to
// the map after being visited, otherwise the changes would be lost.
func TestDefaultsInMapValue(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	var got struct {
		Structs map[string]MapValueResolverItem
		Arrays  map[string][1]MapValueResolverItem
	}
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPost,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		Body struct {
			Structs map[string]MapValueResolverItem    `json:"structs"`
			Arrays  map[string][1]MapValueResolverItem `json:"arrays"`
		}
	}) (*struct{}, error) {
		got.Structs = input.Body.Structs
		got.Arrays = input.Body.Arrays
		return nil, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(`{"structs":{"a":{}},"arrays":{"a":[{}]}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	assert.NotPanics(t, func() { r.ServeHTTP(w, req) })
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "default", got.Structs["a"].Value)
	assert.Equal(t, "yes", got.Structs["a"].Resolved)
	assert.Equal(t, "default", got.Arrays["a"][0].Value)
	assert.Equal(t, "yes", got.Arrays["a"][0].Resolved)
}

type ResolverCustomStatus struct{}

func (r *ResolverCustomStatus) Resolve(ctx huma.Context) []error {
	return []error{huma.Error403Forbidden("nope")}
}

func TestResolverCustomStatus(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPut,
		Path:        "/test",
	}, func(ctx context.Context, input *ResolverCustomStatus) (*struct{}, error) {
		return nil, nil
	})

	req, _ := http.NewRequest(http.MethodPut, "/test", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "nope")
}

type ResolverCalls struct {
	Calls int
}

func (r *ResolverCalls) Resolve(ctx huma.Context) []error {
	r.Calls++
	return nil
}

func TestResolverCompositionCalledOnce(t *testing.T) {
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPut,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		ResolverCalls
	}) (*struct{}, error) {
		// Exactly one call should have been made to the resolver.
		assert.Equal(t, 1, input.Calls)
		return nil, nil
	})

	req, _ := http.NewRequest(http.MethodPut, "/test", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

type ResolverWithPointer struct {
	Ptr *string
}

func (r *ResolverWithPointer) Resolve(ctx huma.Context) []error {
	r.Ptr = new(string)
	*r.Ptr = "String"
	return nil
}

func TestResolverWithPointer(t *testing.T) {
	// Allow using pointers in input structs if they are not path/query/header/cookie parameters
	r, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPut,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		ResolverWithPointer
	}) (*struct{}, error) {
		// Exactly one call should have been made to the resolver.
		assert.Equal(t, "String", *input.Ptr)
		return nil, nil
	})

	req, _ := http.NewRequest(http.MethodPut, "/test", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestParamPointerPanics(t *testing.T) {
	// For now, we don't support these, so we panic rather than have subtle
	// bugs that are hard to track down.
	_, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	assert.Panics(t, func() {
		huma.Register(app, huma.Operation{
			OperationID: "bug",
			Method:      http.MethodGet,
			Path:        "/bug",
		}, func(ctx context.Context, input *struct {
			Param *string `query:"param"`
		}) (*struct{}, error) {
			return nil, nil
		})
	})
}

func TestPointerDefaultPanics(t *testing.T) {
	// For now, we don't support these, so we panic rather than have subtle
	// bugs that are hard to track down.
	_, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	assert.Panics(t, func() {
		huma.Register(app, huma.Operation{
			OperationID: "bug",
			Method:      http.MethodGet,
			Path:        "/bug",
		}, func(ctx context.Context, input *struct {
			Body struct {
				Value *struct {
					Field string `json:"field"`
				} `json:"value,omitempty" default:"{}"`
			}
		}) (*struct{}, error) {
			return nil, nil
		})
	})
}

func TestInvalidParamDefaultPanics(t *testing.T) {
	// Bad defaults would otherwise fail per request, blaming the client.
	_, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	assert.PanicsWithError(t, "value 128 overflows int8 for field 'Value': schema is invalid", func() {
		huma.Register(app, huma.Operation{
			Method: http.MethodGet,
			Path:   "/query",
		}, func(ctx context.Context, input *struct {
			Value int8 `query:"value" default:"128"`
		}) (*struct{}, error) {
			return nil, nil
		})
	})

	assert.PanicsWithError(t, "value 128 overflows int8 for field 'Value': schema is invalid", func() {
		huma.Register(app, huma.Operation{
			Method: http.MethodGet,
			Path:   "/deep-overflow",
		}, func(ctx context.Context, input *struct {
			Test struct {
				Value int8 `json:"value" default:"128"`
			} `query:"test,deepObject"`
		}) (*struct{}, error) {
			return nil, nil
		})
	})
}

func TestConvenienceMethods(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	path := "/things"
	type Input struct {
		Owner string `path:"owner"`
		Repo  string `path:"repo"`
	}

	huma.Get(api, path, func(ctx context.Context, input *Input) (*struct {
		Body []struct{}
	}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "list-things", api.OpenAPI().Paths[path].Get.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Get.Tags)

	huma.Post(api, path, func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "post-things", api.OpenAPI().Paths[path].Post.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Post.Tags)

	path = path + "/{thing-id}"
	huma.Head(api, path, func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "head-things-by-thing-id", api.OpenAPI().Paths[path].Head.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Head.Tags)

	huma.Put(api, path, func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "put-things-by-thing-id", api.OpenAPI().Paths[path].Put.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Put.Tags)

	huma.Patch(api, path, func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "patch-things-by-thing-id", api.OpenAPI().Paths[path].Patch.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Patch.Tags)

	huma.Delete(api, path, func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	}, huma.OperationTags("Things"))
	assert.Equal(t, "delete-things-by-thing-id", api.OpenAPI().Paths[path].Delete.OperationID)
	assert.Equal(t, []string{"Things"}, api.OpenAPI().Paths[path].Delete.Tags)
}

type EmbeddedWithMethod struct{}

func (e EmbeddedWithMethod) Method() {}

func TestUnsupportedEmbeddedTypeWithMethods(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	// Should not panic!
	huma.Post(api, "/things", func(ctx context.Context, input *struct{}) (*struct {
		Body struct {
			EmbeddedWithMethod
		}
	}, error) {
		return nil, nil
	})
}

type SchemaWithExample int

func (*SchemaWithExample) Schema(r huma.Registry) *huma.Schema {
	schema := &huma.Schema{
		Type:     huma.TypeInteger,
		Examples: []any{1},
	}
	return schema
}

func TestSchemaWithExample(t *testing.T) {
	_, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Register(app, huma.Operation{
		OperationID: "test",
		Method:      http.MethodGet,
		Path:        "/test",
	}, func(ctx context.Context, input *struct {
		Test SchemaWithExample `query:"test"`
	}) (*struct{}, error) {
		return nil, nil
	})

	example := app.OpenAPI().Paths["/test"].Get.Parameters[0].Schema.Examples[0]
	assert.Equal(t, 1, example)
}

func TestParameterExampleRedundancy(t *testing.T) {
	_, app := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	type Input struct {
		Name string `query:"name" example:"world"`
	}

	huma.Get(app, "/test", func(ctx context.Context, input *Input) (*struct{}, error) {
		return nil, nil
	})

	param := app.OpenAPI().Paths["/test"].Get.Parameters[0]
	assert.Equal(t, "name", param.Name)

	// The example should be in the schema, not at the parameter level.
	// OpenAPI 3.1+ prefers examples in the schema.
	assert.Nil(t, param.Example)
	require.NotNil(t, param.Schema)
	assert.Equal(t, []any{"world"}, param.Schema.Examples)
}

func TestCustomSchemaErrors(t *testing.T) {
	// Ensure that custom schema errors are correctly reported without having
	// to manually call `schema.PrecomputeMessages()`.
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	huma.Register(api, huma.Operation{
		OperationID: "test",
		Method:      http.MethodPost,
		Path:        "/test",
		RequestBody: &huma.RequestBody{
			Content: map[string]*huma.MediaType{
				"application/json": {
					Schema: &huma.Schema{
						Type:                 huma.TypeObject,
						Required:             []string{"test"},
						AdditionalProperties: false,
						Properties: map[string]*huma.Schema{
							"test": {
								Type:    huma.TypeInteger,
								Minimum: new(10.0),
							},
						},
					},
				},
			},
		},
	}, func(ctx context.Context, input *struct {
		RawBody []byte
	}) (*struct{}, error) {
		return nil, nil
	})

	resp := api.Post("/test", map[string]any{"test": 1})

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Result().StatusCode)
	assert.Contains(t, resp.Body.String(), `expected number >= 10`)
}

func TestBodyRace(t *testing.T) {
	// Run with the following:
	// go test -run=TestBodyRace -race -parallel=100
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Post(api, "/ping", func(ctx context.Context, input *struct {
		Body struct {
			Value string `json:"value"`
		}
		RawBody []byte
	}) (*struct{}, error) {
		// Access/modify the raw input to detect races.
		input.RawBody[1] = 'a'
		return nil, nil
	})

	for i := range 100 {
		t.Run(fmt.Sprintf("test-%d", i), func(tt *testing.T) {
			tt.Parallel()
			resp := api.Post("/ping", map[string]any{"value": "hello"})
			assert.Equal(tt, 204, resp.Result().StatusCode)
		})
	}
}

type CustomMapValue string

func (v *CustomMapValue) Resolve(ctx huma.Context) []error {
	return nil
}

func TestResolverCustomTypePrimitive(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Post(api, "/test", func(ctx context.Context, input *struct {
		Body struct {
			Tags map[string]CustomMapValue `json:"tags"`
		}
	}) (*struct{}, error) {
		return nil, nil
	})

	assert.NotPanics(t, func() {
		api.Post("/test", map[string]any{"tags": map[string]string{"foo": "bar"}})
	})
}

func TestCustomValidationErrorStatus(t *testing.T) {
	orig := huma.NewError
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		if status == 422 {
			status = 400
		}
		return orig(status, message, errs...)
	}
	t.Cleanup(func() {
		huma.NewError = orig
	})

	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))
	huma.Post(api, "/test", func(ctx context.Context, input *struct {
		Body struct {
			Value string `json:"value" minLength:"5"`
		}
	}) (*struct{}, error) {
		return nil, nil
	})

	resp := api.Post("/test", map[string]any{"value": "foo"})
	assert.Equal(t, http.StatusBadRequest, resp.Result().StatusCode)
	assert.Contains(t, resp.Body.String(), "Bad Request")
}

func TestMinItemsValidation(t *testing.T) {
	_, api := humatest.New(t, huma.DefaultConfig("Test API", "1.0.0"))

	huma.Get(api, "/test", func(ctx context.Context, input *struct {
		Names []string `query:"names" minItems:"2" required:"true"`
	}) (*struct{}, error) {
		return nil, nil
	})

	// 1. Missing query parameter should fail because it is required
	resp := api.Get("/test")
	assert.Equal(t, http.StatusUnprocessableEntity, resp.Result().StatusCode)
	assert.Contains(t, resp.Body.String(), "required query parameter is missing")

	// 2. Query parameter with 1 item should fail minItems
	resp = api.Get("/test?names=foo")
	assert.Equal(t, http.StatusUnprocessableEntity, resp.Result().StatusCode)
	assert.Contains(t, resp.Body.String(), "expected array length >= 2")

	huma.Get(api, "/optional", func(ctx context.Context, input *struct {
		Names []string `query:"names" minItems:"2"`
	}) (*struct{}, error) {
		return nil, nil
	})

	// Query Optional (should pass when missing)
	resp = api.Get("/optional")
	assert.Contains(t, []int{200, 204}, resp.Code)

	// But still fail if provided with too few items
	assert.Equal(t, 422, api.Get("/optional?names=foo").Code)
}

// func BenchmarkSecondDecode(b *testing.B) {
// 	//nolint: musttag
// 	type MediumSized struct {
// 		ID   int      `json:"id"`
// 		Name string   `json:"name"`
// 		Tags []string `json:"tags"`
// 		// Created time.Time `json:"created"`
// 		// Updated time.Time `json:"updated"`
// 		Rating float64 `json:"rating"`
// 		Owner  struct {
// 			ID    int    `json:"id"`
// 			Name  string `json:"name"`
// 			Email string `json:"email"`
// 		} `json:"owner"`
// 		Categories []struct {
// 			Name    string   `json:"name"`
// 			Order   int      `json:"order"`
// 			Visible bool     `json:"visible"`
// 			Aliases []string `json:"aliases"`
// 		} `json:"categories"`
// 	}

// 	data := []byte(`{
// 		"id": 123,
// 		"name": "Test",
// 		"tags": ["one", "two", "three"],
// 		"created": "2021-01-01T12:00:00Z",
// 		"updated": "2021-01-01T12:00:00Z",
// 		"rating": 5.0,
// 		"owner": {
// 			"id": 4,
// 			"name": "Alice",
// 			"email": "alice@example.com"
// 		},
// 		"categories": [
// 			{
// 				"name": "First",
// 				"order": 1,
// 				"visible": true
// 			},
// 			{
// 				"name": "Second",
// 				"order": 2,
// 				"visible": false,
// 				"aliases": ["foo", "bar"]
// 			}
// 		]
// 	}`)

// 	pb := huma.NewPathBuffer([]byte{}, 0)
// 	res := &huma.ValidateResult{}
// 	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
// 	fmt.Println("name", reflect.TypeOf(MediumSized{}).Name())
// 	schema := registry.Schema(reflect.TypeOf(MediumSized{}), false, "")

// 	b.Run("json.Unmarshal", func(b *testing.B) {
// 		b.ReportAllocs()
// 		for i := 0; i < b.N; i++ {
// 			var tmp any
// 			if err := json.Unmarshal(data, &tmp); err != nil {
// 				panic(err)
// 			}

// 			huma.Validate(registry, schema, pb, huma.ModeReadFromServer, tmp, res)

// 			var out MediumSized
// 			if err := json.Unmarshal(data, &out); err != nil {
// 				panic(err)
// 			}
// 		}
// 	})

// 	b.Run("mapstructure.Decode", func(b *testing.B) {
// 		b.ReportAllocs()
// 		for i := 0; i < b.N; i++ {
// 			var tmp any
// 			if err := json.Unmarshal(data, &tmp); err != nil {
// 				panic(err)
// 			}

// 			huma.Validate(registry, schema, pb, huma.ModeReadFromServer, tmp, res)

// 			var out MediumSized
// 			if err := mapstructure.Decode(tmp, &out); err != nil {
// 				panic(err)
// 			}
// 		}
// 	})
// }

func globalHandler(_ context.Context, input *struct {
	Count int `query:"count"`
}) (*struct{ Body int }, error) {
	return &struct{ Body int }{Body: input.Count * 3 / 2}, nil
}

var BenchmarkHandlerResponse *httptest.ResponseRecorder

// BenchmarkHandlerFunc compares the performance of a global handler function
// defined via `func name(...) { ... }` versus an inline handler function
// which is defined as `func(...) { ... }` as an argument to `huma.Register`.
// Performance should not be impacted much (if any) between the two.
func BenchmarkHandlerFunc(b *testing.B) {
	_, api := humatest.New(b, huma.DefaultConfig("Test API", "1.0.0"))

	huma.Register(api, huma.Operation{
		OperationID: "global",
		Method:      http.MethodGet,
		Path:        "/global",
	}, globalHandler)

	huma.Register(api, huma.Operation{
		OperationID: "inline",
		Method:      http.MethodGet,
		Path:        "/inline",
	}, func(ctx context.Context, input *struct {
		Count int `query:"count"`
	}) (*struct{ Body int }, error) {
		return &struct{ Body int }{Body: input.Count * 3 / 2}, nil
	})

	b.Run("global", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			BenchmarkHandlerResponse = api.Get("/global")
		}
	})

	b.Run("inline", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			BenchmarkHandlerResponse = api.Get("/inline")
		}
	})
}

func TestGenerateFuncsPanicWithDescriptiveMessage(t *testing.T) {
	var resp *int
	assert.PanicsWithValue(t, "Response type must be a struct", func() {
		huma.GenerateOperationID("GET", "/foo", resp)
	})

	assert.PanicsWithValue(t, "Response type must be a struct", func() {
		huma.GenerateSummary("GET", "/foo", resp)
	})

}

func TestNonJSONValidation(t *testing.T) {
	// Test that validation works when only non-JSON content type is specified.
	// This tests the fix for supporting validation schemas from non-JSON content types.
	type CBORInput struct {
		Body struct {
			Name string `json:"name" minLength:"2" doc:"User name"`
		} `contentType:"application/cbor"`
	}

	// Use default config which includes CBOR via the import above.
	_, api := humatest.New(t, huma.DefaultConfig("Test", "1.0.0"))

	huma.Post(api, "/cbor-test", func(ctx context.Context, input *CBORInput) (*struct{}, error) {
		return &struct{}{}, nil
	})

	// Check that CBOR is in the OpenAPI spec (not JSON).
	op := api.OpenAPI().Paths["/cbor-test"].Post
	assert.NotNil(t, op.RequestBody)
	assert.Contains(t, op.RequestBody.Content, "application/cbor")
	assert.NotContains(t, op.RequestBody.Content, "application/json")

	// Marshal valid data as CBOR.
	var validBuf bytes.Buffer
	huma.DefaultFormats["application/cbor"].Marshal(&validBuf, map[string]any{"name": "John"})

	// Valid CBOR request should work (name >= 2 chars).
	w := api.Post("/cbor-test", "Content-Type: application/cbor", &validBuf)
	assert.Equal(t, 204, w.Code)

	// Marshal invalid data as CBOR (name < 2 chars).
	var invalidBuf bytes.Buffer
	huma.DefaultFormats["application/cbor"].Marshal(&invalidBuf, map[string]any{"name": "J"})

	// Invalid CBOR request should fail validation.
	w = api.Post("/cbor-test", "Content-Type: application/cbor", &invalidBuf)
	assert.Equal(t, 422, w.Code)
}

func TestFieldsOptionalByDefault(t *testing.T) {
	type MyInput struct {
		Body struct {
			Name string `json:"name"`
			Age  int    `json:"age" required:"true"`
		}
	}

	// Default behavior.
	{
		config := huma.DefaultConfig("Test", "1.0.0")
		config.FieldsOptionalByDefault = false
		_, api := humatest.New(t, config)

		huma.Post(api, "/test", func(ctx context.Context, input *MyInput) (*struct{}, error) {
			return nil, nil
		})

		// Missing name should fail because it's required by default.
		resp := api.Post("/test", map[string]any{
			"age": 25,
		})
		assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
		assert.Contains(t, resp.Body.String(), "required property name")
	}

	// Mark fields optional by default.
	{
		config := huma.DefaultConfig("Test", "1.0.0")
		config.FieldsOptionalByDefault = true
		_, api := humatest.New(t, config)

		huma.Post(api, "/test", func(ctx context.Context, input *MyInput) (*struct{}, error) {
			return nil, nil
		})

		// Missing name should pass because it's optional by default.
		resp := api.Post("/test", map[string]any{
			"age": 25,
		})
		assert.Equal(t, http.StatusNoContent, resp.Code)

		// Missing age should still fail because it's explicitly marked as required.
		resp = api.Post("/test", map[string]any{
			"name": "John",
		})
		assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
		assert.Contains(t, resp.Body.String(), "required property age")
	}
}

func TestSchemaLinkDuplicateTypes(t *testing.T) {
	config := huma.DefaultConfig("Test API", "1.0.0")
	_, api := humatest.New(t, config)

	// Both operations use an identical anonymous struct type for the body.
	// In Go, identical anonymous structs are the same type.
	huma.Get(api, "/test1", func(ctx context.Context, input *struct{}) (*struct {
		Body struct {
			Message string `json:"message"`
		}
	}, error) {
		return &struct {
			Body struct {
				Message string `json:"message"`
			}
		}{
			Body: struct {
				Message string `json:"message"`
			}{Message: "hello from test1"},
		}, nil
	})

	huma.Get(api, "/test2", func(ctx context.Context, input *struct{}) (*struct {
		Body struct {
			Message string `json:"message"`
		}
	}, error) {
		return &struct {
			Body struct {
				Message string `json:"message"`
			}
		}{
			Body: struct {
				Message string `json:"message"`
			}{Message: "hello from test2"},
		}, nil
	})

	// Verify test1.
	resp1 := api.Get("/test1")
	assert.Equal(t, http.StatusOK, resp1.Code)
	// The schema name is derived from OperationID + Response -> Get-test1Response.
	assert.Contains(t, resp1.Body.String(), "Get-test1Response.json")
	assert.Contains(t, resp1.Header().Get("Link"), "Get-test1Response.json")

	// Verify test2.
	resp2 := api.Get("/test2")
	assert.Equal(t, http.StatusOK, resp2.Code)
	// The schema name is derived from OperationID + Response -> Get-test2Response.
	assert.Contains(t, resp2.Body.String(), "Get-test2Response.json")
	assert.Contains(t, resp2.Header().Get("Link"), "Get-test2Response.json")

	// Crucially, they should NOT be the same.
	assert.NotEqual(t, resp1.Header().Get("Link"), resp2.Header().Get("Link"))
}

func TestBodyFallbackContentType(t *testing.T) {
	mux := http.NewServeMux()
	config := huma.DefaultConfig("Test", "1.0.0")
	config.Formats = map[string]huma.Format{
		"test-ct-custom": huma.DefaultJSONFormat,
	}
	config.DefaultFormat = "test-ct-custom"
	api := humago.New(mux, config)

	type HelloInput struct {
		Body struct {
			Name string `json:"name"`
		} `contentType:"test-ct-custom"`
	}

	huma.Register(api, huma.Operation{
		Method: http.MethodPost,
		Path:   "/hello",
	}, func(ctx context.Context, input *HelloInput) (*struct{}, error) {
		assert.Equal(t, "world", input.Body.Name)
		return nil, nil
	})

	// Request without "Content-Type" header.
	req := httptest.NewRequest(http.MethodPost, "/hello", strings.NewReader(`{"name":"world"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestWriteResponseTransformErrorStatus(t *testing.T) {
	// This test verifies that if a transformer fails, the client still receives
	// a 500 Internal Server Error status code.
	config := huma.DefaultConfig("Test API", "1.0.0")
	config.Transformers = append(config.Transformers, func(ctx huma.Context, status string, v any) (any, error) {
		return nil, errors.New("transform error")
	})

	mux := http.NewServeMux()
	api := humago.New(mux, config)

	huma.Get(api, "/test", func(ctx context.Context, input *struct{}) (*struct {
		Status int
		Body   string
	}, error) {
		return &struct {
			Status int
			Body   string
		}{Status: http.StatusInternalServerError, Body: "hello"}, nil
	})

	// Use a custom adapter that doesn't call WriteHeader twice if we can.
	// Actually, just let it panic and recover.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rvr := recover(); rvr != nil {
				// We don't want to call WriteHeader here if it was already called.
				// But we can't easily check if it was called on a raw http.ResponseWriter.
				return
			}
		}()
		mux.ServeHTTP(w, r)
	})

	ts := httptest.NewServer(handler)
	defer ts.Close()

	res, err := http.Get(ts.URL + "/test")
	require.NoError(t, err)
	defer res.Body.Close()

	body, _ := io.ReadAll(res.Body)

	assert.Equal(t, http.StatusInternalServerError, res.StatusCode)
	assert.Contains(t, string(body), "error transforming response")
}

func TestMiddlewareDoesNotRunForUnmatchedRoute(t *testing.T) {
	// #933: unmatched routes are answered by the router, never Huma middleware.
	_, api := humatest.New(t)
	ran := false
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ran = true
		next(ctx)
	})
	huma.Get(api, "/matched", func(ctx context.Context, input *struct{}) (*struct{}, error) {
		return &struct{}{}, nil
	})

	res := api.Get("/unmatched")
	assert.Equal(t, http.StatusNotFound, res.Code)
	assert.False(t, ran, "middleware should not run for an unmatched route")

	res = api.Get("/matched")
	assert.Equal(t, http.StatusNoContent, res.Code)
	assert.True(t, ran, "middleware should run for a matched route")
}

type inlineHeaderResp[B any, H any] struct {
	Body   B `json:",inline" doc:",inline"`
	Header H `json:",inline" header:",inline" doc:",inline"`
}

type inlineHeaderPtrResp[B any, H any] struct {
	Body   B
	Header *H `header:",inline"`
}

type inlineHeaderCyclic struct {
	XVal string              `header:"X-Val"`
	Next *inlineHeaderCyclic `header:",inline"`
}

func TestResponseInlineHeaders(t *testing.T) {
	t.Run("generic wrapper with struct headers", func(t *testing.T) {
		type respBody struct {
			Message string `json:"message"`
		}
		type customHeaders struct {
			XCustom      string        `header:"X-Custom"`
			XCount       int           `header:"X-Count"`
			LastModified time.Time     `header:"Last-Modified"`
			SetCookie    []http.Cookie `header:"Set-Cookie"`
			PlainHeader  string
		}

		_, api := humatest.New(t)
		huma.Get(api, "/generic", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[respBody, customHeaders], error) {
			return &inlineHeaderResp[respBody, customHeaders]{
				Body: respBody{Message: "ok"},
				Header: customHeaders{
					XCustom:      "hello",
					XCount:       42,
					LastModified: time.Date(2023, 6, 15, 10, 30, 0, 0, time.UTC),
					SetCookie: []http.Cookie{
						{Name: "a", Value: "1"},
						{Name: "b", Value: "2"},
					},
					PlainHeader: "plain-val",
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/generic"].Get.Responses["200"].Headers
		require.NotNil(t, headers["X-Custom"])
		assert.Equal(t, "string", headers["X-Custom"].Schema.Type)
		require.NotNil(t, headers["X-Count"])
		assert.Equal(t, "integer", headers["X-Count"].Schema.Type)
		require.NotNil(t, headers["Last-Modified"])
		assert.Equal(t, "string", headers["Last-Modified"].Schema.Type)
		require.NotNil(t, headers["Set-Cookie"])
		assert.Equal(t, "string", headers["Set-Cookie"].Schema.Type)
		require.NotNil(t, headers["PlainHeader"])
		assert.Equal(t, "string", headers["PlainHeader"].Schema.Type)
		assert.Nil(t, headers[",inline"])
		assert.Nil(t, headers["Header"])

		resp := api.Get("/generic")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.JSONEq(t, `{"message":"ok"}`, resp.Body.String())
		assert.Equal(t, "hello", resp.Header().Get("X-Custom"))
		assert.Equal(t, "42", resp.Header().Get("X-Count"))
		assert.Equal(t, "Thu, 15 Jun 2023 10:30:00 GMT", resp.Header().Get("Last-Modified"))
		assert.Equal(t, []string{"a=1", "b=2"}, resp.Header().Values("Set-Cookie"))
		assert.Equal(t, "plain-val", resp.Header().Get("PlainHeader"))
		assert.Empty(t, resp.Header().Values(",inline"))
	})

	t.Run("pointer to struct non-nil and nil", func(t *testing.T) {
		type respBody struct {
			OK bool `json:"ok"`
		}
		type customHeaders struct {
			XToken string `header:"X-Token"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/ptr-set", func(ctx context.Context, input *struct{}) (*inlineHeaderPtrResp[respBody, customHeaders], error) {
			return &inlineHeaderPtrResp[respBody, customHeaders]{
				Body:   respBody{OK: true},
				Header: &customHeaders{XToken: "secret"},
			}, nil
		})
		huma.Get(api, "/ptr-nil", func(ctx context.Context, input *struct{}) (*inlineHeaderPtrResp[respBody, customHeaders], error) {
			return &inlineHeaderPtrResp[respBody, customHeaders]{
				Body:   respBody{OK: true},
				Header: nil,
			}, nil
		})

		headers := api.OpenAPI().Paths["/ptr-set"].Get.Responses["200"].Headers
		require.NotNil(t, headers["X-Token"])
		assert.Nil(t, headers[",inline"])

		resp := api.Get("/ptr-set")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "secret", resp.Header().Get("X-Token"))

		respNil := api.Get("/ptr-nil")
		assert.Equal(t, http.StatusOK, respNil.Code)
		assert.Empty(t, respNil.Header().Values("X-Token"))
	})

	t.Run("double pointer to struct", func(t *testing.T) {
		type respBody struct {
			OK bool `json:"ok"`
		}
		type customHeaders struct {
			XToken string `header:"X-Token"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/dptr-set", func(ctx context.Context, input *struct{}) (*inlineHeaderPtrResp[respBody, *customHeaders], error) {
			h := &customHeaders{XToken: "nested-ptr"}
			return &inlineHeaderPtrResp[respBody, *customHeaders]{
				Body:   respBody{OK: true},
				Header: &h,
			}, nil
		})
		huma.Get(api, "/dptr-nil", func(ctx context.Context, input *struct{}) (*inlineHeaderPtrResp[respBody, *customHeaders], error) {
			var h *customHeaders
			return &inlineHeaderPtrResp[respBody, *customHeaders]{
				Body:   respBody{OK: true},
				Header: &h,
			}, nil
		})

		resp := api.Get("/dptr-set")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "nested-ptr", resp.Header().Get("X-Token"))

		respNil := api.Get("/dptr-nil")
		assert.Equal(t, http.StatusOK, respNil.Code)
		assert.Empty(t, respNil.Header().Values("X-Token"))
	})

	t.Run("empty struct headers", func(t *testing.T) {
		type respBody struct {
			OK bool `json:"ok"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/empty-headers", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[respBody, struct{}], error) {
			return &inlineHeaderResp[respBody, struct{}]{
				Body: respBody{OK: true},
			}, nil
		})

		headers := api.OpenAPI().Paths["/empty-headers"].Get.Responses["200"].Headers
		assert.Empty(t, headers)

		resp := api.Get("/empty-headers")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.JSONEq(t, `{"ok":true}`, resp.Body.String())
		assert.Empty(t, resp.Header().Values(",inline"))
	})

	t.Run("nested inline headers two levels deep", func(t *testing.T) {
		type innerHeaders struct {
			XInner string `header:"X-Inner"`
		}
		type outerHeaders struct {
			XOuter string        `header:"X-Outer"`
			Inner  innerHeaders  `header:",inline"`
			Opt    *innerHeaders `header:",inline"`
		}
		type resp struct {
			Header outerHeaders `header:",inline"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/nested-inline", func(ctx context.Context, input *struct{}) (*resp, error) {
			return &resp{
				Header: outerHeaders{
					XOuter: "outer-val",
					Inner:  innerHeaders{XInner: "inner-val"},
					Opt:    nil,
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/nested-inline"].Get.Responses["204"].Headers
		require.NotNil(t, headers["X-Outer"])
		require.NotNil(t, headers["X-Inner"])
		assert.Nil(t, headers[",inline"])

		res := api.Get("/nested-inline")
		assert.Equal(t, http.StatusNoContent, res.Code)
		assert.Equal(t, "outer-val", res.Header().Get("X-Outer"))
		assert.Equal(t, "inner-val", res.Header().Get("X-Inner"))
	})

	t.Run("inline with embedded struct and hidden tags", func(t *testing.T) {
		type EmbeddedHeaders struct {
			XEmbedded string `header:"X-Embedded"`
		}
		type customHeaders struct {
			EmbeddedHeaders
			XVisible string `header:"X-Visible"`
			XHidden  string `header:"X-Hidden" hidden:"true"`
		}
		type hiddenGroup struct {
			XGroupHidden string `header:"X-Group-Hidden"`
		}
		type resp struct {
			Header customHeaders `header:",inline"`
			Hidden hiddenGroup   `header:",inline" hidden:"true"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/inline-embedded-hidden", func(ctx context.Context, input *struct{}) (*resp, error) {
			return &resp{
				Header: customHeaders{
					EmbeddedHeaders: EmbeddedHeaders{XEmbedded: "emb"},
					XVisible:        "vis",
					XHidden:         "hid",
				},
				Hidden: hiddenGroup{XGroupHidden: "ghid"},
			}, nil
		})

		headers := api.OpenAPI().Paths["/inline-embedded-hidden"].Get.Responses["204"].Headers
		require.NotNil(t, headers["X-Embedded"])
		require.NotNil(t, headers["X-Visible"])
		assert.Nil(t, headers["X-Hidden"])
		assert.Nil(t, headers["X-Group-Hidden"])

		res := api.Get("/inline-embedded-hidden")
		assert.Equal(t, http.StatusNoContent, res.Code)
		assert.Equal(t, "emb", res.Header().Get("X-Embedded"))
		assert.Equal(t, "vis", res.Header().Get("X-Visible"))
		assert.Equal(t, "hid", res.Header().Get("X-Hidden"))
		assert.Equal(t, "ghid", res.Header().Get("X-Group-Hidden"))
	})

	t.Run("inline Content-Type header overrides negotiation", func(t *testing.T) {
		type ctHeaders struct {
			ContentType string `header:"Content-Type"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/inline-ct", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[[]byte, ctHeaders], error) {
			return &inlineHeaderResp[[]byte, ctHeaders]{
				Header: ctHeaders{ContentType: "text/plain"},
				Body:   []byte("hello"),
			}, nil
		})

		headers := api.OpenAPI().Paths["/inline-ct"].Get.Responses["200"].Headers
		require.NotNil(t, headers["Content-Type"])

		res := api.Get("/inline-ct")
		assert.Equal(t, http.StatusOK, res.Code)
		assert.Equal(t, "text/plain", res.Header().Get("Content-Type"))
		assert.Equal(t, "hello", res.Body.String())
	})

	t.Run("cyclic inline header struct terminates", func(t *testing.T) {
		_, api := humatest.New(t)
		huma.Get(api, "/cyclic", func(ctx context.Context, input *struct{}) (*inlineHeaderCyclic, error) {
			return &inlineHeaderCyclic{
				XVal: "top",
				Next: &inlineHeaderCyclic{XVal: "nested"},
			}, nil
		})

		headers := api.OpenAPI().Paths["/cyclic"].Get.Responses["204"].Headers
		require.NotNil(t, headers["X-Val"])
		assert.Nil(t, headers[",inline"])

		res := api.Get("/cyclic")
		assert.Equal(t, http.StatusNoContent, res.Code)
		assert.Equal(t, "top", res.Header().Get("X-Val"))
	})

	t.Run("non-struct inline header panics", func(t *testing.T) {
		type myHeaders struct {
			XCustom string `header:"X-Custom"`
		}

		t.Run("string", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-str", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, string], error) {
					return nil, nil
				})
			})
		})

		t.Run("pointer to string", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-ptr", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, *string], error) {
					return nil, nil
				})
			})
		})

		t.Run("slice of structs", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-slice", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, []myHeaders], error) {
					return nil, nil
				})
			})
		})

		t.Run("map", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-map", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, map[string]string], error) {
					return nil, nil
				})
			})
		})

		t.Run("any interface", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-any", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, any], error) {
					return nil, nil
				})
			})
		})

		t.Run("time.Time", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-time", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, time.Time], error) {
					return nil, nil
				})
			})
		})

		t.Run("pointer to time.Time", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/bad-time-ptr", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[struct{}, *time.Time], error) {
					return nil, nil
				})
			})
		})

		t.Run("inline with explicit header name", func(t *testing.T) {
			type namedInline struct {
				Header myHeaders `header:"X-Bad,inline"`
			}
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field cannot have a header name", func() {
				huma.Get(api, "/bad-named", func(ctx context.Context, input *struct{}) (*namedInline, error) {
					return nil, nil
				})
			})
		})
	})

	t.Run("Status and Body fields inside inline headers are not ignored", func(t *testing.T) {
		type respBody struct {
			Message string `json:"message"`
		}
		type headersWithReservedNames struct {
			Status string `header:"X-Status"`
			Body   string `header:"X-Body-Hash"`
		}
		type outputWithStatus struct {
			Status int
			Body   respBody
			Header headersWithReservedNames `header:",inline"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/reserved-names", func(ctx context.Context, input *struct{}) (*outputWithStatus, error) {
			return &outputWithStatus{
				Status: http.StatusCreated,
				Body:   respBody{Message: "created"},
				Header: headersWithReservedNames{
					Status: "ok-status",
					Body:   "sha256:abc",
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/reserved-names"].Get.Responses["200"].Headers
		require.NotNil(t, headers["X-Status"])
		assert.Equal(t, "string", headers["X-Status"].Schema.Type)
		require.NotNil(t, headers["X-Body-Hash"])
		assert.Equal(t, "string", headers["X-Body-Hash"].Schema.Type)

		res := api.Get("/reserved-names")
		assert.Equal(t, http.StatusCreated, res.Code)
		assert.JSONEq(t, `{"message":"created"}`, res.Body.String())
		assert.Equal(t, "ok-status", res.Header().Get("X-Status"))
		assert.Equal(t, "sha256:abc", res.Header().Get("X-Body-Hash"))
	})

	t.Run("same struct type embedded and inline caches ignore state independently", func(t *testing.T) {
		type SharedHeaders struct {
			Status string `header:"X-Status"`
			Body   string `header:"X-Body-Hash"`
			XOther string `header:"X-Other"`
		}
		type respBody struct {
			OK bool `json:"ok"`
		}
		type output struct {
			Status int
			Body   respBody
			SharedHeaders
			Inline SharedHeaders `header:",inline"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/shared-cache", func(ctx context.Context, input *struct{}) (*output, error) {
			return &output{
				Status: http.StatusAccepted,
				Body:   respBody{OK: true},
				SharedHeaders: SharedHeaders{
					Status: "ignored-embedded-status",
					Body:   "ignored-embedded-body",
					XOther: "from-embedded",
				},
				Inline: SharedHeaders{
					Status: "from-inline-status",
					Body:   "from-inline-body",
					XOther: "from-inline",
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/shared-cache"].Get.Responses["200"].Headers
		require.NotNil(t, headers["X-Status"])
		require.NotNil(t, headers["X-Body-Hash"])
		require.NotNil(t, headers["X-Other"])

		res := api.Get("/shared-cache")
		assert.Equal(t, http.StatusAccepted, res.Code)
		assert.JSONEq(t, `{"ok":true}`, res.Body.String())
		assert.Equal(t, "from-inline-status", res.Header().Get("X-Status"))
		assert.Equal(t, "from-inline-body", res.Header().Get("X-Body-Hash"))
		assert.Equal(t, "from-inline", res.Header().Get("X-Other"))
	})

	t.Run("embedded struct inside inline headers preserves Status and Body", func(t *testing.T) {
		type EmbeddedReserved struct {
			Status string `header:"X-Embedded-Status"`
			Body   string `header:"X-Embedded-Body"`
		}
		type outerHeaders struct {
			EmbeddedReserved
		}
		type respBody struct {
			OK bool `json:"ok"`
		}

		_, api := humatest.New(t)
		huma.Get(api, "/embedded-in-inline", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[respBody, outerHeaders], error) {
			return &inlineHeaderResp[respBody, outerHeaders]{
				Body: respBody{OK: true},
				Header: outerHeaders{
					EmbeddedReserved: EmbeddedReserved{
						Status: "emb-status",
						Body:   "emb-body",
					},
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/embedded-in-inline"].Get.Responses["200"].Headers
		require.NotNil(t, headers["X-Embedded-Status"])
		require.NotNil(t, headers["X-Embedded-Body"])

		res := api.Get("/embedded-in-inline")
		assert.Equal(t, http.StatusOK, res.Code)
		assert.Equal(t, "emb-status", res.Header().Get("X-Embedded-Status"))
		assert.Equal(t, "emb-body", res.Header().Get("X-Embedded-Body"))
	})

	t.Run("unexported and pointer scalar fields inside inline headers", func(t *testing.T) {
		type respBody struct {
			OK bool `json:"ok"`
		}
		type mixedHeaders struct {
			internal string  `header:"X-Internal"`
			Set      *string `header:"X-Set"`
			Unset    *string `header:"X-Unset"`
		}

		val := "present"
		_, api := humatest.New(t)
		huma.Get(api, "/mixed-inline", func(ctx context.Context, input *struct{}) (*inlineHeaderResp[respBody, mixedHeaders], error) {
			return &inlineHeaderResp[respBody, mixedHeaders]{
				Body: respBody{OK: true},
				Header: mixedHeaders{
					internal: "secret",
					Set:      &val,
					Unset:    nil,
				},
			}, nil
		})

		headers := api.OpenAPI().Paths["/mixed-inline"].Get.Responses["200"].Headers
		assert.Nil(t, headers["X-Internal"])
		assert.Nil(t, headers["internal"])
		require.NotNil(t, headers["X-Set"])
		assert.Equal(t, "string", headers["X-Set"].Schema.Type)
		require.NotNil(t, headers["X-Unset"])
		assert.Equal(t, "string", headers["X-Unset"].Schema.Type)

		res := api.Get("/mixed-inline")
		assert.Equal(t, http.StatusOK, res.Code)
		assert.Empty(t, res.Header().Values("X-Internal"))
		assert.Equal(t, "present", res.Header().Get("X-Set"))
		assert.Empty(t, res.Header().Values("X-Unset"))
	})
}

type inlineHeaderReq[B any, H any] struct {
	Body   B
	Header H `header:",inline"`
}

type inlineInputResolverHeaders struct {
	Token string `header:"X-Token"`
}

func (h *inlineInputResolverHeaders) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	if h.Token == "bad" {
		return []error{&huma.ErrorDetail{
			Location: prefix.With("header.X-Token"),
			Message:  "invalid token",
			Value:    h.Token,
		}}
	}
	return nil
}

var _ huma.ResolverWithPath = (*inlineInputResolverHeaders)(nil)

func TestRequestInlineHeaders(t *testing.T) {
	t.Run("generic wrapper with struct headers and Body field inside H", func(t *testing.T) {
		type reqBody struct {
			Message string `json:"message"`
		}
		type customHeaders struct {
			internal   string    `header:"X-Internal"`
			XCustom    string    `header:"X-Custom" required:"true" minLength:"3"`
			XCount     int       `header:"X-Count" default:"7"`
			IfModSince time.Time `header:"If-Modified-Since"`
			Body       string    `header:"X-Body-Hash"`
			NotAHeader string
		}

		var gotBody reqBody
		var gotHeaders customHeaders

		_, api := humatest.New(t)
		huma.Post(api, "/req-generic", func(ctx context.Context, input *inlineHeaderReq[reqBody, customHeaders]) (*struct{}, error) {
			gotBody = input.Body
			gotHeaders = input.Header
			return nil, nil
		})

		op := api.OpenAPI().Paths["/req-generic"].Post
		require.NotNil(t, op.RequestBody)
		require.NotNil(t, op.RequestBody.Content["application/json"])

		paramByName := map[string]*huma.Param{}
		for _, p := range op.Parameters {
			paramByName[p.Name] = p
		}
		require.NotNil(t, paramByName["X-Custom"])
		assert.Equal(t, "header", paramByName["X-Custom"].In)
		assert.True(t, paramByName["X-Custom"].Required)
		require.NotNil(t, paramByName["X-Count"])
		assert.Equal(t, "header", paramByName["X-Count"].In)
		require.NotNil(t, paramByName["If-Modified-Since"])
		assert.Equal(t, "header", paramByName["If-Modified-Since"].In)
		require.NotNil(t, paramByName["X-Body-Hash"])
		assert.Equal(t, "header", paramByName["X-Body-Hash"].In)
		assert.Nil(t, paramByName[",inline"])
		assert.Nil(t, paramByName["X-Internal"])
		assert.Nil(t, paramByName["NotAHeader"])

		resp := api.Post("/req-generic",
			"X-Custom: hello",
			"If-Modified-Since: Thu, 15 Jun 2023 10:30:00 GMT",
			"X-Body-Hash: sha256:xyz",
			"X-Internal: ignored",
			map[string]any{"message": "ping"},
		)
		assert.Equal(t, http.StatusNoContent, resp.Code, resp.Body.String())
		assert.Equal(t, "ping", gotBody.Message)
		assert.Equal(t, "hello", gotHeaders.XCustom)
		assert.Equal(t, 7, gotHeaders.XCount)
		assert.Equal(t, time.Date(2023, 6, 15, 10, 30, 0, 0, time.UTC), gotHeaders.IfModSince)
		assert.Equal(t, "sha256:xyz", gotHeaders.Body)
		assert.Empty(t, gotHeaders.internal)
		assert.Empty(t, gotHeaders.NotAHeader)

		// Validation error on required/minLength inline header produces clean PathBuffer location.
		respInvalid := api.Post("/req-generic",
			"X-Custom: ab",
			map[string]any{"message": "ping"},
		)
		assert.Equal(t, http.StatusUnprocessableEntity, respInvalid.Code, respInvalid.Body.String())
		assert.Contains(t, respInvalid.Body.String(), `"location":"header.X-Custom"`)
	})

	t.Run("nested inline headers two levels deep and ResolverWithPath everyPB", func(t *testing.T) {
		type innerHeaders struct {
			DeepCount IntNot3 `header:"X-Deep-Count"`
		}
		type outerHeaders struct {
			OuterCount IntNot3      `header:"X-Outer-Count"`
			Inner      innerHeaders `header:",inline"`
		}
		type req struct {
			Header outerHeaders `header:",inline"`
		}

		var gotOuter, gotDeep IntNot3
		_, api := humatest.New(t)
		huma.Get(api, "/req-nested", func(ctx context.Context, input *req) (*struct{}, error) {
			gotOuter = input.Header.OuterCount
			gotDeep = input.Header.Inner.DeepCount
			return nil, nil
		})

		op := api.OpenAPI().Paths["/req-nested"].Get
		paramByName := map[string]*huma.Param{}
		for _, p := range op.Parameters {
			paramByName[p.Name] = p
		}
		require.NotNil(t, paramByName["X-Outer-Count"])
		require.NotNil(t, paramByName["X-Deep-Count"])
		assert.Nil(t, paramByName[",inline"])

		okResp := api.Get("/req-nested", "X-Outer-Count: 4", "X-Deep-Count: 5")
		assert.Equal(t, http.StatusNoContent, okResp.Code, okResp.Body.String())
		assert.Equal(t, IntNot3(4), gotOuter)
		assert.Equal(t, IntNot3(5), gotDeep)

		// ResolverWithPath on fields inside 1-level and 2-level inline headers must emit
		// "header.<Name>", not "header.,inline.<field>".
		errResp := api.Get("/req-nested", "X-Outer-Count: 6", "X-Deep-Count: 9")
		assert.Equal(t, http.StatusUnprocessableEntity, errResp.Code, errResp.Body.String())
		assert.Contains(t, errResp.Body.String(), `"location":"header.X-Outer-Count"`)
		assert.Contains(t, errResp.Body.String(), `"location":"header.X-Deep-Count"`)
		assert.NotContains(t, errResp.Body.String(), `,inline`)
	})

	t.Run("ResolverWithPath on inline header struct itself", func(t *testing.T) {
		type reqBody struct {
			Name string `json:"name"`
		}

		_, api := humatest.New(t)
		huma.Post(api, "/req-struct-resolver", func(ctx context.Context, input *inlineHeaderReq[reqBody, inlineInputResolverHeaders]) (*struct{}, error) {
			return nil, nil
		})

		errResp := api.Post("/req-struct-resolver", "X-Token: bad", map[string]any{"name": "ok"})
		assert.Equal(t, http.StatusUnprocessableEntity, errResp.Code, errResp.Body.String())
		assert.Contains(t, errResp.Body.String(), `"location":"header.X-Token"`)
		assert.NotContains(t, errResp.Body.String(), `,inline`)
	})

	t.Run("invalid input inline header panics", func(t *testing.T) {
		type myHeaders struct {
			XCustom string `header:"X-Custom"`
		}

		t.Run("named inline", func(t *testing.T) {
			type namedInline struct {
				Header myHeaders `header:"X-Bad,inline"`
			}
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field cannot have a header name", func() {
				huma.Get(api, "/in-bad-named", func(ctx context.Context, input *namedInline) (*struct{}, error) {
					return nil, nil
				})
			})
		})

		t.Run("pointer to struct", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "pointers are not supported for form/header/path/query parameters", func() {
				huma.Get(api, "/in-bad-ptr-struct", func(ctx context.Context, input *inlineHeaderReq[struct{}, *myHeaders]) (*struct{}, error) {
					return nil, nil
				})
			})
		})

		t.Run("string", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/in-bad-str", func(ctx context.Context, input *inlineHeaderReq[struct{}, string]) (*struct{}, error) {
					return nil, nil
				})
			})
		})

		t.Run("pointer to string", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/in-bad-ptr-str", func(ctx context.Context, input *inlineHeaderReq[struct{}, *string]) (*struct{}, error) {
					return nil, nil
				})
			})
		})

		t.Run("time.Time", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/in-bad-time", func(ctx context.Context, input *inlineHeaderReq[struct{}, time.Time]) (*struct{}, error) {
					return nil, nil
				})
			})
		})

		t.Run("pointer to time.Time", func(t *testing.T) {
			_, api := humatest.New(t)
			assert.PanicsWithValue(t, "inline header field must be a struct", func() {
				huma.Get(api, "/in-bad-ptr-time", func(ctx context.Context, input *inlineHeaderReq[struct{}, *time.Time]) (*struct{}, error) {
					return nil, nil
				})
			})
		})
	})
}
