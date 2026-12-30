package huma_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlankConfig(t *testing.T) {
	adapter := humatest.NewAdapter()

	assert.NotPanics(t, func() {
		huma.NewAPI(huma.Config{}, adapter)
	})
}

// ExampleAdapter_handle demonstrates how to use the adapter directly
// instead of using the `huma.Register` convenience function to add a new
// operation and handler to the API.
//
// Note that you are responsible for defining all of the operation details,
// including the parameter and response definitions & schemas.
func ExampleAdapter_handle() {
	// Create an adapter for your chosen router.
	adapter := NewExampleAdapter()

	// Register an operation with a custom handler.
	adapter.Handle(&huma.Operation{
		OperationID: "example-operation",
		Method:      "GET",
		Path:        "/example/{name}",
		Summary:     "Example operation",
		Parameters: []*huma.Param{
			{
				Name:        "name",
				In:          "path",
				Description: "Name to return",
				Required:    true,
				Schema: &huma.Schema{
					Type: "string",
				},
			},
		},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "OK",
				Content: map[string]*huma.MediaType{
					"text/plain": {
						Schema: &huma.Schema{
							Type: "string",
						},
					},
				},
			},
		},
	}, func(ctx huma.Context) {
		// Get the `name` path parameter.
		name := ctx.Param("name")

		// Set the response content type, status code, and body.
		ctx.SetHeader("Content-Type", "text/plain; charset=utf-8")
		ctx.SetStatus(http.StatusOK)
		ctx.BodyWriter().Write([]byte("Hello, " + name))
	})
}

func TestContextValue(t *testing.T) {
	_, api := humatest.New(t)

	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		orig := ctx
		// Make an updated context available to the handler.
		ctx = huma.WithValue(ctx, "foo", "bar")
		next(ctx)
		assert.Equal(t, http.StatusNoContent, ctx.Status())
		// The status the handler set must also be visible from the pre-fork
		// context, since logging / telemetry middleware hold on to that one and
		// can't know whether anything downstream forked again.
		assert.Equal(t, http.StatusNoContent, orig.Status())
	})

	// Register a simple hello world operation in the API.
	huma.Get(api, "/test", func(ctx context.Context, input *struct{}) (*struct{}, error) {
		assert.Equal(t, "bar", ctx.Value("foo"))
		return nil, nil
	})

	resp := api.Get("/test")
	assert.Equal(t, http.StatusNoContent, resp.Code)
}

