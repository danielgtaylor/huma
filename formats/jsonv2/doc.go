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
//   - In a request body, an UnmarshalJSON method must match names as
//     encoding/json/v2 does. A method that calls encoding/json is safe only
//     if its type has no case:ignore fields and does not allow additional
//     properties.
//   - Use the case:ignore json tag option only in request bodies whose schema
//     Huma generates from the Go type, not in a custom schema.
//
// The package needs Go 1.27 or later, with the jsonv2 experiment, which is the
// Go 1.27 default. With other toolchains, or with GOEXPERIMENT=nojsonv2, the
// import does nothing and Huma continues to use encoding/json.
//
// For the changes that clients see, and for the struct types that the v2
// encoder rejects, refer to https://huma.rocks/features/response-serialization/.
package jsonv2
