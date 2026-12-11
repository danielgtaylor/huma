//go:build go1.27 && goexperiment.jsonv2

package jsonv2

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
)

type benchItem struct {
	ID     string  `json:"id"`
	Name   string  `json:"name" minLength:"1" maxLength:"50"`
	Count  int     `json:"count" minimum:"0" maximum:"1000"`
	Price  float64 `json:"price" minimum:"0"`
	Active bool    `json:"active"`
}

type benchNested struct {
	Name    string            `json:"name" minLength:"1"`
	Created time.Time         `json:"created"`
	Tags    []string          `json:"tags" maxItems:"10"`
	Owner   benchItem         `json:"owner"`
	Items   []benchItem       `json:"items" maxItems:"10"`
	Labels  map[string]string `json:"labels"`
}

func benchAPI(b *testing.B, f huma.Format) humatest.TestAPI {
	config := huma.DefaultConfig("Bench", "1.0.0")
	config.Formats = map[string]huma.Format{"application/json": f, "json": f}
	_, api := humatest.New(b, config)

	item := benchItem{ID: "abc", Name: "Widget", Count: 42, Price: 9.99, Active: true}
	list := make([]benchItem, 100)
	for i := range list {
		list[i] = item
	}
	huma.Get(api, "/items/{id}", func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body benchItem }, error) {
		return &struct{ Body benchItem }{item}, nil
	})
	huma.Get(api, "/items", func(ctx context.Context, in *struct{}) (*struct{ Body []benchItem }, error) {
		return &struct{ Body []benchItem }{list}, nil
	})
	huma.Post(api, "/items", func(ctx context.Context, in *struct{ Body benchItem }) (*struct{ Body benchItem }, error) {
		return &struct{ Body benchItem }{in.Body}, nil
	})
	huma.Post(api, "/nested", func(ctx context.Context, in *struct{ Body benchNested }) (*struct{ Body benchNested }, error) {
		return &struct{ Body benchNested }{in.Body}, nil
	})
	return api
}

// BenchmarkAPI compares encoding/json (json=v1) with this package (json=v2)
// on simple API calls. To compare, run the test binary several times and
// give the result to benchstat:
//
//	go test -c -o jsonv2.test ./formats/jsonv2
//	for i in $(seq 20); do ./jsonv2.test -test.run '^$' -test.bench BenchmarkAPI -test.benchmem -test.count 1 >> bench.txt; done
//	benchstat -col /json bench.txt
func BenchmarkAPI(b *testing.B) {
	small := `{"id":"abc","name":"Widget","count":42,"price":9.99,"active":true}`
	cases := []struct {
		name, method, path, body string
		status                   int
	}{
		{"GetSmall", http.MethodGet, "/items/abc", "", http.StatusOK},
		{"GetList100", http.MethodGet, "/items", "", http.StatusOK},
		{"PostSmall", http.MethodPost, "/items", small, http.StatusOK},
		{"PostNested", http.MethodPost, "/nested", `{"name":"n","created":"2024-01-02T03:04:05Z","tags":["a","b"],"owner":` + small + `,"items":[` + small + `,` + small + `],"labels":{"k":"v"}}`, http.StatusOK},
		{"PostInvalid", http.MethodPost, "/items", `{"id":"abc","name":"","count":5000,"price":9.99,"active":true}`, http.StatusUnprocessableEntity},
	}
	variants := []struct {
		name         string
		api          humatest.TestAPI
		strictCasing bool
	}{
		{"v1", benchAPI(b, legacyFormat), false},
		{"v2", benchAPI(b, format), true},
	}
	for _, c := range cases {
		for _, v := range variants {
			b.Run(c.name+"/json="+v.name, func(b *testing.B) {
				defer func(old bool) { huma.ValidateStrictCasing = old }(huma.ValidateStrictCasing)
				huma.ValidateStrictCasing = v.strictCasing
				b.ReportAllocs()
				for b.Loop() {
					r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
					r.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					v.api.Adapter().ServeHTTP(w, r)
					if w.Code != c.status {
						b.Fatalf("expected %d, got %d: %s", c.status, w.Code, w.Body.String())
					}
				}
			})
		}
	}
}
