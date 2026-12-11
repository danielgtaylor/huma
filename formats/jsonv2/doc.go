// Package jsonv2 makes Huma use encoding/json/v2 for JSON request and
// response bodies. Import it for its side effect:
//
//	import _ "github.com/danielgtaylor/huma/v2/formats/jsonv2"
//
// The import replaces [huma.DefaultJSONFormat] and the JSON entries of
// [huma.DefaultFormats]. It also sets [huma.ValidateStrictCasing] to true,
// because the v2 decoder matches names case-sensitively. These settings apply
// to all APIs in the process. Obey these rules, or a request can skip
// validation:
//   - Create APIs after package initialization, for example in main or in a
//     test function. If a package creates an API in a package-level variable,
//     import this package in that package too.
//   - Do not use a JSON format that matches names case-insensitively (for
//     example one that uses encoding/json) together with this import.
//   - Do not set [huma.ValidateStrictCasing] back to false.
//
// The package needs Go 1.27 or later, with the jsonv2 experiment, which is the
// Go 1.27 default. With other toolchains, or with GOEXPERIMENT=nojsonv2, the
// import does nothing and Huma continues to use encoding/json. To make sure
// that the import has an effect, check [huma.ValidateStrictCasing].
//
// Compared to encoding/json, the v2 format:
//   - matches field names case-sensitively,
//   - rejects duplicate names and invalid UTF-8 in requests,
//   - parses time.Time values strictly as RFC 3339,
//   - writes nil slices and maps as [] and {}, a nil []byte as "", and a
//     [N]byte array as a base64 string,
//   - omits omitempty fields only when they encode as null, "", {} or [],
//   - returns different error messages,
//   - returns an error for some struct types that encoding/json accepts:
//     invalid json tags (for example a space before an option, or the string
//     option on a bool or string field), unexported fields with a json tag,
//     embedded non-struct fields without a JSON name, and two fields with the
//     same JSON name. The error occurs for each request, not at startup, so
//     test all operations after you add the import.
//
// Map keys stay sorted, time.Duration stays a number of nanoseconds, and
// invalid UTF-8 in responses becomes U+FFFD, as with encoding/json. The
// OpenAPI document, SSE, and the other helper packages continue to use
// encoding/json.
package jsonv2
