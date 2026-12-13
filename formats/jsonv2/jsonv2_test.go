//go:build go1.27 && goexperiment.jsonv2

package jsonv2

import (
	"context"
	"encoding/json/jsontext"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/danielgtaylor/huma/v2/internal/jsonv2flag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// legacyFormat is the encoding/json format. Package variables are set before
// init runs, so this is the value from before the import replaced it.
var legacyFormat = huma.DefaultJSONFormat

type echoBody struct {
	Name string         `json:"name" minLength:"2"`
	Wait time.Duration  `json:"wait,omitempty"`
	Tags []string       `json:"tags,omitempty"`
	Meta map[string]int `json:"meta,omitempty"`
}

type echoIO struct {
	Body echoBody
}

func echo[T any](_ context.Context, in *T) (*T, error) { return in, nil }

// newAPI returns an API that uses f for JSON.
func newAPI(tb testing.TB, f huma.Format) humatest.TestAPI {
	config := huma.DefaultConfig("Test", "1.0.0")
	config.Formats = map[string]huma.Format{"application/json": f, "json": f}
	_, api := humatest.New(tb, config)
	return api
}

// setStrictCasing sets huma.ValidateStrictCasing to v until tb ends.
func setStrictCasing(tb testing.TB, v bool) {
	old := huma.ValidateStrictCasing
	huma.ValidateStrictCasing = v
	tb.Cleanup(func() { huma.ValidateStrictCasing = old })
}

func TestImportEnablesV2(t *testing.T) {
	assert.True(t, huma.ValidateStrictCasing)
	assert.True(t, jsonv2flag.Imported)
	for _, f := range []huma.Format{huma.DefaultJSONFormat, huma.DefaultFormats["application/json"], huma.DefaultFormats["json"]} {
		var sb strings.Builder
		require.NoError(t, f.Marshal(&sb, []string(nil)))
		assert.Equal(t, "[]\n", sb.String()) // encoding/json writes "null\n"
	}
}

func TestAPI(t *testing.T) {
	for _, c := range []struct {
		name    string
		configs []huma.Config
	}{
		{"DefaultConfig", []huma.Config{huma.DefaultConfig("Test", "1.0.0")}},
		{"humatest default", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, api := humatest.New(t, c.configs...)
			huma.Post(api, "/echo", echo[echoIO])

			for _, tc := range []struct {
				name, body string
				status     int
				contains   string
			}{
				{"echo", `{"name":"ab","wait":1500000000,"meta":{"z":1,"a":2}}`, http.StatusOK, `"name":"ab","wait":1500000000,"meta":{"a":2,"z":1}}` + "\n"},
				{"case variant", `{"NAME":"ab"}`, http.StatusUnprocessableEntity, "expected required property name to be present"},
				{"duplicate name", `{"name":"ab","name":"x"}`, http.StatusBadRequest, "duplicate object member name"},
				{"invalid UTF-8", "{\"name\":\"a\xffb\"}", http.StatusBadRequest, "invalid UTF-8"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					resp := api.Post("/echo", "Content-Type: application/json", strings.NewReader(tc.body))
					assert.Equal(t, tc.status, resp.Code, resp.Body.String())
					assert.Contains(t, resp.Body.String(), tc.contains)
					assert.True(t, jsontext.Value(resp.Body.Bytes()).IsValid(), "response must be valid JSON")
				})
			}
		})
	}
}

// TestCaseIgnore makes sure that a key that reaches a case:ignore field is
// validated against it.
func TestCaseIgnore(t *testing.T) {
	type body struct {
		_    struct{} `additionalProperties:"true"`
		Name string   `json:"name,omitempty,case:ignore" maxLength:"3"`
	}
	_, api := humatest.New(t)
	huma.Post(api, "/echo", echo[struct{ Body body }])

	for in, want := range map[string]string{
		`{"NAME":"abc"}`:    `"name":"abc"`,
		`{"NAME":"abcd"}`:   "expected length <= 3",
		`{"n_a-me":"abcd"}`: "expected length <= 3",
	} {
		resp := api.Post("/echo", "Content-Type: application/json", strings.NewReader(in))
		assert.Contains(t, resp.Body.String(), want, in)
	}
}

func TestMarshal(t *testing.T) {
	var sb strings.Builder
	require.NoError(t, huma.DefaultJSONFormat.Marshal(&sb, "a\xffb"))
	assert.Equal(t, "\"a�b\"\n", sb.String())

	sb.Reset()
	require.Error(t, huma.DefaultJSONFormat.Marshal(&sb, struct {
		A string   `json:"a"`
		B chan int `json:"b"`
	}{A: "x"}))
	assert.Empty(t, sb.String(), "a failed marshal must write nothing")

	sb.Reset()
	require.NoError(t, huma.DefaultJSONFormat.Marshal(&sb, &huma.ErrorModel{Title: "x"}))
	assert.JSONEq(t, `{"title":"x"}`, sb.String())
}

// TestErrorParity makes sure that a validation error (422) has the same body
// with and without the import. The only difference is an empty value, which
// omitempty omits with v2.
func TestErrorParity(t *testing.T) {
	post := func(f huma.Format, strictCasing bool) string {
		setStrictCasing(t, strictCasing)
		api := newAPI(t, f)
		huma.Post(api, "/echo", echo[echoIO])
		resp := api.Post("/echo", map[string]any{"name": ""})
		require.Equal(t, http.StatusUnprocessableEntity, resp.Code, resp.Body.String())
		return resp.Body.String()
	}
	v1, v2 := post(legacyFormat, false), post(format, true)
	assert.Contains(t, v1, `,"value":""`)
	assert.Equal(t, strings.Replace(v1, `,"value":""`, "", 1), v2)
}
