package huma_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
)

// enumColor is a named string type whose schema lists its typed constants as
// enum values, as in the SchemaTransformer example from issue #600.
type enumColor string

const (
	enumColorRed  enumColor = "red"
	enumColorBlue enumColor = "blue"
)

func (enumColor) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	s.Enum = []any{enumColorRed, enumColorBlue}
	s.PrecomputeMessages()
	return s
}

func mapTo[A, B any](s []A, f func(A) B) []B {
	r := make([]B, len(s))
	for i, v := range s {
		r[i] = f(v)
	}
	return r
}

var validateTests = []struct {
	name    string
	typ     reflect.Type
	s       *huma.Schema
	input   any
	mode    huma.ValidateMode
	errs    []string
	panic   string
	before  func()
	cleanup func()
}{
	{
		name:  "bool success",
		typ:   reflect.TypeFor[bool](),
		input: true,
	},
	{
		name:  "expected bool",
		typ:   reflect.TypeFor[bool](),
		input: 1.23,
		errs:  []string{"expected boolean"},
	},
	{
		name:  "int success",
		typ:   reflect.TypeFor[int](),
		input: 0,
	},
	{
		name:  "int from float64 success",
		typ:   reflect.TypeFor[int](),
		input: float64(0),
	},
	{
		name:  "int from int8 success",
		typ:   reflect.TypeFor[int](),
		input: int8(0),
	},
	{
		name:  "int from int16 success",
		typ:   reflect.TypeFor[int](),
		input: int16(0),
	},
	{
		name:  "int from int32 success",
		typ:   reflect.TypeFor[int](),
		input: int32(0),
	},
	{
		name:  "int from int64 success",
		typ:   reflect.TypeFor[int](),
		input: int64(0),
	},
	{
		name:  "int from uint success",
		typ:   reflect.TypeFor[int](),
		input: uint(0),
	},
	{
		name:  "int from uint8 success",
		typ:   reflect.TypeFor[int](),
		input: uint8(0),
	},
	{
		name:  "int from uint16 success",
		typ:   reflect.TypeFor[int](),
		input: uint16(0),
	},
	{
		name:  "int from uint32 success",
		typ:   reflect.TypeFor[int](),
		input: uint32(0),
	},
	{
		name:  "int from uint64 success",
		typ:   reflect.TypeFor[int](),
		input: uint64(0),
	},
	{
		name:  "float64 from int success",
		typ:   reflect.TypeFor[float64](),
		input: 0,
	},
	{
		name:  "float64 from float32 success",
		typ:   reflect.TypeFor[float64](),
		input: float32(0),
	},
	{
		name:  "int64 success",
		typ:   reflect.TypeFor[int](),
		input: int64(0),
	},
	{
		name:  "expected number int",
		typ:   reflect.TypeFor[int](),
		input: "",
		errs:  []string{"expected integer"},
	},
	{
		name:  "expected number int from float64",
		typ:   reflect.TypeFor[int](),
		input: float64(1.5),
		errs:  []string{"expected integer"},
	},
	{
		name:  "expected number float64",
		typ:   reflect.TypeFor[float64](),
		input: "",
		errs:  []string{"expected number"},
	},
	{
		name: "minimum success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" minimum:\"1\""
		}](),
		input: map[string]any{"value": 1},
	},
	{
		name: "minimum fail",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" minimum:\"1\""
		}](),
		input: map[string]any{"value": 0},
		errs:  []string{"expected number >= 1"},
	},
	{
		name: "exclusive minimum success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" exclusiveMinimum:\"1\""
		}](),
		input: map[string]any{"value": 2},
	},
	{
		name: "exclusive minimum fail",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" exclusiveMinimum:\"1\""
		}](),
		input: map[string]any{"value": 1},
		errs:  []string{"expected number > 1"},
	},
	{
		name: "maximum success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" maximum:\"1\""
		}](),
		input: map[string]any{"value": 1},
	},
	{
		name: "maximum fail",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" maximum:\"1\""
		}](),
		input: map[string]any{"value": 2},
		errs:  []string{"expected number <= 1"},
	},
	{
		name: "exclusive maximum success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" exclusiveMaximum:\"1\""
		}](),
		input: map[string]any{"value": 0},
	},
	{
		name: "exclusive maximum fail",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" exclusiveMaximum:\"1\""
		}](),
		input: map[string]any{"value": 1},
		errs:  []string{"expected number < 1"},
	},
	{
		name: "multiple of success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" multipleOf:\"5\""
		}](),
		input: map[string]any{"value": 10},
	},
	{
		name: "multiple of fail",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" multipleOf:\"5\""
		}](),
		input: map[string]any{"value": 2},
		errs:  []string{"expected number to be a multiple of 5"},
	},
	{
		name: "multiple of float success",
		typ: reflect.TypeFor[struct {
			Value float64 "json:\"value\" multipleOf:\"0.01\""
		}](),
		input: map[string]any{"value": 0.36},
	},
	{
		name: "multiple of negative float success",
		typ: reflect.TypeFor[struct {
			Value float64 "json:\"value\" multipleOf:\"0.1\""
		}](),
		input: map[string]any{"value": -0.3},
	},
	{
		name: "multiple of negative float fail",
		typ: reflect.TypeFor[struct {
			Value float64 "json:\"value\" multipleOf:\"0.1\""
		}](),
		input: map[string]any{"value": -0.35},
		errs:  []string{"expected number to be a multiple of 0.1"},
	},
	{
		name:  "string success",
		typ:   reflect.TypeFor[string](),
		input: "",
	},
	{
		name:  "expected string",
		typ:   reflect.TypeFor[string](),
		input: 1,
		errs:  []string{"expected string"},
	},
	{
		name: "min length success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" minLength:\"1\""
		}](),
		input: map[string]any{"value": "a"},
	},
	{
		name: "min length fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" minLength:\"1\""
		}](),
		input: map[string]any{"value": ""},
		errs:  []string{"expected length >= 1"},
	},
	{
		name: "max length success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"1\""
		}](),
		input: map[string]any{"value": "a"},
	},
	{
		name: "non ascii max length success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"2\""
		}](),
		input: map[string]any{"value": "аб"},
	},
	{
		name: "max length fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"1\""
		}](),
		input: map[string]any{"value": "ab"},
		errs:  []string{"expected length <= 1"},
	},
	{
		name: "pattern success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" pattern:\"^[a-z]+$\""
		}](),
		input: map[string]any{"value": "a"},
	},
	{
		name: "pattern fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" pattern:\"^[a-z]+$\""
		}](),
		input: map[string]any{"value": "a1"},
		errs:  []string{"expected string to match pattern ^[a-z]+$"},
	},
	{
		name: "pattern custom message fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" pattern:\"^[a-z]+$\" patternDescription:\"alphabetical\""
		}](),
		input: map[string]any{"value": "b@2"},
		errs:  []string{"expected string to be alphabetical"},
	},
	{
		name: "pattern invalid",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" pattern:\"^[a-\""
		}](),
		input: map[string]any{"value": "a1"},
		panic: "error parsing regexp",
	},
	{
		name: "datetime success",
		typ: reflect.TypeFor[struct {
			Value time.Time "json:\"value\""
		}](),
		input: map[string]any{"value": []byte("2020-03-07T22:22:06-08:00")},
	},
	{
		name: "datetime string success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"date-time\""
		}](),
		input: map[string]any{"value": []byte("2020-03-07T22:22:06-08:00")},
	},
	{
		name: "expected datetime",
		typ: reflect.TypeFor[struct {
			Value time.Time "json:\"value\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 3339 date-time"},
	},
	{
		name: "date-time-http success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"date-time-http\""
		}](),
		input: map[string]any{"value": []byte("Mon, 01 Jan 2023 12:00:00 GMT")},
	},
	{
		name: "expected date-time-http",
		typ: reflect.TypeFor[struct {
			Value time.Time "json:\"value\" format:\"date-time-http\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 1123 date-time"},
	},
	{
		name: "date success",
		typ: reflect.TypeFor[struct {
			Value time.Time "json:\"value\" format:\"date\""
		}](),
		input: map[string]any{"value": "2020-03-07"},
	},
	{
		name: "expected date",
		typ: reflect.TypeFor[struct {
			Value time.Time "json:\"value\" format:\"date\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 3339 date"},
	},
	{
		name: "time success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"time\""
		}](),
		input: map[string]any{"value": "22:22:06-08:00"},
	},
	{
		name: "expected time",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"time\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 3339 time"},
	},
	{
		name: "duration success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"duration\""
		}](),
		input: map[string]any{"value": "1h30m20s"},
	},
	{
		name: "expected duration",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"duration\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected duration: time: invalid duration \"bad\""},
	},
	{
		name: "email success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"email\""
		}](),
		input: map[string]any{"value": "alice@example.com"},
	},
	{
		name: "expected email",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"email\""
		}](),
		input: map[string]any{"value": "alice"},
		errs:  []string{"expected string to be RFC 5322 email: mail: missing '@' or angle-addr"},
	},
	{
		name: "expected email bare addr-spec rejects mailbox with display name",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"email\""
		}](),
		input: map[string]any{"value": "Alice <alice@example.com>"},
		errs:  []string{"expected string to be RFC 5322 email (addr-spec only, no display name)"},
	},
	{
		name: "expected idn-email bare addr-spec rejects mailbox with display name",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"idn-email\""
		}](),
		input: map[string]any{"value": "Name <user@example.com>"},
		errs:  []string{"expected string to be RFC 5322 email (addr-spec only, no display name)"},
	},
	{
		name: "hostname success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"hostname\""
		}](),
		input: map[string]any{"value": "example.com"},
	},
	{
		name: "expected hostname",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"hostname\""
		}](),
		input: map[string]any{"value": "%$^"},
		errs:  []string{"expected string to be RFC 5890 hostname"},
	},
	{
		name: "ipv4 success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ipv4\""
		}](),
		input: map[string]any{"value": "127.0.0.1"},
	},
	{
		name: "expected ipv4",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ipv4\""
		}](),
		input: map[string]any{"value": "1234"},
		errs:  []string{"expected string to be RFC 2673 ipv4"},
	},
	{
		name: "ipv6 success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ipv6\""
		}](),
		input: map[string]any{"value": "2001:0db8:85a3:0000:0000:8a2e:0370:7334"},
	},
	{
		name: "expected ipv6",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ipv6\""
		}](),
		input: map[string]any{"value": "1234"},
		errs:  []string{"expected string to be RFC 2373 ipv6"},
	},
	{
		name: "ipv4 success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ip\""
		}](),
		input: map[string]any{"value": "127.0.0.1"},
	},
	{
		name: "ipv6 success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ip\""
		}](),
		input: map[string]any{"value": "2001:0db8:85a3:0000:0000:8a2e:0370:7334"},
	},
	{
		name: "expected ipv4 or ipv6",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"ip\""
		}](),
		input: map[string]any{"value": "1234"},
		errs:  []string{"expected string to be either RFC 2673 ipv4 or RFC 2373 ipv6"},
	},
	{
		name: "uri success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri\""
		}](),
		input: map[string]any{"value": "http://example.com"},
	},
	{
		name: "expected uri",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri\""
		}](),
		input: map[string]any{"value": ":"},
		errs:  []string{"expected string to be RFC 3986 uri: parse \":\": missing protocol scheme"},
	},
	{
		name: "expected uri absolute rejects empty string",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri\""
		}](),
		input: map[string]any{"value": ""},
		errs:  []string{"expected string to be RFC 3986 absolute uri (non-empty scheme)"},
	},
	{
		name: "expected uri absolute rejects path-only reference",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri\""
		}](),
		input: map[string]any{"value": "/relative"},
		errs:  []string{"expected string to be RFC 3986 absolute uri (non-empty scheme)"},
	},
	{
		name: "expected uri absolute rejects scheme-less token",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri\""
		}](),
		input: map[string]any{"value": "foo"},
		errs:  []string{"expected string to be RFC 3986 absolute uri (non-empty scheme)"},
	},
	{
		name: "uri-reference allows relative path",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri-reference\""
		}](),
		input: map[string]any{"value": "/relative"},
	},
	{
		name: "uuid success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "123e4567-e89b-12d3-a456-426655440000"},
	},
	{
		name: "uuid success prefix",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "urn:uuid:123e4567-e89b-12d3-a456-426655440000"},
	},
	{
		name: "uuid success braces",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "{123e4567-e89b-12d3-a456-426655440000}"},
	},
	{
		name: "expected uuid",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid UUID length: 3"},
	},
	{
		name: "expected uuid prefix",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "urn:test:123e4567-e89b-12d3-a456-426655440000"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid urn prefix: \"urn:test:\""},
	},
	{
		name: "expected uuid bracket",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "[123e4567-e89b-12d3-a456-426655440000]"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid bracketed UUID format"},
	},
	{
		name: "expected uuid format",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "12345678gabc1234abcd1234abcd1234"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid UUID format"},
	},
	{
		name: "expected uuid format",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "12345678gabc1234abcd1234abcd12345678"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid UUID format"},
	},
	{
		name: "expected uuid format",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uuid\""
		}](),
		input: map[string]any{"value": "\n23e4567-e89b-12d3-a456-426655440000"},
		errs:  []string{"expected string to be RFC 4122 uuid: invalid UUID format"},
	},
	{
		name: "uritemplate success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri-template\""
		}](),
		input: map[string]any{"value": "/items/{item-id}/history"},
	},
	{
		name: "expected uritemplate bad url",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri-template\""
		}](),
		input: map[string]any{"value": ":"},
		errs:  []string{"expected string to be RFC 3986 uri: parse \":\": missing protocol scheme"},
	},
	{
		name: "expected uritemplate",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"uri-template\""
		}](),
		input: map[string]any{"value": "missing{"},
		errs:  []string{"expected string to be RFC 6570 uri-template"},
	},
	{
		name: "jsonpointer success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"json-pointer\""
		}](),
		input: map[string]any{"value": "/foo/bar"},
	},
	{
		name: "expected jsonpointer",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"json-pointer\""
		}](),
		input: map[string]any{"value": "bad"},
		errs:  []string{"expected string to be RFC 6901 json-pointer"},
	},
	{
		name: "rel jsonpointer success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"relative-json-pointer\""
		}](),
		input: map[string]any{"value": "0"},
	},
	{
		name: "expected rel jsonpointer",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"relative-json-pointer\""
		}](),
		input: map[string]any{"value": "/bad"},
		errs:  []string{"expected string to be RFC 6901 relative-json-pointer"},
	},
	{
		name: "regex success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"regex\""
		}](),
		input: map[string]any{"value": "^[0-9a-f]+$"},
	},
	{
		name: "expected regex",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" format:\"regex\""
		}](),
		input: map[string]any{"value": "^[bad"},
		errs:  []string{"expected string to be regex: error parsing regexp: missing closing ]: `[bad`"},
	},
	{
		name: "base64 byte success",
		typ: reflect.TypeFor[struct {
			Value []byte "json:\"value\""
		}](),
		input: map[string]any{"value": []byte("ABCD")},
	},
	{
		name: "base64 empty byte success",
		typ: reflect.TypeFor[struct {
			Value []byte "json:\"value\""
		}](),
		input: map[string]any{"value": []byte("")},
	},
	{
		name: "base64 string success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" encoding:\"base64\""
		}](),
		input: map[string]any{"value": "ABCD"},
	},
	{
		name: "base64 empty string success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" encoding:\"base64\""
		}](),
		input: map[string]any{"value": ""},
	},
	{
		name: "base64 fail",
		typ: reflect.TypeFor[struct {
			Value []byte "json:\"value\""
		}](),
		input: map[string]any{"value": []byte("!")},
		errs:  []string{"expected string to be base64 encoded"},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]any](),
		input: []any{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]int](),
		input: []int{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]int8](),
		input: []int8{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]int16](),
		input: []int16{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]int32](),
		input: []int32{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]int64](),
		input: []int64{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]uint](),
		input: []uint{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]uint16](),
		input: []uint16{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]uint32](),
		input: []uint32{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]uint64](),
		input: []uint64{1, 2, 3},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]float32](),
		input: []float32{1.1, 2.3, 3.52},
	},
	{
		name:  "array success",
		typ:   reflect.TypeFor[[]float64](),
		input: []float64{3.1, 2.3, 3.62},
	},
	{
		name:  "expected array",
		typ:   reflect.TypeFor[[]any](),
		input: 1,
		errs:  []string{"expected array"},
	},
	{
		name: "min items success",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" minItems:\"1\""
		}](),
		input: map[string]any{"value": []any{1}},
	},
	{
		name: "expected min items",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" minItems:\"1\""
		}](),
		input: map[string]any{"value": []any{}},
		errs:  []string{"expected array length >= 1"},
	},
	{
		name: "max items success",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" maxItems:\"1\""
		}](),
		input: map[string]any{"value": []any{1}},
	},
	{
		name: "expected max items",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" maxItems:\"1\""
		}](),
		input: map[string]any{"value": []any{1, 2}},
		errs:  []string{"expected array length <= 1"},
	},
	{
		name: "unique success",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" uniqueItems:\"true\""
		}](),
		input: map[string]any{"value": []any{1, 2, 3, 4, 5}},
	},
	{
		name: "expected unique",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" uniqueItems:\"true\""
		}](),
		input: map[string]any{"value": []any{1, 2, 1, 3}},
		errs:  []string{"expected array items to be unique"},
	},
	{
		// Regression test for issue #1042:
		// uniqueItems validation must NOT panic when array items are
		// non-hashable types (e.g. objects decoded from JSON like [{}]).
		// Expected: a 422 type-validation error, not a server crash.
		name: "uniqueItems with unhashable object element must not panic",
		typ: reflect.TypeFor[struct {
			Value []string "json:\"value\" uniqueItems:\"true\""
		}](),
		input: map[string]any{"value": []any{map[string]any{"key": "val"}}},
		errs:  []string{"expected string"},
	},
	{
		// Regression test for issue #1042:
		// Duplicate unhashable objects should still be detected as non-unique.
		name: "uniqueItems detects duplicate unhashable objects",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" uniqueItems:\"true\""
		}](),
		input: map[string]any{"value": []any{
			map[string]any{"a": 1},
			map[string]any{"a": 1},
		}},
		errs: []string{"expected array items to be unique"},
	},
	{
		// Regression test for issue #1042:
		// Mixed arrays (some hashable, some not) must not panic.
		name: "uniqueItems with mixed hashable and unhashable elements must not panic",
		typ: reflect.TypeFor[struct {
			Value []any "json:\"value\" uniqueItems:\"true\""
		}](),
		input: map[string]any{"value": []any{"ok", map[string]any{"k": "v"}}},
	},

	{
		name:  "map success",
		typ:   reflect.TypeFor[map[string]int](),
		input: map[string]any{"one": 1, "two": 2},
	},
	{
		name:  "map any success",
		typ:   reflect.TypeFor[map[string]int](),
		input: map[any]any{"one": 1, "two": 2},
	},
	{
		name:  "map any int success",
		typ:   reflect.TypeFor[map[int]string](),
		input: map[any]any{1: "one", 2: "two"},
	},
	{
		name:  "expected map item",
		typ:   reflect.TypeFor[map[any]int](),
		input: map[string]any{"one": 1, "two": true},
		errs:  []string{"expected integer"},
	},
	{
		name:  "expected map any item",
		typ:   reflect.TypeFor[map[any]int](),
		input: map[any]any{"one": 1, "two": true},
		errs:  []string{"expected integer"},
	},
	{
		name: "map any properties with additional properties schema success",
		s: &huma.Schema{
			Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{
				"name": {Type: huma.TypeString},
			},
			AdditionalProperties: &huma.Schema{Type: huma.TypeInteger},
		},
		input: map[any]any{"name": "foo", "extra": 1},
	},
	{
		name: "map any additional properties schema fail",
		s: &huma.Schema{
			Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{
				"name": {Type: huma.TypeString},
			},
			AdditionalProperties: &huma.Schema{Type: huma.TypeInteger},
		},
		input: map[any]any{"name": "foo", "extra": "bar"},
		errs:  []string{"expected integer"},
	},
	{
		name: "map minProps success",
		typ: reflect.TypeFor[struct {
			Value map[string]int "json:\"value\" minProperties:\"1\""
		}](),
		input: map[string]any{
			"value": map[string]any{"one": 1},
		},
	},
	{
		name: "map any minProps success",
		typ: reflect.TypeFor[struct {
			Value map[any]int "json:\"value\" minProperties:\"1\""
		}](),
		input: map[any]any{
			"value": map[any]any{"one": 1},
		},
	},
	{
		name: "expected map minProps",
		typ: reflect.TypeFor[struct {
			Value map[string]int "json:\"value\" minProperties:\"1\""
		}](),
		input: map[string]any{
			"value": map[string]any{},
		},
		errs: []string{"expected object with at least 1 properties"},
	},
	{
		name: "expected map any minProps",
		typ: reflect.TypeFor[struct {
			Value map[any]int "json:\"value\" minProperties:\"1\""
		}](),
		input: map[any]any{
			"value": map[any]any{},
		},
		errs: []string{"expected object with at least 1 properties"},
	},
	{
		name: "map maxProps success",
		typ: reflect.TypeFor[struct {
			Value map[string]int "json:\"value\" maxProperties:\"1\""
		}](),
		input: map[string]any{
			"value": map[string]any{"one": 1},
		},
	},
	{
		name: "map any maxProps success",
		typ: reflect.TypeFor[struct {
			Value map[any]int "json:\"value\" maxProperties:\"1\""
		}](),
		input: map[any]any{
			"value": map[any]any{"one": 1},
		},
	},
	{
		name: "expected map maxProps",
		typ: reflect.TypeFor[struct {
			Value map[string]int "json:\"value\" maxProperties:\"1\""
		}](),
		input: map[string]any{
			"value": map[string]any{"one": 1, "two": 2},
		},
		errs: []string{"expected object with at most 1 properties"},
	},
	{
		name: "expected map any maxProps",
		typ: reflect.TypeFor[struct {
			Value map[any]int "json:\"value\" maxProperties:\"1\""
		}](),
		input: map[any]any{
			"value": map[any]any{"one": 1, "two": 2},
		},
		errs: []string{"expected object with at most 1 properties"},
	},
	{
		name: "json.RawMessage success",
		typ: reflect.TypeFor[struct {
			Value json.RawMessage "json:\"value\""
		}](),
		input: map[string]any{"value": map[string]any{"some": []any{"thing"}}},
	},
	{
		name:  "object struct success",
		typ:   reflect.TypeFor[struct{}](),
		input: map[string]any{},
	},
	{
		name:  "object struct any success",
		typ:   reflect.TypeFor[struct{}](),
		input: map[any]any{},
	},
	{
		name:  "expected object",
		typ:   reflect.TypeFor[struct{}](),
		input: true,
		errs:  []string{"expected object"},
	},
	{
		name: "object optional success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\""
		}](),
		input: map[string]any{},
	},
	{
		name: "object any optional success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\""
		}](),
		input: map[any]any{},
	},
	{
		name: "readOnly set success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeWriteToServer,
		input: map[string]any{"value": "whoops"},
	},
	{
		name: "readOnly any set success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeWriteToServer,
		input: map[any]any{"value": "whoops"},
	},
	{
		name: "readOnly missing success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeWriteToServer,
		input: map[string]any{},
	},
	{
		name: "readOnly any missing success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeWriteToServer,
		input: map[any]any{},
	},
	{
		name: "readOnly missing fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeReadFromServer,
		input: map[string]any{},
		errs:  []string{"expected required property value to be present"},
	},
	{
		name: "readOnly any missing fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" readOnly:\"true\""
		}](),
		mode:  huma.ModeReadFromServer,
		input: map[any]any{},
		errs:  []string{"expected required property value to be present"},
	},
	{
		name: "writeOnly missing fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" writeOnly:\"true\""
		}](),
		mode:  huma.ModeReadFromServer,
		input: map[string]any{"value": "should not be set"},
		errs:  []string{"write only property is non-zero"},
	},
	{
		name: "writeOnly any missing fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" writeOnly:\"true\""
		}](),
		mode:  huma.ModeReadFromServer,
		input: map[any]any{"value": "should not be set"},
		errs:  []string{"write only property is non-zero"},
	},
	{
		name: "case-insensive success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\""
		}](),
		input: map[string]any{"VaLuE": "works"},
	},
	{
		name: "case-insensive fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"VaLuE": "fails"},
		errs:  []string{"expected length <= 3"},
	},
	{
		name: "case-insensitive variant alongside exact key fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"value": "ok", "VALUE": "fails"},
		errs:  []string{"expected length <= 3"},
	},
	{
		name: "case-insensitive variant dependent required fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" dependentRequired:\"other\""
			Other string "json:\"other,omitempty\""
		}](),
		input: map[string]any{"VALUE": "x"},
		errs:  []string{"expected property other to be present when value is present"},
	},
	{
		name: "case-insensitive variant dependent required with null exact key fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" dependentRequired:\"other\""
			Other string "json:\"other,omitempty\""
		}](),
		input: map[string]any{"value": nil, "VALUE": "x"},
		errs:  []string{"expected property other to be present when value is present"},
	},
	{
		name: "case-insensitive variant dependent required satisfied success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" dependentRequired:\"other\""
			Other string "json:\"other,omitempty\""
		}](),
		input: map[string]any{"VALUE": "x", "other": "y"},
	},
	{
		name: "case-insensitive multiple variants fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"VALUE": "ok", "Value": "fails"},
		errs:  []string{"expected length <= 3"},
	},
	{
		name: "case-insensitive null variant success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" maxLength:\"3\""
		}](),
		input: map[string]any{"value": "ok", "VALUE": nil},
	},
	{
		name: "case-insensitive null variant required fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\""
		}](),
		input: map[string]any{"VALUE": nil},
		errs:  []string{"expected string"},
	},
	{
		name: "case-insensitive variant without additional properties fail",
		typ: reflect.TypeFor[struct {
			_     struct{} "additionalProperties:\"false\""
			Value string   "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"value": "ok", "VALUE": "fails"},
		errs:  []string{"expected length <= 3"},
	},
	{
		name: "case-insensitive nested variant fail",
		typ: reflect.TypeFor[struct {
			Inner struct {
				A int "json:\"a\" maximum:\"5\""
			} "json:\"inner\""
		}](),
		input: map[string]any{"inner": map[string]any{"a": 1}, "INNER": map[string]any{"a": 9}},
		errs:  []string{"expected number <= 5"},
	},
	{
		name: "case-insensitive variant matching several properties fail",
		typ: reflect.TypeFor[struct {
			Lower string "json:\"ab,omitempty\" maxLength:\"3\""
			Upper string "json:\"AB,omitempty\""
		}](),
		input: map[string]any{"Ab": "fails"},
		errs:  []string{"expected length <= 3"},
	},
	{
		name:    "case-sensitive variant with additional properties success",
		before:  func() { huma.ValidateStrictCasing = true },
		cleanup: func() { huma.ValidateStrictCasing = false },
		typ: reflect.TypeFor[struct {
			_     struct{} "additionalProperties:\"true\""
			Value string   "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"value": "ok", "Value": "ignored"},
	},
	{
		name:    "case-sensive fail",
		before:  func() { huma.ValidateStrictCasing = true },
		cleanup: func() { huma.ValidateStrictCasing = false },
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" maxLength:\"3\""
		}](),
		input: map[string]any{"VaLuE": "fails due to casing"},
		errs: []string{
			"expected required property value to be present",
			"unexpected property",
		},
	},
	{
		name: "unexpected property",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\""
		}](),
		input: map[string]any{"value2": "whoops"},
		errs:  []string{"unexpected property"},
	},
	{
		name: "unexpected property any",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\""
		}](),
		input: map[any]any{123: "whoops"},
		errs:  []string{"unexpected property"},
	},
	{
		name: "nested success",
		typ: reflect.TypeFor[struct {
			Items []struct {
				Value string "json:\"value\""
			} "json:\"items\""
		}](),
		input: map[string]any{"items": []any{map[string]any{"value": "hello"}}},
	},
	{
		name: "nested any success",
		typ: reflect.TypeFor[struct {
			Items []struct {
				Value string "json:\"value\""
			} "json:\"items\""
		}](),
		input: map[any]any{"items": []any{map[any]any{"value": "hello"}}},
	},
	{
		name: "expected nested",
		typ: reflect.TypeFor[struct {
			Items []struct {
				Value string "json:\"value\""
			} "json:\"items\""
		}](),
		input: map[string]any{"items": []any{map[string]any{}}},
		errs:  []string{"expected required property value to be present"},
	},
	{
		name: "expected nested any",
		typ: reflect.TypeFor[struct {
			Items []struct {
				Value string "json:\"value\""
			} "json:\"items\""
		}](),
		input: map[any]any{"items": []any{map[any]any{}}},
		errs:  []string{"expected required property value to be present"},
	},
	{
		name: "manual object property required",
		s: &huma.Schema{
			Type:     huma.TypeObject,
			Required: []string{"value"},
			Properties: map[string]*huma.Schema{
				"value": {Type: huma.TypeString},
			},
		},
		input: map[string]any{},
		errs:  []string{"expected required property value to be present"},
	},
	{
		name: "enum string success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" enum:\"one,two\""
		}](),
		input: map[string]any{"value": "one"},
	},
	{
		name: "enum int success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" enum:\"1,5,9\""
		}](),
		input: map[string]any{"value": 1.0},
	},
	{
		name: "enum uint16 success",
		typ: reflect.TypeFor[struct {
			Value uint16 "json:\"value\" enum:\"1,5,9\""
		}](),
		input: map[string]any{"value": 1.0},
	},
	{
		name: "enum array success",
		typ: reflect.TypeFor[struct {
			Value []int "json:\"value\" enum:\"1,5,9\""
		}](),
		input: map[string]any{"value": []any{1.0}},
	},
	{
		// Regression for #1044: enum tag values are stored as float64 while
		// query/path params are parsed as int64; the two must compare equal.
		name: "enum int success int64 value",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" enum:\"1,5,9\""
		}](),
		input: map[string]any{"value": int64(5)},
	},
	{
		name: "enum int int64 value not in enum",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" enum:\"1,5,9\""
		}](),
		input: map[string]any{"value": int64(2)},
		errs:  []string{"expected value to be one of \"1, 5, 9\""},
	},
	{
		// Custom Schema() emitting float64 enum values, validated against an
		// int64 value (the query/path parameter path from #1044).
		name: "enum integer float64 stored int64 value",
		s: &huma.Schema{
			Type: huma.TypeInteger,
			Enum: []any{float64(1), float64(2)},
		},
		input: int64(2),
	},
	{
		// json.Number is produced by decoders configured with UseNumber().
		name:  "number json.Number success",
		s:     &huma.Schema{Type: huma.TypeNumber},
		input: json.Number("5.5"),
	},
	{
		name: "enum integer json.Number value",
		s: &huma.Schema{
			Type: huma.TypeInteger,
			Enum: []any{float64(1), float64(2)},
		},
		input: json.Number("2"),
	},
	{
		name:  "number invalid json.Number",
		s:     &huma.Schema{Type: huma.TypeNumber},
		input: json.Number("not-a-number"),
		errs:  []string{"expected number"},
	},
	{
		// Regression for #600: enum values may be a named string type while
		// the decoded value is a plain string; the two must compare equal.
		name: "enum named string type success",
		typ: reflect.TypeFor[struct {
			Value enumColor "json:\"value\""
		}](),
		input: map[string]any{"value": "red"},
	},
	{
		name: "enum named string type value not in enum",
		typ: reflect.TypeFor[struct {
			Value enumColor "json:\"value\""
		}](),
		input: map[string]any{"value": "green"},
		errs:  []string{"expected value to be one of \"red, blue\""},
	},
	{
		name: "enum string schema named string values",
		s: &huma.Schema{
			Type: huma.TypeString,
			Enum: []any{enumColorRed, enumColorBlue},
		},
		input: "blue",
	},
	{
		name: "expected enum",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" enum:\"one,two\""
		}](),
		input: map[string]any{"value": "three"},
		errs:  []string{"expected value to be one of \"one, two\""},
	},
	{
		// Regression for issue #1181: enum values may be arrays/objects decoded
		// from JSON, which are uncomparable and must not panic on ==.
		name: "enum array value success",
		s: &huma.Schema{
			Enum: []any{[]any{"a"}, []any{"b"}},
		},
		input: []any{"a"},
	},
	{
		name: "enum array value not in enum",
		s: &huma.Schema{
			Enum: []any{[]any{"a"}, []any{"b"}},
		},
		input: []any{"c"},
		errs:  []string{"expected value to be one of \"[a], [b]\""},
	},
	{
		name: "enum object value success",
		s: &huma.Schema{
			Enum: []any{map[string]any{"a": 1.0}},
		},
		input: map[string]any{"a": 1.0},
	},
	{
		name: "enum array of interface holding slice",
		s: &huma.Schema{
			Enum: []any{[1]any{[]any{"a"}}},
		},
		input: [1]any{[]any{"a"}},
	},
	{
		name: "const string success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" const:\"fixed\""
		}](),
		input: map[string]any{"value": "fixed"},
	},
	{
		name: "const int success",
		typ: reflect.TypeFor[struct {
			Value int "json:\"value\" const:\"42\""
		}](),
		input: map[string]any{"value": 42.0},
	},
	{
		name: "const bool success",
		typ: reflect.TypeFor[struct {
			Value bool "json:\"value\" const:\"true\""
		}](),
		input: map[string]any{"value": true},
	},
	{
		name: "expected const",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" const:\"fixed\""
		}](),
		input: map[string]any{"value": "not fixed"},
		errs:  []string{"expected value to be fixed"},
	},
	{
		name: "optional success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" minLength:\"1\""
		}](),
		input: map[string]any{},
	},
	{
		name: "optional null success",
		typ: reflect.TypeFor[struct {
			Value *string "json:\"value,omitempty\" minLength:\"1\""
		}](),
		input: map[string]any{"value": nil},
	},
	{
		name: "optional any null success",
		typ: reflect.TypeFor[struct {
			Value *string "json:\"value,omitempty\" minLength:\"1\""
		}](),
		input: map[any]any{"value": nil},
	},
	{
		name: "optional fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value,omitempty\" minLength:\"1\""
		}](),
		input: map[string]any{"value": ""},
		errs:  []string{"expected length >= 1"},
	},
	{
		name: "hidden is optional",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" minLength:\"5\" hidden:\"true\""
		}](),
		input: map[any]any{},
	},
	{
		name: "hidden success",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" minLength:\"5\" hidden:\"true\""
		}](),
		input: map[any]any{"value": "abcde"},
	},
	{
		name: "hidden fail",
		typ: reflect.TypeFor[struct {
			Value string "json:\"value\" minLength:\"5\" hidden:\"true\""
		}](),
		input: map[any]any{"value": "abc"},
		errs:  []string{"expected length >= 5"},
	},
	{
		name: "dependentRequired empty success",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"dependent\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[string]any{},
		errs:  nil,
	},
	{
		name: "dependentRequired filled success",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"dependent\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[string]any{"value": "abc", "dependent": "123"},
		errs:  nil,
	},
	{
		name: "dependentRequired ignored success",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[string]any{},
		errs:  nil,
	},
	{
		name: "dependentRequired failure",
		typ: reflect.TypeFor[struct {
			Value1     string "json:\"value1,omitempty\" dependentRequired:\"dependent1,dependent3\""
			Dependent1 string "json:\"dependent1,omitempty\""
			Value2     string "json:\"value2,omitempty\" dependentRequired:\"dependent2,dependent3\""
			Dependent2 string "json:\"dependent2,omitempty\""
			Dependent3 string "json:\"dependent3,omitempty\""
		}](),
		input: map[string]any{"value1": "abc", "value2": "123"},
		errs: []string{
			"expected property dependent1 to be present when value1 is present",
			"expected property dependent3 to be present when value1 is present",
			"expected property dependent2 to be present when value2 is present",
			"expected property dependent3 to be present when value2 is present",
		},
	},
	{
		name: "dependentRequired empty success any",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"dependent\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[any]any{},
		errs:  nil,
	},
	{
		name: "dependentRequired filled success any",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"dependent\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[any]any{"value": "abc", "dependent": "123"},
		errs:  nil,
	},
	{
		name: "dependentRequired ignored success any",
		typ: reflect.TypeFor[struct {
			Value     string "json:\"value,omitempty\" dependentRequired:\"\""
			Dependent string "json:\"dependent,omitempty\""
		}](),
		input: map[any]any{},
		errs:  nil,
	},
	{
		name: "dependentRequired failure any",
		typ: reflect.TypeFor[struct {
			Value1     string "json:\"value1,omitempty\" dependentRequired:\"dependent1,dependent3\""
			Dependent1 string "json:\"dependent1,omitempty\""
			Value2     string "json:\"value2,omitempty\" dependentRequired:\"dependent2,dependent3\""
			Dependent2 string "json:\"dependent2,omitempty\""
			Dependent3 string "json:\"dependent3,omitempty\""
		}](),
		input: map[any]any{"value1": "abc", "value2": "123"},
		errs: []string{
			"expected property dependent1 to be present when value1 is present",
			"expected property dependent3 to be present when value1 is present",
			"expected property dependent2 to be present when value2 is present",
			"expected property dependent3 to be present when value2 is present",
		},
	},
	{
		name: "oneOf success bool",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeBoolean},
				{Type: huma.TypeString},
			},
		},
		input: true,
	},
	{
		name: "oneOf success string",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeBoolean},
				{Type: huma.TypeString},
			},
		},
		input: "hello",
	},
	{
		name: "oneOf fail zero",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeBoolean},
				{Type: huma.TypeString},
			},
		},
		input: 123,
		errs:  []string{"expected value to match exactly one schema but matched none"},
	},
	{
		name: "oneOf fail multi",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Maximum: new(float64(10))},
			},
		},
		input: 8,
		errs:  []string{"expected value to match exactly one schema but matched multiple"},
	},
	{
		name: "oneOf fail multi reports once",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Maximum: new(float64(10))},
				{Type: huma.TypeNumber},
			},
		},
		input: 8,
		errs:  []string{"expected value to match exactly one schema but matched multiple"},
	},
	{
		name: "anyOf success",
		s: &huma.Schema{
			AnyOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Maximum: new(float64(10))},
			},
		},
		input: 8,
	},
	{
		name: "anyOf fail",
		s: &huma.Schema{
			AnyOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Minimum: new(float64(10))},
			},
		},
		input: 1,
		errs:  []string{"expected value to match at least one schema but matched none"},
	},
	{
		name:  "null success",
		s:     &huma.Schema{Type: huma.TypeNull},
		input: nil,
	},
	{
		name:  "expected null",
		s:     &huma.Schema{Type: huma.TypeNull},
		input: "x",
		errs:  []string{"expected null"},
	},
	{
		name: "anyOf nullable success",
		s: &huma.Schema{
			AnyOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(40))},
				{Type: huma.TypeNull},
			},
		},
		input: nil,
	},
	{
		name: "anyOf nullable fail",
		s: &huma.Schema{
			AnyOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(40))},
				{Type: huma.TypeNull},
			},
		},
		input: 10,
		errs:  []string{"expected value to match at least one schema but matched none"},
	},
	{
		name:  "null mismatch skips enum",
		s:     &huma.Schema{Type: huma.TypeNull, Enum: []any{nil}},
		input: "x",
		errs:  []string{"expected null"},
	},
	{
		name: "oneOf nullable success",
		s: &huma.Schema{
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
				{Type: huma.TypeNull},
			},
		},
		input: "x",
	},
	{
		name: "allOf success",
		s: &huma.Schema{
			AllOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Maximum: new(float64(10))},
			},
		},
		input: 8,
	},
	{
		name: "allOf fail",
		s: &huma.Schema{
			AllOf: []*huma.Schema{
				{Type: huma.TypeNumber, Minimum: new(float64(5))},
				{Type: huma.TypeNumber, Maximum: new(float64(10))},
			},
		},
		input: 12,
		errs:  []string{"expected number <= 10"},
	},
	{
		name: "not success",
		s: &huma.Schema{
			Not: &huma.Schema{Type: huma.TypeNumber},
		},
		input: "hello",
	},
	{
		name: "not fail",
		s: &huma.Schema{
			Not: &huma.Schema{Type: huma.TypeNumber},
		},
		input: 5,
		errs:  []string{"expected value to not match schema"},
	},
	{
		name:  "nullable success",
		s:     &huma.Schema{Type: huma.TypeNumber, Nullable: true},
		input: nil,
	},
	{
		name: "pointer required field success",
		typ: reflect.TypeFor[struct {
			Field *int "json:\"field\" required:\"true\" nullable:\"true\""
		}](),
		input: map[string]any{"field": nil},
	},
	{
		name: "pointer required field fail",
		typ: reflect.TypeFor[struct {
			Field *int "json:\"field\" required:\"true\" nullable:\"true\""
		}](),
		input: map[string]any{},
		errs:  []string{"expected required property field to be present"},
	},
	{
		name: "nullable ref success",
		typ: reflect.TypeFor[struct {
			Field *RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": nil},
	},
	{
		name: "nullable ref map any success",
		typ: reflect.TypeFor[struct {
			Field *RefEnum "json:\"field\""
		}](),
		input: map[any]any{"field": nil},
	},
	{
		name: "nullable ref value success",
		typ: reflect.TypeFor[struct {
			Field *RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": "red"},
	},
	{
		name: "nullable ref value fail",
		typ: reflect.TypeFor[struct {
			Field *RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": "green"},
		errs:  []string{"expected value to be one of \"red, blue\""},
	},
	{
		name: "nullable ref tag success",
		typ: reflect.TypeFor[struct {
			Field RefEnum "json:\"field\" nullable:\"true\""
		}](),
		input: map[string]any{"field": nil},
	},
	{
		name: "non-nullable ref fail",
		typ: reflect.TypeFor[struct {
			Field *RefEnum "json:\"field\" nullable:\"false\""
		}](),
		input: map[string]any{"field": nil},
		errs:  []string{"expected string"},
	},
	{
		name: "nullable transformed ref success",
		typ: reflect.TypeFor[struct {
			Field *TransformedRefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": nil},
	},
	{
		name: "nullable transformed ref fail",
		typ: reflect.TypeFor[struct {
			Field *TransformedRefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": "green"},
		errs:  []string{"expected value to be one of \"red, blue\""},
	},
	{
		name: "nullable chained ref success",
		typ: reflect.TypeFor[struct {
			Field *ChainedRefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": nil},
	},
	{
		name: "nullable chained ref fail",
		typ: reflect.TypeFor[struct {
			Field *ChainedRefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": "green"},
		errs:  []string{"expected value to be one of \"red, blue\""},
	},
	{
		name: "nullable ref map values success",
		typ: reflect.TypeFor[struct {
			Field map[string]*RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": map[string]any{"a": nil, "b": "red"}},
	},
	{
		name: "nullable ref items success",
		typ: reflect.TypeFor[struct {
			Field []*RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": []any{nil, "red"}},
	},
	{
		name: "nullable ref items fail",
		typ: reflect.TypeFor[struct {
			Field []*RefEnum "json:\"field\""
		}](),
		input: map[string]any{"field": []any{nil, "green"}},
		errs:  []string{"expected value to be one of \"red, blue\""},
	},
	{
		name: "discriminator: input expected to be an object",
		s: &huma.Schema{
			Type: huma.TypeObject,
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
			},
			Discriminator: &huma.Discriminator{
				PropertyName: "inputType",
			},
		},
		input: "test",
		errs:  []string{validation.MsgExpectedObject},
	},
	{
		name: "discriminator: propertyName expected to be present in object",
		s: &huma.Schema{
			Type: huma.TypeObject,
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
			},
			Properties: map[string]*huma.Schema{
				"inputType": {Type: huma.TypeString},
			},
			Discriminator: &huma.Discriminator{
				PropertyName: "inputType",
			},
		},
		input: map[string]any{"undefined": ""},
		errs:  []string{validation.MsgExpectedPropertyNameInObject},
	},
	{
		name: "discriminator: propertyName expected to be present in any object",
		s: &huma.Schema{
			Type: huma.TypeObject,
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
			},
			Properties: map[string]*huma.Schema{
				"inputType": {Type: huma.TypeString},
			},
			Discriminator: &huma.Discriminator{
				PropertyName: "inputType",
			},
		},
		input: map[any]any{"undefined": ""},
		errs:  []string{validation.MsgExpectedPropertyNameInObject},
	},
	{
		name: "discriminator: propertyName expected to be string",
		s: &huma.Schema{
			Type: huma.TypeObject,
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
			},
			Properties: map[string]*huma.Schema{
				"inputType": {Type: huma.TypeString},
			},
			Discriminator: &huma.Discriminator{
				PropertyName: "inputType",
			},
		},
		input: map[string]any{"inputType": 1},
		errs:  []string{validation.MsgExpectedString, validation.MsgExpectedMatchExactlyOneSchema},
	},
	{
		name: "discriminator: propertyName not explicitly mapped",
		s: &huma.Schema{
			Type: huma.TypeObject,
			OneOf: []*huma.Schema{
				{Type: huma.TypeString},
			},
			Properties: map[string]*huma.Schema{
				"inputType": {Type: huma.TypeString},
			},
			Discriminator: &huma.Discriminator{
				PropertyName: "inputType",
			},
		},
		input: map[string]any{"inputType": "test"},
		errs:  []string{validation.MsgExpectedMatchExactlyOneSchema},
	},
}

func TestValidate(t *testing.T) {
	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}

	for _, test := range validateTests {
		t.Run(test.name, func(t *testing.T) {
			if test.before != nil {
				test.before()
			}
			if test.cleanup != nil {
				defer test.cleanup()
			}

			registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)

			var s *huma.Schema
			if test.panic != "" {
				assert.Panics(t, func() {
					registry.Schema(test.typ, true, "TestInput")
				})
				return
			}

			if test.s != nil {
				s = test.s
				s.PrecomputeMessages()
			} else {
				s = registry.Schema(test.typ, true, "TestInput")
			}

			pb.Reset()
			res.Reset()

			huma.Validate(registry, s, pb, test.mode, test.input, res)

			assert.Len(t, res.Errors, len(test.errs))
			if len(test.errs) > 0 {
				errs := mapTo(res.Errors, func(e error) string {
					return e.(*huma.ErrorDetail).Message
				})
				schemaJSON, _ := json.MarshalIndent(registry.Map(), "", "  ")
				for _, err := range test.errs {
					assert.Contains(t, errs, err, string(schemaJSON))
				}
			} else {
				assert.Empty(t, res.Errors)
			}
		})
	}
}

func TestValidateCustomFormatter(t *testing.T) {
	originalFormatter := huma.ErrorFormatter
	defer func() {
		huma.ErrorFormatter = originalFormatter
	}()

	huma.ErrorFormatter = func(format string, a ...any) string {
		return fmt.Sprintf("custom: %v", a)
	}

	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	s := registry.Schema(reflect.TypeFor[struct {
		Value string "json:\"value\" format:\"email\""
	}](), true, "TestInput")
	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}

	huma.Validate(registry, s, pb, huma.ModeReadFromServer, map[string]any{"value": "alice"}, res)
	assert.Len(t, res.Errors, 1)
	assert.Equal(t, "custom: [mail: missing '@' or angle-addr] (value: alice)", res.Errors[0].Error())
}

type TransformDeleteField struct {
	Field1 string `json:"field1"`
	Field2 string `json:"field2"`
}

var _ huma.SchemaTransformer = (*TransformDeleteField)(nil)

func (t *TransformDeleteField) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	delete(s.Properties, "field2")
	return s
}

func TestValidateSchemaTransformerDeleteField(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	s := registry.Schema(reflect.TypeFor[*TransformDeleteField](), true, "TestInput")
	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}

	huma.Validate(registry, s, pb, huma.ModeReadFromServer, map[string]any{"field1": "value1"}, res)
	// We should have no errors and no panics.
	assert.Empty(t, res.Errors)
	assert.NotContains(t, s.Properties, "field2")
}

func ExampleModelValidator() {
	// Define a type you want to validate.
	type Model struct {
		Name string `json:"name" maxLength:"5"`
		Age  int    `json:"age" minimum:"25"`
	}

	typ := reflect.TypeFor[Model]()

	// Unmarshal some JSON into an `any` for validation. This input should not
	// validate against the schema for the struct above.
	var val any
	json.Unmarshal([]byte(`{"name": "abcdefg", "age": 1}`), &val)

	// Validate the unmarshaled data against the type and print errors.
	validator := huma.NewModelValidator()
	errs := validator.Validate(typ, val)
	fmt.Println(errs)

	// Try again with valid data!
	json.Unmarshal([]byte(`{"name": "foo", "age": 25}`), &val)
	errs = validator.Validate(typ, val)
	fmt.Println(errs)

	// Output: [expected number >= 25 (age: 1) expected length <= 5 (name: abcdefg)]
	// []
}

var (
	BenchValidatePB  *huma.PathBuffer
	BenchValidateRes *huma.ValidateResult
)

func BenchmarkValidate(b *testing.B) {
	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}
	BenchValidatePB = pb
	BenchValidateRes = res

	for _, test := range validateTests {
		if test.panic != "" || len(test.errs) > 0 || test.typ == nil {
			continue
		}

		b.Run(strings.TrimSuffix(test.name, " success"), func(b *testing.B) {
			registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
			s := registry.Schema(test.typ, false, "TestInput")

			input := test.input
			if s.Type == huma.TypeObject && s.Properties["value"] != nil {
				switch i := input.(type) {
				case map[string]any:
					for k := range i {
						if strings.EqualFold(k, "value") {
							input = i[k]
						}
					}
					s = s.Properties["value"]
				case map[any]any:
					for k := range i {
						if strings.EqualFold(fmt.Sprintf("%v", k), "value") {
							input = i[k]
						}
					}
					s = s.Properties["value"]
				}
			}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				pb.Reset()
				res.Reset()
				huma.Validate(registry, s, pb, test.mode, input, res)
			}
		})
	}
}

type Cat struct {
	Name string `json:"name" minLength:"2" maxLength:"10"`
	Kind string `json:"kind" enum:"cat"`
}

type Dog struct {
	Color string `json:"color" enum:"black,white,brown"`
	Kind  string `json:"kind" enum:"dog"`
}

func TestValidateAnyOfRefOrNull(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	catSchema := registry.Schema(reflect.TypeFor[Cat](), true, "Cat")

	s := &huma.Schema{
		AnyOf: []*huma.Schema{
			{Ref: catSchema.Ref},
			{Type: huma.TypeNull},
		},
	}
	s.PrecomputeMessages()

	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}

	huma.Validate(registry, s, pb, huma.ModeWriteToServer, nil, res)
	assert.Empty(t, res.Errors)

	res.Reset()
	huma.Validate(registry, s, pb, huma.ModeWriteToServer, map[string]any{"kind": "cat", "name": "felix"}, res)
	assert.Empty(t, res.Errors)

	res.Reset()
	huma.Validate(registry, s, pb, huma.ModeWriteToServer, map[string]any{"kind": "cat", "name": "c"}, res)
	require.Len(t, res.Errors, 1)
	assert.Contains(t, res.Errors[0].Error(), "expected value to match at least one schema but matched none")
}

func Test_validateWithDiscriminator(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	catSchema := registry.Schema(reflect.TypeFor[Cat](), true, "Cat")
	dogSchema := registry.Schema(reflect.TypeFor[Dog](), true, "Dog")

	s := &huma.Schema{
		Type:        huma.TypeObject,
		Description: "Animal",
		OneOf: []*huma.Schema{
			{Ref: catSchema.Ref},
			{Ref: dogSchema.Ref},
		},
		Discriminator: &huma.Discriminator{
			PropertyName: "kind",
			Mapping: map[string]string{
				"cat": catSchema.Ref,
				"dog": dogSchema.Ref,
			},
		},
	}

	pb := huma.NewPathBuffer([]byte(""), 0)
	res := &huma.ValidateResult{}

	tests := []struct {
		name     string
		input    any
		wantErrs []string
	}{
		{
			name: "cat - minLength case",
			input: map[string]any{
				"kind": "cat",
				"name": "c",
			},
			wantErrs: []string{"expected length >= 2"},
		},
		{
			name: "cat - maxLength case",
			input: map[string]any{
				"kind": "cat",
				"name": "aaaaaaaaaaa",
			},
			wantErrs: []string{"expected length <= 10"},
		},
		{
			name: "cat - invalid schema",
			input: map[string]any{
				"kind": "dog",
				"name": "cat",
			},
			wantErrs: []string{
				"expected required property color to be present",
				"unexpected property",
			},
		},
		{
			name: "cat - any invalid schema",
			input: map[any]any{
				"kind": "dog",
				"name": "cat",
			},
			wantErrs: []string{
				"expected required property color to be present",
				"unexpected property",
			},
		},
		{
			name: "cat - ok",
			input: map[string]any{
				"kind": "cat",
				"name": "meow",
			},
		},
		{
			name: "cat - any ok",
			input: map[any]any{
				"kind": "cat",
				"name": "meow",
			},
		},
		{
			name: "dog - wrong color",
			input: map[string]any{
				"kind":  "dog",
				"color": "red",
			},
			wantErrs: []string{"expected value to be one of \"black, white, brown\""},
		},
		{
			name: "unknown kind",
			input: map[string]any{
				"kind": "unknown",
				"foo":  "bar",
			},
			wantErrs: []string{validation.MsgExpectedMatchExactlyOneSchema},
		},
		{
			name: "non-string kind",
			input: map[string]any{
				"kind": 5,
				"name": "meow",
			},
			wantErrs: []string{validation.MsgExpectedMatchExactlyOneSchema},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pb.Reset()
			res.Reset()
			huma.Validate(registry, s, pb, huma.ModeWriteToServer, tc.input, res)
			require.Len(t, res.Errors, len(tc.wantErrs))
			for i, wantErr := range tc.wantErrs {
				assert.Contains(t, res.Errors[i].Error(), wantErr)
			}
		})
	}
}

func TestPathBuffer_WithIndex_ReturnsExpectedString(t *testing.T) {
	pb := huma.NewPathBuffer([]byte(""), 0)
	pb.Push("prefix")

	assert.Equal(t, "prefix[1]", pb.WithIndex(1))
}

func TestPathBuffer_PopKeyWithSeparators(t *testing.T) {
	pb := huma.NewPathBuffer([]byte{}, 0)
	pb.Push("tags")
	pb.Push("a.b")
	pb.Pop()
	assert.Equal(t, "tags", pb.String())
	pb.Push("a[0]")
	pb.Pop()
	assert.Equal(t, "tags", pb.String())
	pb.Pop()
	assert.Empty(t, pb.String())
}

func TestPathBuffer_PopIntoPrefix(t *testing.T) {
	pb := huma.NewPathBuffer([]byte("a.b"), 3)
	pb.Pop()
	assert.Equal(t, "a", pb.String())
}

func TestValidateDiscriminatorMissingPropertyLocation(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	catSchema := registry.Schema(reflect.TypeFor[Cat](), true, "Cat")
	dogSchema := registry.Schema(reflect.TypeFor[Dog](), true, "Dog")
	s := &huma.Schema{
		Type: huma.TypeArray,
		Items: &huma.Schema{
			Type:  huma.TypeObject,
			OneOf: []*huma.Schema{{Ref: catSchema.Ref}, {Ref: dogSchema.Ref}},
			Discriminator: &huma.Discriminator{
				PropertyName: "kind",
				Mapping:      map[string]string{"cat": catSchema.Ref, "dog": dogSchema.Ref},
			},
		},
	}

	pb := huma.NewPathBuffer([]byte{}, 0)
	pb.Push("body")
	res := &huma.ValidateResult{}
	huma.Validate(registry, s, pb, huma.ModeWriteToServer, []any{map[string]any{}, map[string]any{}}, res)

	require.Len(t, res.Errors, 2)
	assert.Equal(t, "body[0].kind", res.Errors[0].(*huma.ErrorDetail).Location)
	assert.Equal(t, "body[1].kind", res.Errors[1].(*huma.ErrorDetail).Location)
	assert.Equal(t, "body", pb.String())
}

func TestValidateMapKeyWithSeparatorsLocation(t *testing.T) {
	type Body struct {
		Tags   map[string]int `json:"tags"`
		Zcount int            `json:"zcount"`
	}

	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	s := huma.SchemaFromType(registry, reflect.TypeFor[Body]())

	for _, key := range []string{"plain", "a.b", "a[0]"} {
		t.Run(key, func(t *testing.T) {
			pb := huma.NewPathBuffer([]byte{}, 0)
			res := &huma.ValidateResult{}
			huma.Validate(registry, s, pb, huma.ModeWriteToServer, map[string]any{
				"tags":   map[string]any{key: "not-an-int"},
				"zcount": "not-an-int",
			}, res)

			require.Len(t, res.Errors, 2)
			assert.Contains(t, res.Errors[0].Error(), "(tags."+key+": not-an-int)")
			assert.Contains(t, res.Errors[1].Error(), "(zcount: not-an-int)")
			assert.Empty(t, pb.String())
		})
	}
}

func TestValidateUnresolvedSchemaRefNoPanic(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	pb := huma.NewPathBuffer([]byte{}, 0)
	res := &huma.ValidateResult{}

	assertUnresolved := func(t *testing.T, fn func()) {
		t.Helper()
		res.Reset()
		require.NotPanics(t, fn)
		require.NotEmpty(t, res.Errors)
		require.Contains(t, res.Errors[0].Error(), "expected schema $ref to resolve")
	}

	t.Run("top-level ref", func(t *testing.T) {
		assertUnresolved(t, func() {
			huma.Validate(registry, &huma.Schema{Ref: "#/components/schemas/Missing"}, pb, huma.ModeWriteToServer, map[string]any{"x": 1}, res)
		})
	})

	t.Run("nil schema", func(t *testing.T) {
		assertUnresolved(t, func() {
			huma.Validate(registry, nil, pb, huma.ModeWriteToServer, map[string]any{"x": 1}, res)
		})
	})

	t.Run("discriminator mapping ref", func(t *testing.T) {
		schema := &huma.Schema{
			OneOf: []*huma.Schema{{Type: huma.TypeObject}},
			Discriminator: &huma.Discriminator{
				PropertyName: "kind",
				Mapping:      map[string]string{"cat": "#/components/schemas/MissingCat"},
			},
		}
		assertUnresolved(t, func() {
			huma.Validate(registry, schema, pb, huma.ModeWriteToServer, map[string]any{"kind": "cat"}, res)
		})
	})

	t.Run("property ref map[string]any", func(t *testing.T) {
		schema := &huma.Schema{
			Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{
				"nested": {Ref: "#/components/schemas/AlsoMissing"},
			},
		}
		schema.PrecomputeMessages()
		assertUnresolved(t, func() {
			huma.Validate(registry, schema, pb, huma.ModeWriteToServer, map[string]any{"nested": "v"}, res)
		})
	})

	t.Run("property ref map[any]any", func(t *testing.T) {
		schema := &huma.Schema{
			Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{
				"nested": {Ref: "#/components/schemas/StillMissing"},
			},
		}
		schema.PrecomputeMessages()
		assertUnresolved(t, func() {
			huma.Validate(registry, schema, pb, huma.ModeWriteToServer, map[any]any{"nested": "v"}, res)
		})
	})
}