func TestResponseContentTypeWithExtensions(t *testing.T) {
	_, api := humatest.New(t)

	type output struct {
		ContentType string `header:"Content-Type"`
		Body        struct {
			Foo string `json:"foo"`
		}
	}

	huma.Get(api, "/charset", func(ctx context.Context, input *struct{}) (*output, error) {
		return &output{
			ContentType: "application/json; charset=utf-8",
			Body: struct {
				Foo string `json:"foo"`
			}{Foo: "bar"},
		}, nil
	})

	huma.Get(api, "/suffix", func(ctx context.Context, input *struct{}) (*output, error) {
		return &output{
			ContentType: "application/problem+json",
			Body: struct {
				Foo string `json:"foo"`
			}{Foo: "bar"},
		}, nil
	})

	huma.Get(api, "/both", func(ctx context.Context, input *struct{}) (*output, error) {
		return &output{
			ContentType: "application/problem+json; charset=utf-8",
			Body: struct {
				Foo string `json:"foo"`
			}{Foo: "bar"},
		}, nil
	})

	assert.NotPanics(t, func() {
		resp := api.Get("/charset")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "application/json; charset=utf-8", resp.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"foo": "bar"}`, resp.Body.String())
	})

	assert.NotPanics(t, func() {
		resp := api.Get("/suffix")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "application/problem+json", resp.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"foo": "bar"}`, resp.Body.String())
	})

	assert.NotPanics(t, func() {
		resp := api.Get("/both")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "application/problem+json; charset=utf-8", resp.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"foo": "bar"}`, resp.Body.String())
	})

	t.Run("UnmarshalSuffix", func(t *testing.T) {
		type input struct {
			Foo string `json:"foo"`
		}
		var v input
		err := api.Unmarshal("application/problem+json; charset=utf-8", []byte(`{"foo": "bar"}`), &v)
		require.NoError(t, err)
		assert.Equal(t, "bar", v.Foo)
	})

	tRunUnmarshalError := func(name, ct string) {
		t.Run(name, func(t *testing.T) {
			var v struct{}
			err := api.Unmarshal(ct, []byte(`{}`), &v)
			require.Error(t, err)
		})
	}

	tRunUnmarshalError("UnmarshalErrorMalformed", "application/json; charset=utf-8+wrong")

	huma.Get(api, "/malformed", func(ctx context.Context, input *struct{}) (*output, error) {
		return &output{
			ContentType: "application/json; charset=utf-8+wrong",
			Body: struct {
				Foo string `json:"foo"`
			}{Foo: "bar"},
		}, nil
	})

	t.Run("PanicOnMalformed", func(t *testing.T) {
		assert.Panics(t, func() {
			api.Get("/malformed")
		})
	})
}

func TestDocsRenderers(t *testing.T) {
	t.Run("DefaultRenderer", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
			},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "text/html", resp.Header().Get("Content-Type"))
		assert.Contains(t, resp.Body.String(), "@stoplight/elements")
	})

	t.Run("ScalarRenderer", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
			},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererScalar,
			OpenAPIPath:  "/openapi",
			Formats:      huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), "@scalar/api-reference")
	})

	t.Run("ScalarRendererConfig", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
			},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererScalar,
			DocsRendererConfig: map[string]any{
				"theme":      "mars",
				"hideModels": true,
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), `data-configuration="`)
		assert.Contains(t, resp.Body.String(), `&#34;theme&#34;:&#34;mars&#34;`)
		assert.Contains(t, resp.Body.String(), `&#34;hideModels&#34;:true`)
	})

	t.Run("ScalarRendererConfigInvalid", func(t *testing.T) {
		assert.Panics(t, func() {
			humatest.New(t, huma.Config{
				OpenAPI: &huma.OpenAPI{
					Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
				},
				DocsPath:           "/docs",
				DocsRenderer:       huma.DocsRendererScalar,
				DocsRendererConfig: make(chan int),
				OpenAPIPath:        "/openapi",
				Formats:            huma.DefaultFormats,
			})
		})
	})

	t.Run("SwaggerUIRenderer", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
			},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererSwaggerUI,
			OpenAPIPath:  "/openapi",
			Formats:      huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), "swagger-ui-dist")
	})

	t.Run("SwaggerUIRendererConfig", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
			},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererSwaggerUI,
			DocsRendererConfig: map[string]any{
				"defaultModelsExpandDepth": -1,
				"tryItOutEnabled":          true,
				"persistAuthorization":     true,
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), `data-config="`)
		assert.Contains(t, resp.Body.String(), `&#34;defaultModelsExpandDepth&#34;:-1`)
		assert.Contains(t, resp.Body.String(), `&#34;tryItOutEnabled&#34;:true`)
		assert.Contains(t, resp.Body.String(), `&#34;persistAuthorization&#34;:true`)
	})

	t.Run("SwaggerUIRendererConfigInvalid", func(t *testing.T) {
		assert.Panics(t, func() {
			humatest.New(t, huma.Config{
				OpenAPI: &huma.OpenAPI{
					Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
				},
				DocsPath:           "/docs",
				DocsRenderer:       huma.DocsRendererSwaggerUI,
				DocsRendererConfig: make(chan int),
				OpenAPIPath:        "/openapi",
				Formats:            huma.DefaultFormats,
			})
		})
	})

	t.Run("APIPrefix", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
				Servers: []*huma.Server{
					{URL: "https://example.com/api/v1"},
				},
			},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		// Elements uses apiDescriptionUrl=".../api/v1/openapi.yaml"
		assert.Contains(t, resp.Body.String(), `apiDescriptionUrl="/api/v1/openapi.yaml"`)
	})

	t.Run("APIPrefixWithServerVars", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
				Servers: []*huma.Server{
					{
						URL: "http://localhost:{port}/api/{version}",
						Variables: map[string]*huma.ServerVariable{
							"port": {
								Default: "8080",
							},
							"version": {
								Enum: []string{"v1", "v2"},
							},
						},
					},
				},
			},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		// Elements uses apiDescriptionUrl=".../api/v1/openapi.yaml"
		assert.Contains(t, resp.Body.String(), `apiDescriptionUrl="/api/v1/openapi.yaml"`)
	})

	t.Run("APIPrefixRelative", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Info: &huma.Info{Title: "Test API", Version: "1.0.0"},
				Servers: []*huma.Server{
					{URL: "/api/v1"},
				},
			},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), `apiDescriptionUrl="/api/v1/openapi.yaml"`)
	})

	t.Run("APIPrefixEmptyURL", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				Servers: []*huma.Server{
					{URL: ""},
					{URL: "/api/v1"},
				},
			},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), `apiDescriptionUrl="/api/v1/openapi.yaml"`)
	})

	t.Run("APIPrefixInvalidURL", func(t *testing.T) {
		assert.PanicsWithValue(t, "invalid server URL:  :invalid ( :invalid): parse \" :invalid\": first path segment in URL cannot contain colon", func() {
			humatest.New(t, huma.Config{
				OpenAPI: &huma.OpenAPI{
					Servers: []*huma.Server{
						{URL: " :invalid"},
						{URL: "/api/v2"},
					},
				},
				DocsPath:    "/docs",
				OpenAPIPath: "/openapi",
				Formats:     huma.DefaultFormats,
			})
		})
	})

	t.Run("ScalarNoTitle", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI: &huma.OpenAPI{
				// No Info or Title
			},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererScalar,
			OpenAPIPath:  "/openapi",
			Formats:      huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), "<title>Scalar in HTML</title>")
	})
	t.Run("ElementsNoTitle", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI:     &huma.OpenAPI{},
			DocsPath:    "/docs",
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), "<title>Elements in HTML</title>")
	})

	t.Run("SwaggerUINoTitle", func(t *testing.T) {
		_, api := humatest.New(t, huma.Config{
			OpenAPI:      &huma.OpenAPI{},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererSwaggerUI,
			OpenAPIPath:  "/openapi",
			Formats:      huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Contains(t, resp.Body.String(), "<title>SwaggerUI in HTML</title>")
	})
	t.Run("UnknownRenderer", func(t *testing.T) {
		assert.Panics(t, func() {
			humatest.New(t, huma.Config{
				OpenAPI:      &huma.OpenAPI{},
				DocsPath:     "/docs",
				DocsRenderer: "unknown",
				OpenAPIPath:  "/openapi",
				Formats:      huma.DefaultFormats,
			})
		})
	})

	t.Run("ScalarCustomAssetsWithIntegrity", func(t *testing.T) {
		const (
			scriptURL = "https://cdn.example.com/scalar/1.80.0/standalone.js"
			scriptSRI = "sha384-abc123+/= sha512-def456=="
		)
		_, api := humatest.New(t, huma.Config{
			OpenAPI:      &huma.OpenAPI{Info: &huma.Info{Title: "Test API", Version: "1.0.0"}},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererScalar,
			DocsAssets: huma.DocsAssets{
				Script: huma.DocsAsset{
					URL:       scriptURL,
					Integrity: scriptSRI,
				},
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		body := resp.Body.String()
		csp := resp.Header().Get("Content-Security-Policy")
		assert.Contains(t, body, `<script src="`+scriptURL+`" crossorigin integrity="`+scriptSRI+`"></script>`)
		assert.NotContains(t, body, "@scalar/api-reference")
		assert.Contains(t, csp, "script-src "+scriptURL)
		assert.NotContains(t, csp, "unpkg.com")
	})

	t.Run("ScalarCustomAssetsWithoutIntegrity", func(t *testing.T) {
		const scriptURL = "https://cdn.example.com/scalar/standalone.js?v=2&min=1"
		_, api := humatest.New(t, huma.Config{
			OpenAPI:      &huma.OpenAPI{Info: &huma.Info{Title: "Test API", Version: "1.0.0"}},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererScalar,
			DocsAssets: huma.DocsAssets{
				Script: huma.DocsAsset{URL: scriptURL},
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		body := resp.Body.String()
		csp := resp.Header().Get("Content-Security-Policy")
		assert.Contains(t, body, `<script src="https://cdn.example.com/scalar/standalone.js?v=2&amp;min=1"></script>`)
		assert.NotContains(t, body, "integrity=")
		assert.Contains(t, csp, "script-src https://cdn.example.com/scalar/standalone.js;")
	})

	t.Run("StoplightCustomAssets", func(t *testing.T) {
		const (
			scriptURL = "https://cdn.example.com/elements/web-components.min.js"
			scriptSRI = "sha384-abc123"
			stylePath = "/static/elements/styles.min.css"
		)
		_, api := humatest.New(t, huma.Config{
			OpenAPI:      &huma.OpenAPI{Info: &huma.Info{Title: "Test API", Version: "1.0.0"}},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererStoplightElements,
			DocsAssets: huma.DocsAssets{
				Script: huma.DocsAsset{URL: scriptURL, Integrity: scriptSRI},
				Style:  huma.DocsAsset{URL: stylePath},
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		body := resp.Body.String()
		csp := resp.Header().Get("Content-Security-Policy")
		assert.Contains(t, body, `<link rel="stylesheet" href="`+stylePath+`">`)
		assert.Contains(t, body, `<script src="`+scriptURL+`" crossorigin integrity="`+scriptSRI+`"></script>`)
		assert.Contains(t, csp, "script-src "+scriptURL)
		assert.Contains(t, csp, "style-src 'unsafe-inline' 'self'")
	})

	t.Run("SwaggerUICustomAndPartialAssets", func(t *testing.T) {
		const scriptPath = "/assets/swagger-ui-bundle.js"
		_, api := humatest.New(t, huma.Config{
			OpenAPI:      &huma.OpenAPI{Info: &huma.Info{Title: "Test API", Version: "1.0.0"}},
			DocsPath:     "/docs",
			DocsRenderer: huma.DocsRendererSwaggerUI,
			DocsAssets: huma.DocsAssets{
				Script: huma.DocsAsset{URL: scriptPath},
			},
			OpenAPIPath: "/openapi",
			Formats:     huma.DefaultFormats,
		})

		resp := api.Get("/docs")
		assert.Equal(t, http.StatusOK, resp.Code)
		body := resp.Body.String()
		csp := resp.Header().Get("Content-Security-Policy")
		assert.Contains(t, body, `<script src="`+scriptPath+`"></script>`)
		assert.Contains(t, body, "https://unpkg.com/swagger-ui-dist@5.34.0/swagger-ui.css")
		assert.Contains(t, csp, "script-src 'self' 'sha256-gRya58TMnKTH/Tne/zBInjBwFUxL66aMDYvPuAX0lNY='")
		assert.Contains(t, csp, "style-src https://unpkg.com/swagger-ui-dist@5.34.0/swagger-ui.css")
	})

	t.Run("InvalidDocsAssets", func(t *testing.T) {
		cases := []struct {
			name   string
			assets huma.DocsAssets
		}{
			{
				name: "IntegrityWithoutURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{Integrity: "sha384-abc123"},
				},
			},
			{
				name: "HTTPNotAllowed",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "http://cdn.example.com/scalar.js"},
				},
			},
			{
				name: "JavascriptScheme",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "javascript:alert(1)"},
				},
			},
			{
				name: "ProtocolRelativeURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "//cdn.example.com/scalar.js"},
				},
			},
			{
				name: "RelativePathWithoutLeadingSlash",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "assets/scalar.js"},
				},
			},
			{
				name: "CSPDirectiveInjection",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "https://cdn.example.com/a.js; script-src 'unsafe-inline'"},
				},
			},
			{
				name: "CommaInURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "https://cdn.example.com/a,b.js"},
				},
			},
			{
				name: "CredentialsInURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "https://user:pass@cdn.example.com/a.js"},
				},
			},
			{
				name: "HTMLQuoteInURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: `https://cdn.example.com/a"b.js`},
				},
			},
			{
				name: "NonASCIIInURL",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{URL: "https://cdn.example.com/ä.js"},
				},
			},
			{
				name: "InvalidIntegrityAlgorithm",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{
						URL:       "https://cdn.example.com/a.js",
						Integrity: "md5-abc123",
					},
				},
			},
			{
				name: "InvalidIntegrityInjection",
				assets: huma.DocsAssets{
					Script: huma.DocsAsset{
						URL:       "https://cdn.example.com/a.js",
						Integrity: `sha384-abc" onclick="alert(1)`,
					},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Panics(t, func() {
					humatest.New(t, huma.Config{
						OpenAPI:      &huma.OpenAPI{},
						DocsPath:     "/docs",
						DocsRenderer: huma.DocsRendererScalar,
						DocsAssets:   tc.assets,
						OpenAPIPath:  "/openapi",
						Formats:      huma.DefaultFormats,
					})
				})
			})
		}
	})
}
