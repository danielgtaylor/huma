package huma_test

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type closeUploadForm struct {
	Title string          `form:"title" minLength:"3"`
	File  huma.FormFile   `form:"file" required:"false" contentType:"application/octet-stream"`
	Extra []huma.FormFile `form:"extra" required:"false" contentType:"application/octet-stream"`
}

type closeUploadInput struct {
	Fail    bool `query:"fail"`
	RawBody huma.MultipartFormFiles[closeUploadForm]
}

type closeUploadKey struct{}

// Resolve records the disk-backed files so the test can check whether they
// are still open once the request has finished.
func (in *closeUploadInput) Resolve(ctx huma.Context) []error {
	opened := ctx.Context().Value(closeUploadKey{}).(*[]*os.File)
	d := in.RawBody.Data()
	files := append([]huma.FormFile{d.File}, d.Extra...)
	for _, f := range files {
		if osFile, ok := f.File.(*os.File); ok {
			*opened = append(*opened, osFile)
		}
	}
	if in.Fail {
		return []error{errors.New("rejected by resolver")}
	}
	return nil
}

func TestMultipartFormFilesClosedWhenHandlerSkipped(t *testing.T) {
	_, api := humatest.New(t)
	huma.Post(api, "/upload", func(ctx context.Context, in *closeUploadInput) (*struct{}, error) {
		// The handler owns the files when it runs.
		in.RawBody.Data().File.Close()
		for _, f := range in.RawBody.Data().Extra {
			f.Close()
		}
		return nil, nil
	})

	for _, tc := range []struct {
		name, path, title, field string
		status                   int
	}{
		{"handler runs", "/upload", "valid title", "file", http.StatusNoContent},
		{"field validation error", "/upload", "x", "file", http.StatusUnprocessableEntity},
		{"resolver error", "/upload?fail=true", "valid title", "file", http.StatusUnprocessableEntity},
		{"field validation error with file list", "/upload", "x", "extra", http.StatusUnprocessableEntity},
		{"resolver error with file list", "/upload?fail=true", "valid title", "extra", http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			require.NoError(t, w.WriteField("title", tc.title))
			// Larger than the in-memory threshold, so the file is an *os.File.
			fw, err := w.CreateFormFile(tc.field, "big.bin")
			require.NoError(t, err)
			_, err = fw.Write(make([]byte, 64<<10))
			require.NoError(t, err)
			require.NoError(t, w.Close())

			var opened []*os.File
			ctx := context.WithValue(context.Background(), closeUploadKey{}, &opened)
			resp := api.PostCtx(ctx, tc.path, "Content-Type: "+w.FormDataContentType(), &body)

			assert.Equal(t, tc.status, resp.Code)
			require.Len(t, opened, 1)
			for _, f := range opened {
				assert.Error(t, f.Close(), "file should already have been closed")
			}
		})
	}
}
